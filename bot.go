package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

//go:embed dom.js
var script string

const (
	joinPoll          = 250 * time.Millisecond
	stayPoll          = time.Second
	stayWatchdog      = 3 * time.Second
	domChangedBinding = "__wherebyBotDOMChanged"
)

const watchRoomDOM = `binding => {
  if (window !== window.top) return;
  let scheduled = false;
  new MutationObserver(() => {
    if (scheduled) return;
    scheduled = true;
    setTimeout(() => {
      scheduled = false;
      globalThis[binding]('');
    }, 750);
  }).observe(document, {
    subtree: true, childList: true, characterData: true, attributes: true,
    attributeFilter: ['aria-label', 'aria-hidden', 'aria-disabled', 'aria-checked', 'disabled', 'hidden', 'class', 'style'],
  });
}`

type observe func(context.Context, string, map[string]bool) (string, error)

type kicked struct{ remaining time.Duration }

func (k *kicked) Error() string { return "interrupted: KICKED" }

func runBots(ctx context.Context, joinInterval time.Duration, bin string, media preparedMedia, sessions []session, profile runProfile, log *slog.Logger) error {
	var group sync.WaitGroup
	failures := make([]error, len(sessions))
	settingsFor := make([]browserSettings, len(sessions))
	groupSizes := make(map[browserSettings]int)
	for i, session := range sessions {
		settings := browserSettings{headless: session.headless, media: media.forInput(session.media)}
		settingsFor[i] = settings
		if profile == profileLight {
			groupSizes[settings]++
		}
	}
	browsers := make(map[browserSettings]*sharedBrowser)
	for i, session := range sessions {
		if i > 0 && joinInterval > 0 {
			timer := time.NewTimer(joinInterval)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
			}
		}
		if err := ctx.Err(); err != nil {
			failures[i] = err
			break
		}
		settings := settingsFor[i]
		var shared *sharedBrowser
		if groupSizes[settings] > 1 {
			shared = browsers[settings]
			if shared == nil {
				parent, closeBrowser := settings.newBrowser(ctx, bin)
				shared = &sharedBrowser{
					parent: parent,
					start: sync.OnceValue(func() error {
						return chromedp.Run(parent)
					}),
					close: sync.OnceFunc(closeBrowser),
				}
				shared.remaining.Store(int64(groupSizes[settings]))
				defer shared.close()
				browsers[settings] = shared
			}
		}
		group.Go(func() {
			if shared != nil {
				defer func() {
					if shared.remaining.Add(-1) == 0 {
						shared.close()
					}
				}()
			}
			sessionLog := log.With("bot_index", i+1, "bot", session.Nickname, "room", session.Room)
			if err := settings.run(ctx, bin, shared, session, profile, sessionLog); err != nil {
				sessionLog.Error("SESSION_FAILED", "error", err)
				failures[i] = fmt.Errorf("%s: %w", session.Nickname, err)
			}
		})
	}
	group.Wait()
	return errors.Join(failures...)
}

type browserSettings struct {
	headless bool
	media    fileMedia
}

type sharedBrowser struct {
	parent    context.Context
	start     func() error
	close     func()
	remaining atomic.Int64
}

func (shared *sharedBrowser) newTab() (context.Context, cdp.BrowserContextID, context.CancelFunc, error) {
	if err := shared.start(); err != nil {
		return nil, "", nil, err
	}
	chrome := chromedp.FromContext(shared.parent).Browser
	executor := cdp.WithExecutor(shared.parent, chrome)
	id, err := target.CreateBrowserContext().WithDisposeOnDetach(true).Do(executor)
	if err != nil {
		return nil, "", nil, err
	}
	dispose := func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(shared.parent), time.Second)
		defer cancel()
		_ = target.DisposeBrowserContext(id).Do(cdp.WithExecutor(cleanup, chrome))
	}
	// Each isolated context needs its own first window.
	tabID, err := target.CreateTarget("about:blank").WithBrowserContextID(id).WithNewWindow(true).Do(executor)
	if err != nil {
		dispose()
		return nil, "", nil, err
	}
	tab, closeTab := chromedp.NewContext(shared.parent, chromedp.WithTargetID(tabID))
	return tab, id, func() {
		closeTab()
		dispose()
	}, nil
}

