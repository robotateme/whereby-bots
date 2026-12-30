package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

type fileMedia struct {
	video string
	audio string
}

func (media fileMedia) hasVideo() bool { return media.video != "" }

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

type preparedMedia struct {
	dir   string
	pairs map[mediaInput]fileMedia
}

type mediaJob struct {
	input  mediaInput
	output fileMedia
}

func prepareSessionMedia(ctx context.Context, sessions []session, profile runProfile) (preparedMedia, error) {
	return prepareSessionMediaWith(ctx, sessions, func(ctx context.Context, job mediaJob) error {
		return prepareMedia(ctx, job, profile)
	})
}

func prepareSessionMediaWith(ctx context.Context, sessions []session, prepare func(context.Context, mediaJob) error) (preparedMedia, error) {
	inputs := make([]mediaInput, 0, len(sessions))
	seen := make(map[mediaInput]bool, len(sessions))
	for _, session := range sessions {
		if session.media == (mediaInput{}) {
			continue
		}
		input, err := session.media.absolute()
		if err != nil {
			return preparedMedia{}, err
		}
		if !seen[input] {
			seen[input] = true
			inputs = append(inputs, input)
		}
	}
	if len(inputs) == 0 {
		return preparedMedia{}, nil
	}
	dir, err := os.MkdirTemp("", "whereby-media-")
	if err != nil {
		return preparedMedia{}, err
	}
	prepared := preparedMedia{dir: dir, pairs: make(map[mediaInput]fileMedia, len(inputs))}
	jobs := prepared.plan(inputs)
	if err := prepareJobs(ctx, jobs, prepare); err != nil {
		return preparedMedia{}, errors.Join(err, prepared.cleanup())
	}
	return prepared, nil
}

func (prepared preparedMedia) plan(inputs []mediaInput) []mediaJob {
	videos, audios := make(map[string]string), make(map[string]string)
	jobs := make([]mediaJob, 0, len(inputs))
	for _, input := range inputs {
		var job mediaJob
		if videos[input.video] == "" {
			path := filepath.Join(prepared.dir, fmt.Sprintf("camera-%d.y4m", len(videos)))
			videos[input.video] = path
			job.input.video, job.output.video = input.video, path
		}
		if audios[input.audio] == "" {
			path := filepath.Join(prepared.dir, fmt.Sprintf("microphone-%d.wav", len(audios)))
			audios[input.audio] = path
			job.input.audio, job.output.audio = input.audio, path
		}
		if job.output != (fileMedia{}) {
			jobs = append(jobs, job)
		}
		prepared.pairs[input] = fileMedia{video: videos[input.video], audio: audios[input.audio]}
	}
	return jobs
}

func prepareJobs(ctx context.Context, jobs []mediaJob, prepare func(context.Context, mediaJob) error) error {
	errs := make([]error, len(jobs))
	workers := max(2, min(4, runtime.NumCPU()))
	sem := make(chan struct{}, workers)
	var group sync.WaitGroup
	for i, job := range jobs {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			errs[i] = ctx.Err()
			continue
		}
		group.Go(func() {
			defer func() { <-sem }()
			errs[i] = prepare(ctx, job)
		})
	}
	group.Wait()

	for i, err := range errs {
		if err != nil {
			input := jobs[i].input
			return fmt.Errorf("media with video %q and audio %q: %w", input.video, input.audio, err)
		}
	}
	return nil
}

func (prepared preparedMedia) forInput(input mediaInput) fileMedia {
	if input == (mediaInput{}) {
		return fileMedia{}
	}
	abs, err := input.absolute()
	if err != nil {
		return fileMedia{}
	}
	return prepared.pairs[abs]
}

func (prepared preparedMedia) cleanup() error {
	if prepared.dir == "" {
		return nil
	}
	if err := os.RemoveAll(prepared.dir); err != nil {
		return fmt.Errorf("remove temporary media %q: %w", prepared.dir, err)
	}
	return nil
}

func prepareMedia(ctx context.Context, job mediaJob, profile runProfile) error {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error"}
	audioStream := "0:a:0"
	if job.input.video != "" {
		args = append(args, cameraInputArgs(job.input.video, profile)...)
	}
	if job.input.audio != "" && job.input.audio != job.input.video {
		args = append(args, "-i", job.input.audio)
		if job.input.video != "" {
			audioStream = "1:a:0"
		}
	}
	if job.output.video != "" {
		args = append(args, cameraOutputArgs(job.input.video, job.output.video, profile)...)
	}
	if job.output.audio != "" {
		args = append(args, "-map", audioStream, "-vn", "-ar", "48000", "-c:a", "pcm_s16le", job.output.audio)
	}
	command := exec.CommandContext(ctx, "ffmpeg", args...)
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("prepare media with ffmpeg: %w %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func isStillImage(extension string) bool {
	switch extension {
	case ".png", ".jpg", ".jpeg", ".webp", ".bmp", ".tif", ".tiff":
		return true
	default:
		return false
	}
}

type cameraFormat struct{ width, height, fps int }

func cameraFormatFor(profile runProfile) cameraFormat {
	if profile == profileLight {
		return cameraFormat{width: 320, height: 240, fps: 12}
	}
	return cameraFormat{width: 480, height: 360, fps: 15}
}

func cameraInputArgs(path string, profile runProfile) []string {
	extension := strings.ToLower(filepath.Ext(path))
	switch {
	case extension == ".gif":
		return []string{"-ignore_loop", "1", "-i", path}
	case isStillImage(extension):
		return []string{"-f", "image2", "-pattern_type", "none", "-framerate", strconv.Itoa(cameraFormatFor(profile).fps), "-i", path}
	default:
		return []string{"-i", path}
	}
}

func cameraOutputArgs(source, destination string, profile runProfile) []string {
	extension := strings.ToLower(filepath.Ext(source))
	format := cameraFormatFor(profile)
	args := []string{"-map", "0:V:0", "-an"}
	const pad = "pad=ceil(iw/2)*2:ceil(ih/2)*2"
	scale := fmt.Sprintf("scale=w='min(iw,%d)':h='min(ih,%d)':force_original_aspect_ratio=decrease:force_divisible_by=2:flags=lanczos", format.width, format.height)
	switch {
	case isStillImage(extension):
		args = append(args, "-vf", pad+","+scale+",setsar=1", "-frames:v", "1")
	case profile == profileLight:
		args = append(args, "-vf", fmt.Sprintf("fps=%d,%s,%s,setsar=1", format.fps, pad, scale))
	case extension == ".gif":
		args = append(args, "-vf", fmt.Sprintf("fps=%d,%s", format.fps, pad))
	}
	return append(args, "-pix_fmt", "yuv420p", "-f", "yuv4mpegpipe", destination)
}
