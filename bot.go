package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

//go:embed dom.js
var script string

const (
	joinPoll = 250 * time.Millisecond
	stayPoll = time.Second
)

type observe func(context.Context, string, map[string]bool) (string, error)

type kicked struct{ remaining time.Duration }

func (k *kicked) Error() string { return "interrupted: KICKED" }

func runBots(ctx context.Context, joinInterval time.Duration, bin string, media preparedMedia, sessions []session, log *slog.Logger) error {
	var group sync.WaitGroup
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
		group.Go(func() {
			sessionLog := log.With("bot_index", i+1, "bot", session.Nickname, "room", session.Room)
			if err := run(ctx, bin, media.forInput(session.media), session, sessionLog); err != nil {
				sessionLog.Error("SESSION_FAILED", "error", err)
				failures[i] = fmt.Errorf("%s: %w", session.Nickname, err)
			}
		})
	}
	group.Wait()
	return errors.Join(failures...)
}

func run(ctx context.Context, bin string, media fileMedia, session session, log *slog.Logger) error {
	opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	opts = append(opts, chromedp.ExecPath(bin), chromedp.Flag("headless", session.headless), chromedp.Flag("lang", "en-US"), chromedp.Flag("mute-audio", true), chromedp.Flag("disable-extensions", true))
	hasMedia := media.dir != ""
	if hasMedia {
		opts = append(opts, chromedp.Flag("use-fake-device-for-media-stream", true),
			chromedp.Flag("use-file-for-fake-video-capture", media.video),
			chromedp.Flag("use-file-for-fake-audio-capture", media.audio))
	}
	alloc, shutdown := chromedp.NewExecAllocator(ctx, opts...)
	defer shutdown()
	tab, closeTab := chromedp.NewContext(alloc)
	defer closeTab()
	if err := chromedp.Run(tab); err != nil {
		return err
	}
	block := chromedp.ActionFunc(func(ctx context.Context) error {
		for _, permission := range []string{"microphone", "camera"} {
			descriptor := &browser.PermissionDescriptor{Name: permission}
			params := browser.SetPermission(descriptor, browser.PermissionSettingDenied)
			if hasMedia {
				params = browser.SetPermission(descriptor, browser.PermissionSettingGranted).WithOrigin("https://whereby.com")
			}
			if err := params.Do(ctx); err != nil {
				return err
			}
		}
		pageScript := "globalThis.__wherebyBotStep = (" + script + ");"
		if hasMedia {
			pageScript += "\n" + fileMediaAudio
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
			err = lifecycle(tab, join, remaining, joinPoll, stayPoll, session.KnockInterval, attemptLog, step)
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

func lifecycle(root, join context.Context, duration, poll, stayPoll, knockInterval time.Duration, log *slog.Logger, step observe) error {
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
		case <-tick.C:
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
