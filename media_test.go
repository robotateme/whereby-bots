package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPrepareStillImageWithAudio(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not installed")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	picture := filepath.Join(dir, "still %d.png")
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 639, 479))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(picture, imageData.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	audio := filepath.Join(dir, "audio.wav")
	command := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-loglevel", "error",
		"-f", "lavfi", "-i", "anullsrc=r=48000:cl=mono", "-t", "1.25", audio)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("generate WAV: %v %s", err, output)
	}

	input := mediaInput{video: picture, audio: audio}
	prepared, err := prepareSessionMedia(ctx, []session{{media: input}}, profileStandard)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.cleanup()
	media := prepared.forInput(input)
	data, err := os.ReadFile(media.video)
	if err != nil {
		t.Fatal(err)
	}
	header, frame, ok := bytes.Cut(data, []byte("\n"))
	if !ok || !bytes.Contains(header, []byte(" W480 H360 F15:1 ")) ||
		!bytes.HasPrefix(frame, []byte("FRAME\n")) || len(frame) != len("FRAME\n")+480*360*3/2 {
		t.Fatalf("expected one camera frame, got header %q and %d frame bytes", header, len(frame))
	}
	info, err := os.Stat(media.audio)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() < 120000 {
		t.Fatalf("audio was truncated to %d bytes", info.Size())
	}

	light, err := prepareSessionMedia(ctx, []session{{media: input}}, profileLight)
	if err != nil {
		t.Fatal(err)
	}
	defer light.cleanup()
	assertTabMedia(t, light.clipFor(input))
}

func TestPrepareLightVideoWithSharedTracks(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not installed")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	clip := filepath.Join(dir, "clip.mp4")
	command := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=s=640x480:r=24", "-f", "lavfi", "-i", "sine=f=440:r=48000",
		"-t", "1", "-c:v", "mpeg4", "-c:a", "aac", clip)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("generate MP4: %v %s", err, output)
	}
	second := filepath.Join(dir, "second.mp4")
	command = exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-loglevel", "error",
		"-f", "lavfi", "-i", "smptebars=s=640x480:r=24", "-f", "lavfi", "-i", "sine=f=660:r=48000",
		"-t", "1", "-c:v", "mpeg4", "-c:a", "aac", second)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("generate second MP4: %v %s", err, output)
	}

	original := mediaInput{video: clip, audio: clip}
	differentAudio := mediaInput{video: clip, audio: second}
	differentVideo := mediaInput{video: second, audio: clip}
	sessions := []session{{media: original}, {media: original}, {media: differentAudio}, {media: differentVideo}}
	standard, err := prepareSessionMedia(ctx, sessions, profileStandard)
	if err != nil {
		t.Fatal(err)
	}
	defer standard.cleanup()
	both := standard.forInput(original)
	otherAudio, otherVideo := standard.forInput(differentAudio), standard.forInput(differentVideo)
	if both.video != otherAudio.video || both.audio != otherVideo.audio {
		t.Fatal("expected prepared tracks to be reused")
	}
	for _, path := range []string{both.video, otherVideo.video} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		header, frames, ok := bytes.Cut(data, []byte("\n"))
		if !ok || !bytes.Contains(header, []byte(" W640 H480 F24:1 ")) ||
			len(frames) != 24*(len("FRAME\n")+640*480*3/2) {
			t.Fatalf("expected 24 frames at 640x480, got header %q and %d frame bytes", header, len(frames))
		}
	}
	for _, path := range []string{both.audio, otherAudio.audio} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(data, []byte("RIFF")) || len(data) < 96000 {
			t.Fatalf("expected about one second of WAV audio, got %d bytes", len(data))
		}
	}

	light, err := prepareSessionMedia(ctx, sessions, profileLight)
	if err != nil {
		t.Fatal(err)
	}
	defer light.cleanup()
	if light.clipFor(original) == "" || light.clipFor(original) == light.clipFor(differentVideo) ||
		light.clipFor(differentAudio) == light.clipFor(differentVideo) {
		t.Fatal("expected distinct light payloads for distinct video sources")
	}
	assertTabMedia(t, light.clipFor(original))
	assertTabMedia(t, light.clipFor(differentVideo))
}

func TestValidateMediaRejectsOversizeAndLargeStandardOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oversized.mp4")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(maxMediaSourceBytes + 1); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	input := mediaInput{video: path, audio: path}
	if err := validateMediaInputs(context.Background(), []mediaInput{input}, profileLight); err == nil || !strings.Contains(err.Error(), "2 GiB limit") {
		t.Fatalf("expected media size limit, got %v", err)
	}
	if got := estimateY4MSize(3840, 2160, "60/1", 60); got <= maxPreparedVideoBytes {
		t.Fatalf("expected 4K60 standard media to exceed temporary size limit, got %d", got)
	}
	if got := estimateY4MSize(640, 480, "30/1", 60); got > maxPreparedVideoBytes {
		t.Fatalf("expected 640x480 standard media to fit temporary size limit, got %d", got)
	}
}

