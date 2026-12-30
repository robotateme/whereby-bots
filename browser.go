package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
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
	tab             context.Context
	stop            context.CancelFunc
	directory       string
	pendingContexts sync.WaitGroup
}

type browserTab struct {
	context.Context
	id    cdp.BrowserContextID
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
		chromedp.Flag("disable-extensions", true))
	if settings.media.hasVideo() {
		opts = append(opts, chromedp.Flag("use-fake-device-for-media-stream", true),
			chromedp.Flag("use-file-for-fake-video-capture", settings.media.video),
			chromedp.Flag("use-file-for-fake-audio-capture", settings.media.audio))
	}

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
	p.pendingContexts.Wait()
	if err := os.RemoveAll(p.directory); err != nil {
		return errors.Join(closeErr, fmt.Errorf("remove Chrome profile %q: %w", p.directory, err))
	}
	return closeErr
}

func (p *browserProcess) createContext(ctx context.Context, log *slog.Logger) (cdp.BrowserContextID, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	type result struct {
		id  cdp.BrowserContextID
		err error
	}
	created := make(chan result)
	p.pendingContexts.Go(func() {
		if ctx.Err() != nil {
			return
		}
		// Chrome can create the context after the caller times out. Keep
		// reading the response until we can hand off the ID or dispose of it.
		chrome := chromedp.FromContext(p.tab).Browser
		id, err := target.CreateBrowserContext().WithDisposeOnDetach(true).Do(cdp.WithExecutor(p.tab, chrome))
		select {
		case created <- result{id: id, err: err}:
		case <-ctx.Done():
			if id != "" && p.tab.Err() == nil {
				logCleanup(log, "CHROME_CONTEXT_CLEANUP_FAILED", p.disposeContext(id))
			}
		case <-p.tab.Done():
		}
	})
	select {
	case result := <-created:
		return result.id, result.err
	case <-ctx.Done():
		return "", ctx.Err()
	case <-p.tab.Done():
		return "", p.tab.Err()
	}
}

func (p *browserProcess) disposeContext(id cdp.BrowserContextID) error {
	ctx, cancel := context.WithTimeout(p.tab, browserCloseTimeout)
	defer cancel()
	chrome := chromedp.FromContext(p.tab).Browser
	if err := target.DisposeBrowserContext(id).Do(cdp.WithExecutor(ctx, chrome)); err != nil {
		return fmt.Errorf("dispose Chrome context %s: %w", id, err)
	}
	return nil
}

func (p *browserProcess) newTab(ctx context.Context, log *slog.Logger) (browserTab, error) {
	setup, cancel := context.WithTimeout(ctx, browserSetupTimeout)
	defer cancel()
	id, err := p.createContext(setup, log)
	if err != nil {
		return browserTab{}, fmt.Errorf("create Chrome context: %w", err)
	}

	// The first target in an isolated context needs its own window.
	chrome := chromedp.FromContext(p.tab).Browser
	executor := cdp.WithExecutor(setup, chrome)
	tabID, err := target.CreateTarget("about:blank").WithBrowserContextID(id).WithNewWindow(true).Do(executor)
	if err != nil {
		return browserTab{}, errors.Join(fmt.Errorf("open Chrome tab: %w", err), p.disposeContext(id))
	}
	tab, closeTab := chromedp.NewContext(p.tab, chromedp.WithTargetID(tabID))
	return browserTab{Context: tab, id: id, close: func() error {
		closeTab()
		return p.disposeContext(id)
	}}, nil
}
