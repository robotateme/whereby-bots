package main

import (
	"bytes"
	"context"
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
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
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

	for _, test := range []struct {
		profile runProfile
		header  string
		width   int
		height  int
	}{
		{profileStandard, " W480 H360 F15:1 ", 480, 360},
		{profileLight, " W320 H240 F12:1 ", 320, 240},
	} {
		t.Run(string(test.profile), func(t *testing.T) {
			prepared, err := prepareSessionMedia(ctx, []session{{media: mediaInput{video: picture, audio: audio}}}, test.profile)
			if err != nil {
				t.Fatal(err)
			}
			defer prepared.cleanup()
			media := prepared.forInput(mediaInput{video: picture, audio: audio})
			data, err := os.ReadFile(media.video)
			if err != nil {
				t.Fatal(err)
			}
			header, frame, ok := bytes.Cut(data, []byte("\n"))
			if !ok || !bytes.Contains(header, []byte(test.header)) ||
				!bytes.HasPrefix(frame, []byte("FRAME\n")) || len(frame) != len("FRAME\n")+test.width*test.height*3/2 {
				t.Fatalf("expected one camera frame, got header %q and %d frame bytes", header, len(frame))
			}
			info, err := os.Stat(media.audio)
			if err != nil {
				t.Fatal(err)
			}
			if info.Size() < 120000 {
				t.Fatalf("audio was truncated to %d bytes", info.Size())
			}
		})
	}
}

func TestPrepareLightVideoWithSharedTracks(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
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
	data, err := os.ReadFile(clip)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, data, 0o600); err != nil {
		t.Fatal(err)
	}

	original := mediaInput{video: clip, audio: clip}
	differentAudio := mediaInput{video: clip, audio: second}
	differentVideo := mediaInput{video: second, audio: clip}
	prepared, err := prepareSessionMedia(ctx, []session{{media: original}, {media: differentAudio}, {media: differentVideo}}, profileLight)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.cleanup()
	both := prepared.forInput(original)
	otherAudio, otherVideo := prepared.forInput(differentAudio), prepared.forInput(differentVideo)
	if both.video != otherAudio.video || both.audio != otherVideo.audio {
		t.Fatal("expected prepared tracks to be reused")
	}
	for _, path := range []string{both.video, otherVideo.video} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		header, frames, ok := bytes.Cut(data, []byte("\n"))
		if !ok || !bytes.Contains(header, []byte(" W320 H240 F12:1 ")) ||
			len(frames) != 12*(len("FRAME\n")+320*240*3/2) {
			t.Fatalf("expected 12 frames at 320x240, got header %q and %d frame bytes", header, len(frames))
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
	prepared, err := prepareSessionMediaWith(context.Background(), sessions, func(_ context.Context, job mediaJob) error {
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
	prepared, err := prepareSessionMediaWith(context.Background(), sessions, func(_ context.Context, _ mediaJob) error {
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
	prepared, err := prepareSessionMediaWith(context.Background(), sessions, func(_ context.Context, job mediaJob) error {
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
