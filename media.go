package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

type fileMedia struct {
	dir   string
	video string
	audio string
}

type mediaInput struct {
	video string
	audio string
}

func (input mediaInput) absolute() (mediaInput, error) {
	video, err := filepath.Abs(input.video)
	if err != nil {
		return mediaInput{}, err
	}
	audio, err := filepath.Abs(input.audio)
	if err != nil {
		return mediaInput{}, err
	}
	return mediaInput{video: video, audio: audio}, nil
}

type preparedMedia map[mediaInput]fileMedia

func prepareSessionMedia(ctx context.Context, sessions []session) (preparedMedia, error) {
	return prepareSessionMediaWith(ctx, sessions, prepareMedia)
}

func prepareSessionMediaWith(ctx context.Context, sessions []session, prepare func(context.Context, mediaInput) (fileMedia, error)) (preparedMedia, error) {
	inputs := make([]mediaInput, 0, len(sessions))
	seen := make(map[mediaInput]bool)
	for _, session := range sessions {
		if session.media == (mediaInput{}) {
			continue
		}
		input, err := session.media.absolute()
		if err != nil {
			return nil, err
		}
		if !seen[input] {
			seen[input] = true
			inputs = append(inputs, input)
		}
	}

	results := make([]fileMedia, len(inputs))
	errs := make([]error, len(inputs))
	workers := max(2, min(4, runtime.NumCPU()))
	sem := make(chan struct{}, workers)
	var group sync.WaitGroup
	for i, input := range inputs {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			errs[i] = ctx.Err()
			continue
		}
		group.Go(func() {
			defer func() { <-sem }()
			results[i], errs[i] = prepare(ctx, input)
		})
	}
	group.Wait()

	prepared := make(preparedMedia, len(inputs))
	var firstErr error
	for i, input := range inputs {
		if errs[i] != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("media with video %q and audio %q: %w", input.video, input.audio, errs[i])
			}
			continue
		}
		prepared[input] = results[i]
	}
	if firstErr != nil {
		prepared.cleanup()
		return nil, firstErr
	}
	return prepared, nil
}

func (prepared preparedMedia) forInput(input mediaInput) fileMedia {
	if input == (mediaInput{}) {
		return fileMedia{}
	}
	abs, err := input.absolute()
	if err != nil {
		return fileMedia{}
	}
	return prepared[abs]
}

func (prepared preparedMedia) cleanup() {
	for _, media := range prepared {
		media.cleanup()
	}
}

func prepareMedia(ctx context.Context, input mediaInput) (fileMedia, error) {
	dir, err := os.MkdirTemp("", "whereby-media-")
	if err != nil {
		return fileMedia{}, err
	}
	media := fileMedia{dir: dir, video: filepath.Join(dir, "camera.y4m"), audio: filepath.Join(dir, "microphone.wav")}
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error"}
	extension := strings.ToLower(filepath.Ext(input.video))
	stillImage := false
	switch extension {
	case ".gif":
		args = append(args, "-ignore_loop", "1")
	case ".png", ".jpg", ".jpeg", ".webp", ".bmp", ".tif", ".tiff":
		stillImage = true
		args = append(args, "-f", "image2", "-pattern_type", "none", "-framerate", "15")
	}
	args = append(args, "-i", input.video)
	audioStream := "0:a:0"
	if input.audio != input.video {
		args = append(args, "-i", input.audio)
		audioStream = "1:a:0"
	}
	args = append(args, "-map", "0:V:0", "-an")
	switch {
	case stillImage:
		const stillFilter = "pad=ceil(iw/2)*2:ceil(ih/2)*2," +
			"scale=w='min(iw,480)':h='min(ih,360)':force_original_aspect_ratio=decrease:force_divisible_by=2:flags=lanczos,setsar=1"
		args = append(args, "-vf", stillFilter, "-frames:v", "1")
	case extension == ".gif":
		args = append(args, "-vf", "fps=15,pad=ceil(iw/2)*2:ceil(ih/2)*2")
	}
	args = append(args, "-pix_fmt", "yuv420p", "-f", "yuv4mpegpipe", media.video,
		"-map", audioStream, "-vn", "-ar", "48000", "-c:a", "pcm_s16le", media.audio)
	command := exec.CommandContext(ctx, "ffmpeg", args...)
	if output, err := command.CombinedOutput(); err != nil {
		media.cleanup()
		return fileMedia{}, fmt.Errorf("prepare media with ffmpeg: %w %s", err, strings.TrimSpace(string(output)))
	}
	return media, nil
}

func (media fileMedia) cleanup() {
	if media.dir != "" {
		_ = os.RemoveAll(media.dir)
	}
}

const fileMediaAudio = `(() => {
  if (location.origin !== 'https://whereby.com' || !navigator.mediaDevices) return;
  const capture = navigator.mediaDevices.getUserMedia.bind(navigator.mediaDevices);
  navigator.mediaDevices.getUserMedia = constraints => {
    if (!constraints?.audio) return capture(constraints);
    const audio = constraints.audio === true ? {} : constraints.audio;
    return capture({...constraints, audio: {...audio, echoCancellation: false, noiseSuppression: false, autoGainControl: false}});
  };
})();`
