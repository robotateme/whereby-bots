package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

func TestLightTabTimeoutClosesTabs(t *testing.T) {
	bin := os.Getenv("WHEREBY_TEST_CHROME")
	if bin == "" {
		t.Skip("set WHEREBY_TEST_CHROME to run the Chrome regression test")
	}
	t.Setenv("TMPDIR", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	chrome, err := (browserSettings{headless: true}).start(ctx, bin)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := chrome.close(); err != nil {
			t.Error(err)
		}
	}()
	executor := cdp.WithExecutor(ctx, chromedp.FromContext(chrome.tab).Browser)
	initial, err := target.GetTargets().Do(executor)
	if err != nil {
		t.Fatal(err)
	}
	var messages bytes.Buffer
	log := slog.New(slog.NewTextHandler(&messages, nil))
	var timedOut atomic.Int32
	for _, timeout := range []time.Duration{200 * time.Microsecond, 500 * time.Microsecond, time.Millisecond, 3 * time.Millisecond} {
		var requests sync.WaitGroup
		for range 10 {
			requests.Go(func() {
				attempt, stop := context.WithTimeout(ctx, timeout)
				defer stop()
				tab, err := chrome.newTab(attempt, log)
				if err != nil {
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Errorf("create tab: %v", err)
					}
					timedOut.Add(1)
					return
				}
				if err := tab.close(); err != nil {
					t.Error(err)
				}
			})
		}
		requests.Wait()
	}

	finished := make(chan struct{})
	go func() {
		chrome.pendingTabs.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("late context creation did not finish")
	}
	tabs, err := target.GetTargets().Do(executor)
	if err != nil {
		t.Fatal(err)
	}
	pages := func(targets []*target.Info) int {
		count := 0
		for _, info := range targets {
			if info.Type == "page" {
				count++
			}
		}
		return count
	}
	t.Logf("40 attempts, %d timed out, %d pages (initially %d)",
		timedOut.Load(), pages(tabs), pages(initial))
	deadline := time.Now().Add(2 * time.Second)
	for pages(tabs) > pages(initial) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		tabs, err = target.GetTargets().Do(executor)
		if err != nil {
			t.Fatal(err)
		}
	}
	if timedOut.Load() == 0 || pages(tabs) != pages(initial) {
		t.Fatalf("expected timeouts with no leftover Chrome pages, got %d (initially %d)", pages(tabs), pages(initial))
	}
	if strings.Contains(messages.String(), "CHROME_TAB_CLEANUP_FAILED") {
		t.Fatal(messages.String())
	}
}

