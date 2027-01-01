package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sync"
	"time"

	"github.com/chromedp/chromedp"
)

type browserGroup struct {
	once     sync.Once
	process  *browserProcess
	startErr error
}

func (group *browserGroup) browser(ctx context.Context, bin string, settings browserSettings) (*browserProcess, error) {
	group.once.Do(func() {
		group.process, group.startErr = settings.start(ctx, bin)
	})
	return group.process, group.startErr
}

func (group *browserGroup) close(log *slog.Logger) {
	if group.process != nil {
		logCleanup(log, "CHROME_CLEANUP_FAILED", group.process.close())
		group.process = nil
	}
}

func waitForRoom(ctx context.Context, bin string, target session, log *slog.Logger) error {
	watcher := target
	watcher.Nickname = target.Nickname + " Room Monitor"
	watcher.address = watcher.Room + "?" + url.Values{"displayName": {watcher.Nickname}}.Encode()
	watcher.media = mediaInput{}
	watcher.lowData = false
	watchLog := log.With("bot", watcher.Nickname, "room", watcher.Room)
	watchLog.Info("ROOM_WATCHER_START")

	chrome, err := (browserSettings{headless: watcher.headless}).start(ctx, bin)
	if err != nil {
		return fmt.Errorf("start room watcher: %w", err)
	}
	defer func() { logCleanup(watchLog, "ROOM_WATCHER_CHROME_CLEANUP_FAILED", chrome.close()) }()

	tabCtx, cancelTab := context.WithCancel(chrome.tab)
	defer cancelTab()
	tab := browserTab{Context: tabCtx}
	room, err := prepareRoomPage(ctx, tab, cancelTab, watcher, roomSetup{})
	if err != nil {
		return fmt.Errorf("prepare room watcher: %w", err)
	}
	if err := chromedp.Run(tabCtx, chromedp.Navigate(watcher.address)); err != nil {
		return fmt.Errorf("open room watcher page: %w", err)
	}
	joinCtx, cancelJoin := context.WithTimeout(tabCtx, watcher.JoinTimeout)
	defer cancelJoin()
	step := func(ctx context.Context, phase string, done map[string]bool) (string, error) {
		return room.observe(ctx, phase, done, watchLog)
	}
	if err := joinRoom(joinCtx, joinPoll, watcher.KnockInterval, watchLog, make(map[string]bool), step); err != nil {
		return fmt.Errorf("room watcher: %w", err)
	}
	watchLog.Info("ROOM_WATCHER_CONNECTED")
	return nil
}

func runBots(ctx context.Context, joinInterval time.Duration, bin string, media preparedMedia, sessions []session, profile runProfile, log *slog.Logger) error {
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	settingsFor := make([]browserSettings, len(sessions))
	setups := make([]roomSetup, len(sessions))
	anyMedia := false
	for _, session := range sessions {
		if session.media != (mediaInput{}) {
			anyMedia = true
		}
	}
	var shared *browserGroup
	if profile == profileLight && len(sessions) > 0 {
		shared = &browserGroup{}
		defer shared.close(log)
		first := sessions[0].headless
		for i, session := range sessions {
			if session.headless != first {
				return fmt.Errorf("light profile needs one Chrome session: bot %d has different browser.headless", i+1)
			}
			clip := media.clipFor(session.media)
			if session.media != (mediaInput{}) && clip == "" {
				return fmt.Errorf("light profile: bot %d has no prepared media clip", i+1)
			}
			settingsFor[i] = browserSettings{headless: first}
			setups[i] = roomSetup{
				hasMedia:   session.media != (mediaInput{}),
				grantMedia: anyMedia,
				watch:      true,
				mediaClip:  clip,
			}
		}
	} else {
		for i, session := range sessions {
			settings := browserSettings{headless: session.headless, media: media.forInput(session.media)}
			settingsFor[i] = settings
			setups[i] = roomSetup{
				hasMedia:   settings.media.hasVideo(),
				grantMedia: settings.media.hasVideo(),
			}
		}
	}

	var workers sync.WaitGroup
	failures := make([]error, len(sessions))
	for i, session := range sessions {
		if i > 0 && joinInterval > 0 {
			timer := time.NewTimer(joinInterval)
			select {
			case <-timer.C:
			case <-runCtx.Done():
				timer.Stop()
			}
		}
		if err := runCtx.Err(); err != nil {
			failures[i] = err
			break
		}
		settings := settingsFor[i]
		setup := setups[i]
		workers.Go(func() {
			sessionLog := log.With("bot_index", i+1, "bot", session.Nickname, "room", session.Room)
			if err := runBot(runCtx, bin, settings, shared, session, setup, sessionLog); err != nil {
				sessionLog.Error("SESSION_FAILED", "error", err)
				failures[i] = fmt.Errorf("%s: %w", session.Nickname, err)
				if errors.Is(err, errRoomRateLimited) {
					cancelRun()
				}
			}
		})
	}
	workers.Wait()
	return errors.Join(failures...)
}

