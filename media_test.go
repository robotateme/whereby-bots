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
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 127, 95))); err != nil {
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

	media, err := prepareMedia(ctx, mediaInput{video: picture, audio: audio})
	if err != nil {
		t.Fatal(err)
	}
	defer media.cleanup()
	data, err := os.ReadFile(media.video)
	if err != nil {
		t.Fatal(err)
	}
	header, frame, ok := bytes.Cut(data, []byte("\n"))
	if !ok || !bytes.Contains(header, []byte(" W128 H96 F15:1 ")) ||
		!bytes.HasPrefix(frame, []byte("FRAME\n")) || len(frame) != len("FRAME\n")+128*96*3/2 {
		t.Fatalf("expected one 128x96 camera frame, got header %q and %d frame bytes", header, len(frame))
	}
	info, err := os.Stat(media.audio)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() < 120000 {
		t.Fatalf("audio was truncated to %d bytes", info.Size())
	}
}

func TestPrepareSessionMediaDedupAndNormalization(t *testing.T) {
	dir := t.TempDir()
	direct := mediaInput{video: filepath.Join(dir, "animation.gif"), audio: filepath.Join(dir, "track.mp3")}
	alias := mediaInput{video: dir + filepath.FromSlash("/sub/../animation.gif"), audio: direct.audio}
	sessions := []session{
		{},
		{media: direct},
		{media: alias},
	}

	var calls atomic.Int32
	prepared, err := prepareSessionMediaWith(context.Background(), sessions, func(_ context.Context, input mediaInput) (fileMedia, error) {
		calls.Add(1)
		if input != direct {
			t.Errorf("unexpected prepare input %+v, want %+v", input, direct)
		}
		return fileMedia{dir: t.TempDir(), video: input.video + ".y4m", audio: input.audio + ".wav"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.cleanup()
	if calls.Load() != 1 {
		t.Fatalf("expected 1 prepare call, got %d", calls.Load())
	}
	if got := prepared.forInput(alias); got.video != direct.video+".y4m" || got.audio != direct.audio+".wav" {
		t.Fatalf("forInput did not normalize the sources: %+v", got)
	}
}

func TestPrepareSessionMediaRunsInParallel(t *testing.T) {
	sessions := []session{
		{media: mediaInput{video: "animation.gif", audio: "a.mp3"}},
		{media: mediaInput{video: "animation.gif", audio: "b.mp3"}},
	}
	var active, maxActive atomic.Int32
	prepared, err := prepareSessionMediaWith(context.Background(), sessions, func(_ context.Context, _ mediaInput) (fileMedia, error) {
		current := active.Add(1)
		for {
			previous := maxActive.Load()
			if current <= previous || maxActive.CompareAndSwap(previous, current) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		active.Add(-1)
		return fileMedia{dir: t.TempDir()}, nil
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
	prepared, err := prepareSessionMediaWith(context.Background(), sessions, func(_ context.Context, input mediaInput) (fileMedia, error) {
		if filepath.Base(input.audio) == "bad.mp3" {
			return fileMedia{}, errors.New("broken source")
		}
		dir := t.TempDir()
		kept = dir
		return fileMedia{dir: dir}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "bad.mp3") {
		t.Fatalf("expected an error for bad.mp3, got %v", err)
	}
	if prepared != nil {
		t.Fatalf("expected no prepared media on failure: %+v", prepared)
	}
	if _, err := os.Stat(kept); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("successful preparation was not cleaned up: %v", err)
	}
}