func (settings browserSettings) newBrowser(ctx context.Context, bin string) (context.Context, context.CancelFunc) {
	opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	opts = append(opts, chromedp.ExecPath(bin), chromedp.Flag("headless", settings.headless), chromedp.Flag("lang", "en-US"), chromedp.Flag("mute-audio", true), chromedp.Flag("disable-extensions", true))
	if settings.media.video != "" {
		opts = append(opts, chromedp.Flag("use-fake-device-for-media-stream", true),
			chromedp.Flag("use-file-for-fake-video-capture", settings.media.video),
			chromedp.Flag("use-file-for-fake-audio-capture", settings.media.audio))
	}
	alloc, shutdown := chromedp.NewExecAllocator(ctx, opts...)
	tab, closeTab := chromedp.NewContext(alloc)
	return tab, func() {
		closeTab()
		shutdown()
	}
}

func (settings browserSettings) run(ctx context.Context, bin string, shared *sharedBrowser, session session, profile runProfile, log *slog.Logger) error {
	var tab context.Context
	var contextID cdp.BrowserContextID
	var closeTab context.CancelFunc
	if shared == nil {
		tab, closeTab = settings.newBrowser(ctx, bin)
	} else {
		var err error
		tab, contextID, closeTab, err = shared.newTab()
		if err != nil {
			return err
		}
	}
	defer closeTab()
	hasMedia := settings.media.video != ""
	var changes chan struct{}
	if profile == profileLight {
		changes = make(chan struct{}, 1)
		chromedp.ListenTarget(tab, func(event any) {
			if call, ok := event.(*runtime.EventBindingCalled); ok && call.Name == domChangedBinding {
				select {
				case changes <- struct{}{}:
				default:
				}
			}
		})
	}
	block := chromedp.ActionFunc(func(ctx context.Context) error {
		chrome := chromedp.FromContext(ctx)
		executor := cdp.WithExecutor(ctx, chrome.Browser)
		for _, permission := range []string{"microphone", "camera"} {
			descriptor := &browser.PermissionDescriptor{Name: permission}
			params := browser.SetPermission(descriptor, browser.PermissionSettingDenied)
			if hasMedia {
				params = browser.SetPermission(descriptor, browser.PermissionSettingGranted).WithOrigin("https://whereby.com")
			}
			if contextID != "" {
				params = params.WithBrowserContextID(contextID)
			}
			if err := params.Do(executor); err != nil {
				return err
			}
		}
		pageScript := "globalThis.__wherebyBotStep = (" + script + ");"
		if hasMedia {
			pageScript += "\n" + fileMediaAudio
		}
		if changes != nil {
			if err := runtime.AddBinding(domChangedBinding).Do(ctx); err != nil {
				return err
			}
			pageScript += "\n(" + watchRoomDOM + ")(" + fmt.Sprintf("%q", domChangedBinding) + ");"
		}
		_, err := page.AddScriptToEvaluateOnNewDocument(pageScript).Do(ctx)
		return err
	})
	if err := chromedp.Run(tab, block); err != nil {
		return err
	}
	name, _ := json.Marshal(session.Nickname)
	observePage := func(ctx context.Context, phase string, done map[string]bool, log *slog.Logger) (string, error) {
		flags, _ := json.Marshal(done)
		exp := fmt.Sprintf("globalThis.__wherebyBotStep(%s,%q,%s,%t,%t)", name, phase, flags, hasMedia, session.lowData)
		var result struct {
			State string `json:"state"`
			Click *struct {
				X float64 `json:"x"`
				Y float64 `json:"y"`
			} `json:"click"`
		}
		if err := chromedp.Run(ctx, chromedp.Evaluate(exp, &result)); err != nil {
			return "", err
		}
		if result.Click != nil {
			if err := chromedp.Run(ctx, chromedp.MouseClickXY(result.Click.X, result.Click.Y)); err != nil {
				return "", fmt.Errorf("%s: %w", result.State, err)
			}
		}
		switch result.State {
		case "MIC_ON", "CAMERA_ON", "LOW_DATA_SETTINGS", "LOW_DATA_ADVANCED", "LOW_DATA_TOGGLE", "LOW_DATA_ENABLED":
			log.Info(result.State)
			done[result.State] = true
			return "CONNECTED", nil
		}
		return result.State, nil
	}
	remaining := session.Duration
	for attempt := 1; ; attempt++ {
		attemptLog := log.With("attempt", attempt)
		if attempt > 1 {
			attemptLog.Info("RECONNECT_ATTEMPT", "remaining", remaining)
		}
		connected := false
		lowDataEnabled := false
		step := func(ctx context.Context, phase string, done map[string]bool) (string, error) {
			state, err := observePage(ctx, phase, done, attemptLog)
			lowDataEnabled = done["LOW_DATA_ENABLED"]
			if err == nil && phase == "join" && state == "CONNECTED" {
				connected = true
				if attempt > 1 {
					attemptLog.Info("RECONNECT_SUCCEEDED")
				}
			}
			return state, err
		}
		join, cancel := context.WithTimeout(tab, session.JoinTimeout)
		attemptLog.Info("PAGE_LOADING")
		err := chromedp.Run(join, chromedp.Navigate(session.address))
		if err == nil {
			err = lifecycle(tab, join, remaining, joinPoll, stayPoll, session.KnockInterval, attemptLog, changes, step)
		}
		cancel()
		if connected && session.lowData && !lowDataEnabled {
			attemptLog.Warn("LOW_DATA_UNCONFIRMED")
		}
		if attempt > 1 && !connected && err != nil {
			attemptLog.Warn("RECONNECT_FAILED", "error", err)
		}
		var kick *kicked
		if !session.RejoinOnKick || !errors.As(err, &kick) || ctx.Err() != nil {
			return err
		}
		remaining = kick.remaining
		attemptLog.Info("REJOINING_AFTER_KICK", "next_attempt", attempt+1, "remaining", remaining)
	}
}