func runBot(ctx context.Context, bin string, settings browserSettings, group *browserGroup, session session, setup roomSetup, log *slog.Logger) error {
	var tab browserTab
	if group == nil {
		chrome, err := settings.start(ctx, bin)
		if err != nil {
			return err
		}
		defer func() { logCleanup(log, "CHROME_CLEANUP_FAILED", chrome.close()) }()
		tab.Context = chrome.tab
	} else {
		chrome, err := group.browser(ctx, bin, settings)
		if err != nil {
			return err
		}
		tab, err = chrome.newTab(ctx, log)
		if err != nil {
			return err
		}
		defer func() { logCleanup(log, "CHROME_TAB_CLEANUP_FAILED", tab.close()) }()
	}

	work, cancelTab := context.WithCancel(tab.Context)
	defer cancelTab()
	stop := context.AfterFunc(ctx, cancelTab)
	defer stop()
	tab.Context = work
	room, err := prepareRoomPage(ctx, tab, cancelTab, session, setup)
	if err != nil {
		return fmt.Errorf("prepare room page: %w", err)
	}

	remaining := session.Duration
	for attempt := 1; ; attempt++ {
		attemptLog := log.With("attempt", attempt)
		if attempt > 1 {
			attemptLog.Info("RECONNECT_ATTEMPT", "remaining", remaining)
		}
		err := runAttempt(work, room, session, remaining, attempt > 1, attemptLog)
		var kick *kicked
		if !session.RejoinOnKick || !errors.As(err, &kick) || ctx.Err() != nil {
			return err
		}
		remaining = kick.remaining
		attemptLog.Info("REJOINING_AFTER_KICK", "next_attempt", attempt+1, "remaining", remaining)
	}
}

func runAttempt(tab context.Context, room roomPage, session session, duration time.Duration, reconnect bool, log *slog.Logger) error {
	join, cancel := context.WithTimeout(tab, session.JoinTimeout)
	defer cancel()

	connected, lowDataEnabled, statusLogged := false, false, false
	step := func(ctx context.Context, phase string, done map[string]bool) (string, error) {
		state, err := room.observe(ctx, phase, done, log)
		lowDataEnabled = done["LOW_DATA_ENABLED"]
		if err == nil && phase == joinPhase && state == "CONNECTED" {
			connected = true
			if !statusLogged && room.mediaClip {
				statusLogged = true
				room.mediaStatus(tab, log)
			}
			cancel()
			if reconnect {
				log.Info("RECONNECT_SUCCEEDED")
			}
		}
		return state, err
	}

	log.Info("PAGE_LOADING")
	err := chromedp.Run(join, chromedp.Navigate(session.address))
	if err == nil {
		err = lifecycle(tab, join, duration, joinPoll, stayPoll, session.KnockInterval, log, room.changes, step)
	} else {
		err = fmt.Errorf("navigate to room: %w", err)
	}
	if connected && session.lowData && !lowDataEnabled {
		log.Warn("LOW_DATA_UNCONFIRMED")
	}
	if reconnect && !connected && err != nil {
		log.Warn("RECONNECT_FAILED", "error", err)
	}
	if errors.Is(err, context.DeadlineExceeded) && !connected {
		room.snapshot(tab, log)
	}
	return err
}
