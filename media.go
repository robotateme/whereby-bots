package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type fileMedia struct {
	video string
	audio string
}

func (media fileMedia) hasVideo() bool { return media.video != "" }

type mediaInput struct {
	video       string
	audio       string
	testPattern bool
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
	return mediaInput{video: video, audio: audio, testPattern: input.testPattern}, nil
}

const tabClipDuration = 2 * time.Second

const (
	maxMediaSourceBytes     int64 = 2 << 30
	maxMediaSourceDuration        = 4 * time.Hour
	maxPreparedVideoBytes   int64 = 16 << 30
	mediaPreparationTimeout       = 30 * time.Minute
)

type tabMediaPayload struct {
	Frames []string `json:"frames"`
	Audio  string   `json:"audio,omitempty"`
	FPS    int      `json:"fps"`
	Width  int      `json:"width"`
	Height int      `json:"height"`
}

type preparedMedia struct {
	dir   string
	pairs map[mediaInput]fileMedia
	clips map[mediaInput]string
}

type mediaJob struct {
	input  mediaInput
	output fileMedia
}

func addTestCameraFallback(sessions []session, testNoise bool) ([]session, string, error) {
	missing := false
	for _, session := range sessions {
		if session.media == (mediaInput{}) {
			missing = true
			break
		}
	}
	if !missing {
		return sessions, "", nil
	}

	dir, err := os.MkdirTemp("", "whereby-test-camera-")
	if err != nil {
		return nil, "", err
	}
	video := filepath.Join(dir, "green.y4m")
	audio := filepath.Join(dir, "test-microphone.wav")
	if err := writeGreenTestVideo(video); err != nil {
		return nil, dir, err
	}
	if err := writeTestAudio(audio, testNoise); err != nil {
		return nil, dir, err
	}

	result := append([]session(nil), sessions...)
	for i := range result {
		if result[i].media == (mediaInput{}) {
			result[i].media = mediaInput{video: video, audio: audio, testPattern: true}
		}
	}
	return result, dir, nil
}

func writeGreenTestVideo(path string) error {
	const width, height, frames = 160, 120, 2
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := fmt.Fprintf(file, "YUV4MPEG2 W%d H%d F1:1 Ip A1:1 C420jpeg\n", width, height); err != nil {
		return err
	}
	y := make([]byte, width*height)
	u := make([]byte, width*height/4)
	v := make([]byte, width*height/4)
	for i := range y {
		y[i] = 150
	}
	for i := range u {
		u[i], v[i] = 44, 21
	}
	for range frames {
		if _, err := file.Write([]byte("FRAME\n")); err != nil {
			return err
		}
		if _, err := file.Write(y); err != nil {
			return err
		}
		if _, err := file.Write(u); err != nil {
			return err
		}
		if _, err := file.Write(v); err != nil {
			return err
		}
	}
	return nil
}

func writeTestAudio(path string, noiseEnabled bool) error {
	const sampleRate, seconds = 24000, 1
	dataSize := sampleRate * seconds * 2
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	header := make([]byte, 44)
	copy(header[0:4], "RIFF")
	binary.LittleEndian.PutUint32(header[4:8], uint32(36+dataSize))
	copy(header[8:12], "WAVE")
	copy(header[12:16], "fmt ")
	binary.LittleEndian.PutUint32(header[16:20], 16)
	binary.LittleEndian.PutUint16(header[20:22], 1)
	binary.LittleEndian.PutUint16(header[22:24], 1)
	binary.LittleEndian.PutUint32(header[24:28], sampleRate)
	binary.LittleEndian.PutUint32(header[28:32], sampleRate*2)
	binary.LittleEndian.PutUint16(header[32:34], 2)
	binary.LittleEndian.PutUint16(header[34:36], 16)
	copy(header[36:40], "data")
	binary.LittleEndian.PutUint32(header[40:44], uint32(dataSize))
	if _, err := file.Write(header); err != nil {
		return err
	}
	noise := make([]byte, dataSize)
	random := rand.New(rand.NewSource(1))
	if noiseEnabled {
		const amplitude = 19000
		for offset := 0; offset < len(noise); offset += 2 {
			sample := int16((random.Float64()*2 - 1) * amplitude)
			binary.LittleEndian.PutUint16(noise[offset:offset+2], uint16(sample))
		}
	}
	_, err = file.Write(noise)
	return err
}

func prepareSessionMedia(ctx context.Context, sessions []session, profile runProfile) (preparedMedia, error) {
	prepareCtx, cancel := context.WithTimeout(ctx, mediaPreparationTimeout)
	defer cancel()
	inputs, err := uniqueInputs(sessions)
	if err != nil {
		return preparedMedia{}, err
	}
	if err := validateMediaInputs(prepareCtx, inputs, profile); err != nil {
		return preparedMedia{}, err
	}
	return prepareSessionMediaWith(prepareCtx, sessions, profile, func(ctx context.Context, job mediaJob) error {
		if profile == profileLight {
			return prepareTabFrames(ctx, job, profile)
		}
		return prepareMedia(ctx, job, profile)
	})
}