func TestWriteTestAudioNoiseIsExplicit(t *testing.T) {
	for _, noiseEnabled := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "test.wav")
		if err := writeTestAudio(path, noiseEnabled); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(data, []byte("RIFF")) || !bytes.Contains(data, []byte("WAVE")) {
			t.Fatal("expected valid WAV header")
		}
		nonZero := false
		for _, sample := range data[44:] {
			if sample != 0 {
				nonZero = true
				break
			}
		}
		if nonZero != noiseEnabled {
			t.Fatalf("noiseEnabled=%t, audio contains noise=%t", noiseEnabled, nonZero)
		}
	}
}

func assertTabMedia(t *testing.T, payload string) {
	t.Helper()
	var media tabMediaPayload
	if err := json.Unmarshal([]byte(payload), &media); err != nil {
		t.Fatalf("invalid light media payload: %v", err)
	}
	if len(media.Frames) != 24 || media.FPS != 12 || media.Width != 320 || media.Height != 240 {
		t.Fatalf("expected 24 frames at 320x240@12, got %d frames %dx%d@%d",
			len(media.Frames), media.Width, media.Height, media.FPS)
	}
	for _, frame := range media.Frames {
		data, err := base64.StdEncoding.DecodeString(frame)
		if err != nil || !bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}) {
			t.Fatalf("expected JPEG frames, got decode error %v", err)
		}
	}
	if data, err := base64.StdEncoding.DecodeString(media.Audio); err != nil ||
		!(bytes.HasPrefix(data, []byte("ID3")) || bytes.HasPrefix(data, []byte{0xff, 0xfb}) || bytes.HasPrefix(data, []byte{0xff, 0xf3})) {
		t.Fatalf("expected MP3 audio, got decode error %v", err)
	}
}

func TestPrepareSessionMediaDedupAndNormalization(t *testing.T) {
	dir := t.TempDir()
	direct := mediaInput{video: filepath.Join(dir, "animation.gif"), audio: filepath.Join(dir, "track.mp3")}
	alias := mediaInput{video: dir + filepath.FromSlash("/sub/../animation.gif"), audio: direct.audio}
	otherAudio := mediaInput{video: direct.video, audio: filepath.Join(dir, "other.mp3")}
	otherVideo := mediaInput{video: filepath.Join(dir, "other.gif"), audio: direct.audio}
	sessions := []session{
		{},
		{media: direct},
		{media: alias},
		{media: otherAudio},
		{media: otherVideo},
	}

	jobs := make(chan mediaJob, len(sessions))
	prepared, err := prepareSessionMediaWith(context.Background(), sessions, profileStandard, func(_ context.Context, job mediaJob) error {
		jobs <- job
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.cleanup()
	close(jobs)
	calls := make(map[mediaInput]int)
	for job := range jobs {
		calls[job.input]++
	}
	if len(calls) != 3 || calls[direct] != 1 ||
		calls[mediaInput{audio: otherAudio.audio}] != 1 || calls[mediaInput{video: otherVideo.video}] != 1 {
		t.Fatalf("unexpected preparation jobs: %+v", calls)
	}
	both := prepared.forInput(direct)
	if prepared.forInput(alias) != both || both.video != prepared.forInput(otherAudio).video ||
		both.audio != prepared.forInput(otherVideo).audio {
		t.Fatalf("expected aliases to share the same prepared tracks: %+v", prepared.pairs)
	}
}

func TestPrepareSessionMediaRunsInParallel(t *testing.T) {
	sessions := []session{
		{media: mediaInput{video: "animation.gif", audio: "a.mp3"}},
		{media: mediaInput{video: "animation.gif", audio: "b.mp3"}},
	}
	var active, maxActive atomic.Int32
	prepared, err := prepareSessionMediaWith(context.Background(), sessions, profileStandard, func(_ context.Context, _ mediaJob) error {
		current := active.Add(1)
		for {
			previous := maxActive.Load()
			if current <= previous || maxActive.CompareAndSwap(previous, current) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		active.Add(-1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.cleanup()
	if maxActive.Load() != 2 {
		t.Fatalf("expected 2 concurrent preparations, got %d", maxActive.Load())
	}
}

func TestPrepareSessionMediaFailureCleansUp(t *testing.T) {
	sessions := []session{
		{media: mediaInput{video: "ok.mp4", audio: "ok.mp4"}},
		{media: mediaInput{video: "ok.gif", audio: "bad.mp3"}},
	}
	var kept string
	prepared, err := prepareSessionMediaWith(context.Background(), sessions, profileStandard, func(_ context.Context, job mediaJob) error {
		if filepath.Base(job.input.audio) == "bad.mp3" {
			return errors.New("broken source")
		}
		kept = job.output.video
		return os.WriteFile(kept, []byte("prepared"), 0o600)
	})
	if err == nil || !strings.Contains(err.Error(), "bad.mp3") {
		t.Fatalf("expected an error for bad.mp3, got %v", err)
	}
	if prepared.dir != "" || prepared.pairs != nil {
		t.Fatalf("expected no prepared media on failure: %+v", prepared)
	}
	if _, err := os.Stat(kept); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("successful preparation was not cleaned up: %v", err)
	}
}
