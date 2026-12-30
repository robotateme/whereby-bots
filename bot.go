package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/chromedp"
)

type browserGroup struct {
	remaining atomic.Int64
	once      sync.Once
	process   *browserProcess
	startErr  error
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

func runBots(ctx context.Context, joinInterval time.Duration, bin string, media preparedMedia, sessions []session, profile runProfile, log *slog.Logger) error {
	settingsFor := make([]browserSettings, len(sessions))
	browsers := make(map[browserSettings]*browserGroup)
	for i, session := range sessions {
		settings := browserSettings{headless: session.headless, media: media.forInput(session.media)}
		settingsFor[i] = settings
		if profile == profileLight {
			if browsers[settings] == nil {
				browsers[settings] = &browserGroup{}
			}
			browsers[settings].remaining.Add(1)
		}
	}
	for settings, browser := range browsers {
		if browser.remaining.Load() == 1 {
			delete(browsers, settings)
		}
	}
	defer func() {
		for _, browser := range browsers {
			browser.close(log)
		}
	}()

	var workers sync.WaitGroup
	failures := make([]error, len(sessions))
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
		browser := browsers[settings]
		workers.Go(func() {
			sessionLog := log.With("bot_index", i+1, "bot", session.Nickname, "room", session.Room)
			if browser != nil {
				defer func() {
					if browser.remaining.Add(-1) == 0 {
						browser.close(sessionLog)
					}
				}()
			}
			if err := runBot(ctx, bin, settings, browser, session, profile == profileLight, sessionLog); err != nil {
				sessionLog.Error("SESSION_FAILED", "error", err)
				failures[i] = fmt.Errorf("%s: %w", session.Nickname, err)
			}
		})
	}
	workers.Wait()
	return errors.Join(failures...)
}

func runBot(ctx context.Context, bin string, settings browserSettings, group *browserGroup, session session, watch bool, log *slog.Logger) error {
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
		defer func() { logCleanup(log, "CHROME_CONTEXT_CLEANUP_FAILED", tab.close()) }()
	}

	work, cancelTab := context.WithCancel(tab.Context)
	defer cancelTab()
	stop := context.AfterFunc(ctx, cancelTab)
	defer stop()
	tab.Context = work
	room, err := prepareRoomPage(ctx, tab, cancelTab, session, settings.media.hasVideo(), watch)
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

	connected, lowDataEnabled := false, false
	step := func(ctx context.Context, phase string, done map[string]bool) (string, error) {
		state, err := room.observe(ctx, phase, done, log)
		lowDataEnabled = done["LOW_DATA_ENABLED"]
		if err == nil && phase == joinPhase && state == "CONNECTED" {
			connected = true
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
	return err
}
