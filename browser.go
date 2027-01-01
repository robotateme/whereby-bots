package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

const (
	browserSetupTimeout = 30 * time.Second
	browserCloseTimeout = 3 * time.Second
)

type browserSettings struct {
	headless bool
	media    fileMedia
}

type browserProcess struct {
	tab         context.Context
	stop        context.CancelFunc
	directory   string
	pendingTabs sync.WaitGroup
}

type browserTab struct {
	context.Context
	close func() error
}

func (settings browserSettings) start(ctx context.Context, bin string) (*browserProcess, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "whereby-chrome-")
	if err != nil {
		return nil, fmt.Errorf("create Chrome profile: %w", err)
	}

	opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	opts = append(opts, chromedp.ExecPath(bin),
		chromedp.UserDataDir(dir),
		chromedp.Flag("headless", settings.headless),
		chromedp.Flag("lang", "en-US"),
		chromedp.Flag("mute-audio", true),
		chromedp.Flag("autoplay-policy", "no-user-gesture-required"),
		chromedp.Flag("disable-extensions", true))
	if settings.media.hasVideo() {
		opts = append(opts, chromedp.Flag("use-fake-device-for-media-stream", true),
			chromedp.Flag("use-file-for-fake-video-capture", settings.media.video),
			chromedp.Flag("use-file-for-fake-audio-capture", settings.media.audio))
	} else {
		// Per-tab getUserMedia provides the media; Chrome only needs to expose
		// fake devices so enumerateDevices() and permission checks succeed.
		opts = append(opts, chromedp.Flag("use-fake-device-for-media-stream", true))
	}
	opts = append(opts,
		chromedp.Flag("disable-background-timer-throttling", true),
		chromedp.Flag("disable-backgrounding-occluded-windows", true),
		chromedp.Flag("disable-renderer-backgrounding", true))

	// Keep Chrome alive until its owner closes it, even after the run is canceled.
	process, cancelProcess := context.WithCancel(context.WithoutCancel(ctx))
	alloc, shutdown := chromedp.NewExecAllocator(process, opts...)
	tab, closeTab := chromedp.NewContext(alloc)
	chrome := &browserProcess{tab: tab, directory: dir, stop: func() {
		cancelProcess()
		closeTab()
		shutdown()
	}}
	if err := initializeChrome(ctx, tab, cancelProcess); err != nil {
		return nil, errors.Join(fmt.Errorf("start Chrome: %w", err), chrome.close())
	}
	return chrome, nil
}

// chromedp ties a newly opened target to the context used by its first Run.
func initializeChrome(ctx, tab context.Context, cancelTab context.CancelFunc, actions ...chromedp.Action) error {
	deadline, cancel := context.WithTimeout(ctx, browserSetupTimeout)
	defer cancel()
	if err := deadline.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(deadline, cancelTab)
	err := chromedp.Run(tab, actions...)
	stop()
	if deadline.Err() != nil {
		return deadline.Err()
	}
	return err
}

func (p *browserProcess) close() error {
	var closeErr error
	if p.tab.Err() == nil && chromedp.FromContext(p.tab).Browser != nil {
		ctx, cancel := context.WithTimeout(p.tab, browserCloseTimeout)
		if err := chromedp.Cancel(ctx); err != nil {
			closeErr = fmt.Errorf("close Chrome: %w", err)
		}
		cancel()
	}
	p.stop()
	p.pendingTabs.Wait()
	if err := os.RemoveAll(p.directory); err != nil {
		return errors.Join(closeErr, fmt.Errorf("remove Chrome profile %q: %w", p.directory, err))
	}
	return closeErr
}

func (p *browserProcess) newTab(ctx context.Context, log *slog.Logger) (browserTab, error) {
	if err := ctx.Err(); err != nil {
		return browserTab{}, err
	}
	type result struct {
		id  target.ID
		err error
	}
	created := make(chan result)
	p.pendingTabs.Go(func() {
		if ctx.Err() != nil {
			return
		}
		// Chrome can create the target after the caller times out. Keep
		// reading the response until we can hand off the ID or close the tab.
		chrome := chromedp.FromContext(p.tab).Browser
		id, err := target.CreateTarget("about:blank").Do(cdp.WithExecutor(p.tab, chrome))
		select {
		case created <- result{id: id, err: err}:
		case <-ctx.Done():
			if id != "" && p.tab.Err() == nil {
				logCleanup(log, "CHROME_TAB_CLEANUP_FAILED", p.closeTab(id))
			}
		case <-p.tab.Done():
		}
	})
	select {
	case result := <-created:
		if result.err != nil {
			return browserTab{}, fmt.Errorf("open Chrome tab: %w", result.err)
		}
		tab, closeTab := chromedp.NewContext(p.tab, chromedp.WithTargetID(result.id))
		return browserTab{Context: tab, close: func() error {
			closeTab()
			return p.closeTab(result.id)
		}}, nil
	case <-ctx.Done():
		return browserTab{}, ctx.Err()
	case <-p.tab.Done():
		return browserTab{}, p.tab.Err()
	}
}

func (p *browserProcess) closeTab(id target.ID) error {
	if p.tab.Err() != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(p.tab, browserCloseTimeout)
	defer cancel()
	chrome := chromedp.FromContext(p.tab).Browser
	if err := target.CloseTarget(id).Do(cdp.WithExecutor(ctx, chrome)); err != nil {
		// chromedp may have already closed the target when its context was canceled.
		if strings.Contains(err.Error(), "No target with given id found") {
			return nil
		}
		return fmt.Errorf("close Chrome tab %s: %w", id, err)
	}
	return nil
}
