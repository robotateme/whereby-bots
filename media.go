package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type fileMedia struct {
	dir   string
	video string
	audio string
}

type preparedMedia map[string]fileMedia

func prepareSessionMedia(ctx context.Context, sessions []session) (preparedMedia, error) {
	prepared := make(preparedMedia)
	for _, session := range sessions {
		if _, exists := prepared[session.mediaFile]; session.mediaFile == "" || exists {
			continue
		}
		media, err := prepareMedia(ctx, session.mediaFile)
		if err != nil {
			prepared.cleanup()
			return nil, fmt.Errorf("media for %q: %w", session.Nickname, err)
		}
		prepared[session.mediaFile] = media
	}
	return prepared, nil
}

func (prepared preparedMedia) cleanup() {
	for _, media := range prepared {
		media.cleanup()
	}
}

func prepareMedia(ctx context.Context, path string) (fileMedia, error) {
	if path == "" {
		return fileMedia{}, nil
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return fileMedia{}, err
	}
	dir, err := os.MkdirTemp("", "whereby-media-")
	if err != nil {
		return fileMedia{}, err
	}
	media := fileMedia{dir: dir, video: filepath.Join(dir, "camera.y4m"), audio: filepath.Join(dir, "microphone.wav")}
	command := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-i", absPath,
		"-map", "0:V:0", "-an", "-pix_fmt", "yuv420p", "-f", "yuv4mpegpipe", media.video,
		"-map", "0:a:0", "-vn", "-ar", "48000", "-c:a", "pcm_s16le", media.audio)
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