type mediaProbe struct {
	Streams []struct {
		Width       int    `json:"width"`
		Height      int    `json:"height"`
		AverageRate string `json:"avg_frame_rate"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

func validateMediaInputs(ctx context.Context, inputs []mediaInput, profile runProfile) error {
	for _, input := range inputs {
		paths := []string{input.video, input.audio}
		seen := make(map[string]bool, len(paths))
		for _, path := range paths {
			if path == "" || seen[path] {
				continue
			}
			seen[path] = true
			info, err := os.Stat(path)
			if err != nil {
				return fmt.Errorf("inspect media source %q: %w", path, err)
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("media source %q is not a regular file", path)
			}
			if info.Size() <= 0 {
				return fmt.Errorf("media source %q is empty", path)
			}
			if info.Size() > maxMediaSourceBytes {
				return fmt.Errorf("media source %q exceeds the 2 GiB limit", path)
			}
			if isStillImage(strings.ToLower(filepath.Ext(path))) {
				continue
			}
			probe, err := inspectMedia(ctx, path)
			if err != nil {
				return fmt.Errorf("inspect media duration %q: %w", path, err)
			}
			duration, err := strconv.ParseFloat(probe.Format.Duration, 64)
			if err != nil || duration <= 0 {
				return fmt.Errorf("media source %q has no valid duration", path)
			}
			if duration > maxMediaSourceDuration.Seconds() {
				return fmt.Errorf("media source %q exceeds the 4 hour duration limit", path)
			}
			if profile == profileStandard && path == input.video && len(probe.Streams) > 0 {
				if estimated := estimateY4MSize(probe.Streams[0].Width, probe.Streams[0].Height, probe.Streams[0].AverageRate, duration); estimated > maxPreparedVideoBytes {
					return fmt.Errorf("standard media %q would need about %.1f GiB of temporary camera data; limit is 16 GiB", path, float64(estimated)/(1<<30))
				}
			}
		}
	}
	return nil
}

func inspectMedia(ctx context.Context, path string) (mediaProbe, error) {
	var probe mediaProbe
	command := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height,avg_frame_rate", "-show_entries", "format=duration", "-of", "json", path)
	output, err := command.CombinedOutput()
	if err != nil {
		return probe, fmt.Errorf("ffprobe: %w %s", err, strings.TrimSpace(string(output)))
	}
	if err := json.Unmarshal(output, &probe); err != nil {
		return probe, err
	}
	return probe, nil
}

func estimateY4MSize(width, height int, frameRate string, duration float64) int64 {
	if width <= 0 || height <= 0 || duration <= 0 {
		return 0
	}
	numerator, denominator, ok := strings.Cut(frameRate, "/")
	if !ok {
		return 0
	}
	num, numErr := strconv.ParseFloat(numerator, 64)
	den, denErr := strconv.ParseFloat(denominator, 64)
	if numErr != nil || denErr != nil || den <= 0 || num <= 0 {
		return 0
	}
	rate := num / den
	bytesPerFrame := float64(width)*float64(height)*1.5 + float64(len("FRAME\n"))
	estimate := math.Ceil(bytesPerFrame * rate * duration)
	if estimate > float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(estimate)
}

func prepareSessionMediaWith(ctx context.Context, sessions []session, profile runProfile, prepare func(context.Context, mediaJob) error) (preparedMedia, error) {
	inputs, err := uniqueInputs(sessions)
	if err != nil {
		return preparedMedia{}, err
	}
	if len(inputs) == 0 {
		return preparedMedia{}, nil
	}
	dir, err := os.MkdirTemp("", "whereby-media-")
	if err != nil {
		return preparedMedia{}, err
	}
	prepared := preparedMedia{dir: dir}
	if profile == profileLight {
		prepared.clips = make(map[mediaInput]string, len(inputs))
		jobs := prepared.planClips(inputs)
		if err := prepareJobs(ctx, jobs, prepare); err != nil {
			return preparedMedia{}, errors.Join(err, prepared.cleanup())
		}
		for _, job := range jobs {
			payload, err := tabMediaPayloadFromFiles(job.output, cameraFormatForInput(profile, job.input))
			if err != nil {
				return preparedMedia{}, errors.Join(fmt.Errorf("read light clip: %w", err), prepared.cleanup())
			}
			encoded, err := json.Marshal(payload)
			if err != nil {
				return preparedMedia{}, errors.Join(err, prepared.cleanup())
			}
			prepared.clips[job.input] = string(encoded)
		}
		return prepared, nil
	}
	prepared.pairs = make(map[mediaInput]fileMedia, len(inputs))
	jobs := prepared.plan(inputs)
	if err := prepareJobs(ctx, jobs, prepare); err != nil {
		return preparedMedia{}, errors.Join(err, prepared.cleanup())
	}
	return prepared, nil
}

func uniqueInputs(sessions []session) ([]mediaInput, error) {
	inputs := make([]mediaInput, 0, len(sessions))
	seen := make(map[mediaInput]bool, len(sessions))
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
	return inputs, nil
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

func (prepared preparedMedia) planClips(inputs []mediaInput) []mediaJob {
	jobs := make([]mediaJob, 0, len(inputs))
	for _, input := range inputs {
		frames := filepath.Join(prepared.dir, fmt.Sprintf("clip-%d-frames", len(jobs)))
		audio := filepath.Join(prepared.dir, fmt.Sprintf("clip-%d.mp3", len(jobs)))
		jobs = append(jobs, mediaJob{input: input, output: fileMedia{video: frames, audio: audio}})
	}
	return jobs
}

func (prepared preparedMedia) clipFor(input mediaInput) string {
	if input == (mediaInput{}) || prepared.clips == nil {
		return ""
	}
	abs, err := input.absolute()
	if err != nil {
		return ""
	}
	return prepared.clips[abs]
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

func loopInputArgs(path string, fps int) []string {
	extension := strings.ToLower(filepath.Ext(path))
	switch {
	case isStillImage(extension):
		return []string{"-f", "image2", "-pattern_type", "none", "-loop", "1", "-framerate", strconv.Itoa(fps), "-i", path}
	case extension == ".gif":
		return []string{"-stream_loop", "-1", "-ignore_loop", "1", "-i", path}
	default:
		return []string{"-stream_loop", "-1", "-i", path}
	}
}

func prepareTabFrames(ctx context.Context, job mediaJob, profile runProfile) error {
	format := cameraFormatForInput(profile, job.input)
	count := int(tabClipDuration.Seconds() * float64(format.fps))
	if err := os.MkdirAll(job.output.video, 0o700); err != nil {
		return fmt.Errorf("create light frames directory: %w", err)
	}
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y"}
	args = append(args, loopInputArgs(job.input.video, format.fps)...)
	var audioStream string
	switch {
	case job.input.audio == "":
		args = append(args, "-f", "lavfi", "-i", "anullsrc=r=24000:cl=mono")
		audioStream = "1:a:0"
	case job.input.audio == job.input.video:
		audioStream = "0:a:0"
	default:
		args = append(args, "-stream_loop", "-1", "-i", job.input.audio)
		audioStream = "1:a:0"
	}
	scale := fmt.Sprintf("scale=w='min(iw,%d)':h='min(ih,%d)':force_original_aspect_ratio=decrease:force_divisible_by=2:flags=lanczos", format.width, format.height)
	const pad = "pad=ceil(iw/2)*2:ceil(ih/2)*2"
	args = append(args,
		"-map", "0:V:0",
		"-vf", fmt.Sprintf("fps=%d,%s,%s,setsar=1", format.fps, scale, pad),
		"-frames:v", strconv.Itoa(count), "-q:v", "5",
		filepath.Join(job.output.video, "frame-%03d.jpg"),
		"-map", audioStream, "-t", strconv.Itoa(int(tabClipDuration/time.Second)),
		"-vn", "-ar", "24000", "-ac", "1",
		"-c:a", "libmp3lame", "-b:a", "32k", job.output.audio)
	if output, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("prepare light frames with ffmpeg: %w %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func tabMediaPayloadFromFiles(files fileMedia, format cameraFormat) (tabMediaPayload, error) {
	entries, err := os.ReadDir(files.video)
	if err != nil {
		return tabMediaPayload{}, err
	}
	payload := tabMediaPayload{FPS: format.fps, Width: format.width, Height: format.height}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jpg") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(files.video, entry.Name()))
		if err != nil {
			return tabMediaPayload{}, err
		}
		payload.Frames = append(payload.Frames, base64.StdEncoding.EncodeToString(data))
	}
	if len(payload.Frames) == 0 {
		return tabMediaPayload{}, fmt.Errorf("no video frames in %q", files.video)
	}
	data, err := os.ReadFile(files.audio)
	if err != nil {
		return tabMediaPayload{}, err
	}
	payload.Audio = base64.StdEncoding.EncodeToString(data)
	return payload, nil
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

func cameraFormatForInput(profile runProfile, input mediaInput) cameraFormat {
	if input.testPattern {
		return cameraFormat{width: 160, height: 120, fps: 1}
	}
	return cameraFormatFor(profile)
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