func lifecycle(root, join context.Context, duration, poll, stayPoll, knockInterval time.Duration, log *slog.Logger, changes <-chan struct{}, step observe) error {
	done := map[string]bool{}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	phase := "join"
	ctx := join
	var last string
	var nextKnock time.Time
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%s: %w", phase, err)
		}
		done["KNOCK"] = time.Now().Before(nextKnock)
		state, err := step(ctx, phase, done)
		if err != nil {
			return fmt.Errorf("%s: %w", phase, err)
		}
		if state == "KICKED" {
			log.Warn("KICKED", "phase", phase, "detected_at", time.Now())
			return fmt.Errorf("join: %s", state)
		}
		if state == "KNOCK" || (state != last && state != "WAIT") {
			log.Info(state)
		}
		last = state
		switch state {
		case "CONNECTED":
			goto joined
		case "DENIED", "LEFT", "WRONG_NAME":
			return fmt.Errorf("join: %s", state)
		case "KNOCK":
			nextKnock = time.Now().Add(knockInterval)
		default:
			done[state] = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
joined:
	joinedAt := time.Now()
	lastConnectedAt := joinedAt
	tick.Reset(stayPoll)
	stay, end := context.WithTimeout(root, duration)
	defer end()
	for stay.Err() == nil {
		select {
		case <-stay.Done():
			continue
		case <-tick.C:
		case <-changes:
		}
		state, err := step(stay, "stay", done)
		observedAt := time.Now()
		if err == nil && state == "KICKED" {
			elapsed := observedAt.Sub(joinedAt)
			remaining := max(0, duration-elapsed)
			log.Warn("KICKED", "phase", "stay", "detected_at", observedAt,
				"last_seen_connected_at", lastConnectedAt, "time_in_room", elapsed, "remaining", remaining)
			if err := root.Err(); err != nil {
				return err
			}
			if remaining > 0 {
				return &kicked{remaining: remaining}
			}
			return nil
		}
		if stay.Err() != nil {
			break
		}
		if err != nil {
			return err
		}
		if state != "CONNECTED" {
			return fmt.Errorf("interrupted: %s", state)
		}
		lastConnectedAt = observedAt
		if changes != nil {
			tick.Reset(stayWatchdog)
		}
	}
	if err := root.Err(); err != nil {
		return err
	}
	leave, stop := context.WithTimeout(root, 8*time.Second)
	defer stop()
	tick.Reset(poll)
	for {
		state, err := step(leave, "leave", done)
		if err != nil {
			return err
		}
		if state == "LEFT" {
			log.Info("LEFT")
			return nil
		}
		if state == "KICKED" {
			log.Warn("KICKED", "phase", "leave", "detected_at", time.Now(), "last_seen_connected_at", lastConnectedAt)
			return nil
		}
		done[state] = true
		select {
		case <-leave.Done():
			return fmt.Errorf("leave unconfirmed: %w", leave.Err())
		case <-tick.C:
		}
	}
}
