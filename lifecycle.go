package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

const (
	joinPhase  = "join"
	stayPhase  = "stay"
	leavePhase = "leave"

	joinPoll     = 250 * time.Millisecond
	stayPoll     = time.Second
	stayWatchdog = 3 * time.Second
	leaveTimeout = 8 * time.Second
)

type observe func(context.Context, string, map[string]bool) (string, error)

type kicked struct{ remaining time.Duration }

func (k *kicked) Error() string { return "interrupted: KICKED" }

var errRoomRateLimited = errors.New("Whereby rate limited room access")

func lifecycle(root, join context.Context, duration, poll, stayPoll, knockInterval time.Duration, log *slog.Logger, changes <-chan struct{}, step observe) error {
	done := map[string]bool{}
	if err := joinRoom(join, poll, knockInterval, log, done, step); err != nil {
		return err
	}
	lastConnectedAt, err := stayInRoom(root, duration, stayPoll, log, changes, done, step)
	if kick, ok := err.(*kicked); ok && kick.remaining == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	return leaveRoom(root, poll, lastConnectedAt, log, done, step)
}

func joinRoom(ctx context.Context, poll, knockInterval time.Duration, log *slog.Logger, done map[string]bool, step observe) error {
	tick := time.NewTicker(poll)
	defer tick.Stop()
	var last string
	var nextKnock time.Time
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("join: %w", err)
		}
		done["KNOCK"] = time.Now().Before(nextKnock)
		state, err := step(ctx, joinPhase, done)
		if err != nil {
			return fmt.Errorf("join: %w", err)
		}
		if state == "KICKED" {
			log.Warn("KICKED", "phase", joinPhase, "detected_at", time.Now())
			return fmt.Errorf("join: %s", state)
		}
		if state == "KNOCK" || (state != last && state != "WAIT") {
			log.Info(state)
		}
		last = state
		switch state {
		case "CONNECTED":
			return nil
		case "RATE_LIMITED":
			log.Error("RATE_LIMITED", "message", errRoomRateLimited)
			return fmt.Errorf("join: %w", errRoomRateLimited)
		case "DENIED", "LEFT", "WRONG_NAME":
			return fmt.Errorf("join: %s", state)
		case "KNOCK":
			nextKnock = time.Now().Add(knockInterval)
		default:
			done[state] = true
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("join: %w", ctx.Err())
		case <-tick.C:
		}
	}
}

func stayInRoom(root context.Context, duration, poll time.Duration, log *slog.Logger, changes <-chan struct{}, done map[string]bool, step observe) (time.Time, error) {
	joinedAt := time.Now()
	lastConnectedAt := joinedAt
	stay, cancel := context.WithTimeout(root, duration)
	defer cancel()
	tick := time.NewTicker(poll)
	defer tick.Stop()

	for stay.Err() == nil {
		select {
		case <-stay.Done():
			continue
		case <-tick.C:
		case <-changes:
		}
		state, err := step(stay, stayPhase, done)
		observedAt := time.Now()
		if err == nil && state == "KICKED" {
			elapsed := observedAt.Sub(joinedAt)
			remaining := max(0, duration-elapsed)
			log.Warn("KICKED", "phase", stayPhase, "detected_at", observedAt,
				"last_seen_connected_at", lastConnectedAt, "time_in_room", elapsed, "remaining", remaining)
			if err := root.Err(); err != nil {
				return lastConnectedAt, err
			}
			return lastConnectedAt, &kicked{remaining: remaining}
		}
		if stay.Err() != nil {
			break
		}
		if err != nil {
			return lastConnectedAt, fmt.Errorf("stay: %w", err)
		}
		if state != "CONNECTED" {
			return lastConnectedAt, fmt.Errorf("interrupted: %s", state)
		}
		lastConnectedAt = observedAt
		if changes != nil {
			tick.Reset(stayWatchdog)
		}
	}
	return lastConnectedAt, root.Err()
}

func leaveRoom(root context.Context, poll time.Duration, lastConnectedAt time.Time, log *slog.Logger, done map[string]bool, step observe) error {
	leave, cancel := context.WithTimeout(root, leaveTimeout)
	defer cancel()
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		state, err := step(leave, leavePhase, done)
		if err != nil {
			return fmt.Errorf("leave unconfirmed: %w", err)
		}
		switch state {
		case "LEFT":
			log.Info("LEFT")
			return nil
		case "KICKED":
			log.Warn("KICKED", "phase", leavePhase, "detected_at", time.Now(), "last_seen_connected_at", lastConnectedAt)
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