func TestLightTabsShareOneChromeContext(t *testing.T) {
	bin := os.Getenv("WHEREBY_TEST_CHROME")
	if bin == "" {
		t.Skip("set WHEREBY_TEST_CHROME to run the Chrome regression test")
	}
	t.Setenv("TMPDIR", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	chrome, err := (browserSettings{headless: true}).start(ctx, bin)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := chrome.close(); err != nil {
			t.Error(err)
		}
	}()
	executor := cdp.WithExecutor(ctx, chromedp.FromContext(chrome.tab).Browser)
	pageCount := func() int {
		targets, err := target.GetTargets().Do(executor)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, info := range targets {
			if info.Type == "page" {
				count++
			}
		}
		return count
	}
	initial := pageCount()
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	tabs := make([]browserTab, 0, 5)
	for range 5 {
		tab, err := chrome.newTab(ctx, log)
		if err != nil {
			t.Fatal(err)
		}
		tabs = append(tabs, tab)
	}
	contexts, err := target.GetBrowserContexts().Do(executor)
	if err != nil {
		t.Fatal(err)
	}
	if len(contexts) > 1 || pageCount() != initial+len(tabs) {
		t.Fatalf("expected %d tabs in the default Chrome context, got %d contexts and %d pages", len(tabs), len(contexts), pageCount())
	}
	for _, tab := range tabs {
		if err := tab.close(); err != nil {
			t.Error(err)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for pageCount() > initial && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := pageCount(); got != initial {
		t.Fatalf("expected %d pages after closing tabs, got %d", initial, got)
	}
}

func TestTabsUseIndependentVirtualMedia(t *testing.T) {
	bin := os.Getenv("WHEREBY_TEST_CHROME")
	if bin == "" {
		t.Skip("set WHEREBY_TEST_CHROME to run the Chrome regression test")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	t.Setenv("TMPDIR", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	chrome, err := (browserSettings{headless: true}).start(ctx, bin)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := chrome.close(); err != nil {
			t.Error(err)
		}
	}()

	dir := t.TempDir()
	pageFile := filepath.Join(dir, "index.html")
	if err := os.WriteFile(pageFile, []byte("<!doctype html><title>virtual media</title>"), 0o600); err != nil {
		t.Fatal(err)
	}
	makePayload := func(color string) string {
		frames := filepath.Join(dir, color+"-frames")
		if err := os.MkdirAll(frames, 0o700); err != nil {
			t.Fatal(err)
		}
		audio := filepath.Join(dir, color+".mp3")
		args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
			"-f", "lavfi", "-i", "color=c=" + color + ":s=320x240:r=12",
			"-f", "lavfi", "-i", "anullsrc=r=24000:cl=mono",
			"-map", "0:V:0", "-vf", "fps=12", "-frames:v", "24", "-q:v", "5",
			filepath.Join(frames, "frame-%03d.jpg"),
			"-map", "1:a:0", "-t", "2", "-vn", "-ar", "24000", "-ac", "1",
			"-c:a", "libmp3lame", "-b:a", "32k", audio}
		if output, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); err != nil {
			t.Fatalf("generate %s frames: %v %s", color, err, output)
		}
		payload, err := tabMediaPayloadFromFiles(fileMedia{video: frames, audio: audio}, cameraFormatFor(profileLight))
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}

	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	var tabs []browserTab
	defer func() {
		for _, tab := range tabs {
			if err := tab.close(); err != nil {
				t.Error(err)
			}
		}
	}()
	openTab := func(payload string) {
		tab, err := chrome.newTab(ctx, log)
		if err != nil {
			t.Fatal(err)
		}
		work, cancelTab := context.WithCancel(tab.Context)
		closeTab := tab.close
		tab.Context = work
		tab.close = func() error {
			cancelTab()
			return closeTab()
		}
		tabs = append(tabs, tab)
		setup := roomSetup{hasMedia: true, grantMedia: true, watch: true, mediaClip: payload}
		if _, err := prepareRoomPage(ctx, tab, cancelTab, session{}, setup); err != nil {
			t.Fatal(err)
		}
		if err := chromedp.Run(tab.Context, chromedp.Navigate("file://"+pageFile)); err != nil {
			t.Fatal(err)
		}
	}
	// Open both tabs before requesting media so the first tab is in the background.
	openTab(makePayload("red"))
	openTab(makePayload("blue"))

	type mediaSample struct {
		Video  int    `json:"video"`
		Audio  int    `json:"audio"`
		RGB    [3]int `json:"rgb"`
		Frames int    `json:"frames"`
		Error  string `json:"error"`
	}
	probe := func(tab browserTab) (mediaSample, error) {
		var result mediaSample
		expression := `(async () => {
  const pc = new RTCPeerConnection({iceServers: []});
  const remote = new RTCPeerConnection({iceServers: []});
  const gatherICE = async connection => {
    if (connection.iceGatheringState === 'complete') return;
    await new Promise(resolve => {
      connection.onicegatheringstatechange = () => {
        if (connection.iceGatheringState === 'complete') resolve();
      };
    });
  };
  try {
    if (typeof globalThis.__wherebyBotMediaReport !== 'function') {
      throw new Error('virtual media was not installed by prepareRoomPage');
    }
    const stream = await navigator.mediaDevices.getUserMedia({video: true, audio: true});
    const received = new Promise(resolve => { remote.ontrack = e => resolve(e.track); });
    pc.addTrack(stream.getVideoTracks()[0], stream);
    await pc.setLocalDescription(await pc.createOffer());
    await gatherICE(pc);
    await remote.setRemoteDescription(pc.localDescription);
    await remote.setLocalDescription(await remote.createAnswer());
    await gatherICE(remote);
    await pc.setRemoteDescription(remote.localDescription);

    const video = document.createElement('video');
    video.muted = true;
    video.srcObject = new MediaStream([await received]);
    await video.play();
    const canvas = document.createElement('canvas');
    canvas.width = canvas.height = 10;
    const ctx = canvas.getContext('2d');
    ctx.drawImage(video, 0, 0, 10, 10);
    const pixel = ctx.getImageData(5, 5, 1, 1).data;
    const stats = await pc.getStats();
    let frames = 0;
    stats.forEach(s => { if (s.type === 'outbound-rtp') frames += s.framesEncoded || 0; });
    return {video: stream.getVideoTracks().length, audio: stream.getAudioTracks().length,
      rgb: [pixel[0], pixel[1], pixel[2]], frames};
  } catch (e) {
    return {error: String(e)};
  } finally {
    pc.close();
    remote.close();
  }
})()`
		var raw json.RawMessage
		if err := chromedp.Run(tab.Context, chromedp.ActionFunc(func(ctx context.Context) error {
			result, exp, err := runtime.Evaluate(expression).WithReturnByValue(true).WithAwaitPromise(true).Do(ctx)
			if err != nil {
				return err
			}
			if exp != nil {
				return exp
			}
			raw = json.RawMessage(result.Value)
			return nil
		})); err != nil {
			return result, err
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			return result, err
		}
		if result.Error != "" {
			return result, errors.New(result.Error)
		}
		return result, nil
	}

	var probes sync.WaitGroup
	samples := make([]mediaSample, len(tabs))
	failures := make([]error, len(tabs))
	for i, tab := range tabs {
		probes.Go(func() { samples[i], failures[i] = probe(tab) })
	}
	probes.Wait()
	for i, sample := range samples {
		if failures[i] != nil {
			t.Fatalf("tab %d virtual media failed: %v", i+1, failures[i])
		}
		t.Logf("tab %d receiver RGB=%v, encoded frames=%d", i+1, sample.RGB, sample.Frames)
		if sample.Video != 1 || sample.Audio != 1 || sample.Frames == 0 {
			t.Fatalf("tab %d received unexpected media: %+v", i+1, sample)
		}
	}
	red, blue := samples[0].RGB, samples[1].RGB
	if red[0] < 180 || red[1] > 80 || red[2] > 80 || blue[2] < 180 || blue[0] > 80 || blue[1] > 80 {
		t.Fatalf("expected red in the background tab and blue in the foreground tab, got %v and %v", red, blue)
	}
}
