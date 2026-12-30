package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

func TestLightTabTimeoutDisposesBrowserContexts(t *testing.T) {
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
		chrome.pendingContexts.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("late context creation did not finish")
	}
	remaining, err := target.GetBrowserContexts().Do(executor)
	if err != nil {
		t.Fatal(err)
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
	t.Logf("40 attempts, %d timed out, %d remaining contexts, %d pages (initially %d)",
		timedOut.Load(), len(remaining), pages(tabs), pages(initial))
	if timedOut.Load() == 0 || len(remaining) != 0 || pages(tabs) != pages(initial) {
		t.Fatal("expected timeouts with no leftover Chrome contexts or pages")
	}
	if strings.Contains(messages.String(), "CHROME_CONTEXT_CLEANUP_FAILED") {
		t.Fatal(messages.String())
	}
}
