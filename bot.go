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

type observe func(context.Context, string, map[string]bool) (string, error)

type kicked struct{ remaining time.Duration }

func (k *kicked) Error() string { return "interrupted: KICKED" }

func runBots(ctx context.Context, joinInterval time.Duration, bin string, media preparedMedia, sessions []session) error {
	var group sync.WaitGroup
	failures := make([]error, len(sessions))
	for i, session := range sessions {
		if i > 0 && joinInterval > 0 {
			select {
			case <-time.After(joinInterval):
			case <-ctx.Done():
			}
		}
		if err := ctx.Err(); err != nil {
			failures[i] = err
			break
		}
		group.Go(func() {
			if err := run(ctx, bin, media[session.mediaFile], session); err != nil {
				slog.Error("SESSION_FAILED", "bot", session.Nickname, "error", err)
				failures[i] = fmt.Errorf("%s: %w", session.Nickname, err)
			}
		})
	}
	group.Wait()
	return errors.Join(failures...)
}

func run(ctx context.Context, bin string, media fileMedia, session session) error {
	log := slog.With("bot", session.Nickname)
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
		if hasMedia {
			_, err := page.AddScriptToEvaluateOnNewDocument(fileMediaAudio).Do(ctx)
			return err
		}
		return nil
	})
	if err := chromedp.Run(tab, block); err != nil {
		return err
	}
	name, _ := json.Marshal(session.Nickname)
	step := func(ctx context.Context, phase string, done map[string]bool) (string, error) {
		flags, _ := json.Marshal(done)
		exp := fmt.Sprintf("(%s)(%s,%q,%s,%t)", script, name, phase, flags, hasMedia)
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
		if result.State == "MIC_ON" || result.State == "CAMERA_ON" {
			log.Info(result.State)
			done[result.State] = true
			return "CONNECTED", nil
		}
		return result.State, nil
	}
	remaining := session.Duration
	for {
		join, cancel := context.WithTimeout(tab, session.JoinTimeout)
		log.Info("PAGE_LOADING")
		err := chromedp.Run(join, chromedp.Navigate(session.address))
		if err == nil {
			err = lifecycle(tab, join, remaining, 250*time.Millisecond, session.KnockInterval, log, step)
		}
		cancel()
		var kick *kicked
		if !session.RejoinOnKick || !errors.As(err, &kick) || ctx.Err() != nil {
			return err
		}
		remaining = kick.remaining
		log.Info("REJOINING_AFTER_KICK", "remaining", remaining)
	}
}

func lifecycle(root, join context.Context, duration, poll, knockInterval time.Duration, log *slog.Logger, step observe) error {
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
		if state == "KNOCK" || (state != last && state != "WAIT") {
			log.Info(state)
		}
		last = state
		switch state {
		case "CONNECTED":
			goto joined
		case "DENIED", "KICKED", "LEFT", "WRONG_NAME":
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
	stay, end := context.WithTimeout(root, duration)
	defer end()
	for stay.Err() == nil {
		select {
		case <-stay.Done():
		case <-tick.C:
			state, err := step(stay, "stay", done)
			if stay.Err() != nil {
				break
			}
			if err != nil {
				return err
			}
			if state == "KICKED" {
				if remaining := duration - time.Since(joinedAt); remaining > 0 {
					return &kicked{remaining: remaining}
				}
				log.Info("KICKED_AT_END")
				return nil
			}
			if state != "CONNECTED" {
				return fmt.Errorf("interrupted: %s", state)
			}
		}
	}
	if err := root.Err(); err != nil {
		return err
	}
	leave, stop := context.WithTimeout(root, 8*time.Second)
	defer stop()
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
			log.Info("KICKED_AT_END")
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
