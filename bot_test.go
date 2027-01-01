package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	const yaml = `profile: light
bot:
  nickname: "A & B"
  room: "https://whereby.com/test-room"
  duration: 30s
  join_timeout: 60s
media:
  file: "fixtures/example.mp4"
log:
  file: "logs/test.log"
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Bot.Count != 1 || c.Bot.KnockInterval != 3*time.Second || c.Bot.JoinInterval != 0 {
		t.Fatalf("unexpected defaults: %+v", c.Bot)
	}
	if c.Profile != profileLight {
		t.Fatalf("unexpected profile: %q", c.Profile)
	}
	if want := filepath.Join(filepath.Dir(path), "fixtures", "example.mp4"); c.Media.File != want {
		t.Fatalf("media path: got %q, want %q", c.Media.File, want)
	}
	if want := filepath.Join(filepath.Dir(path), "logs", "test.log"); c.Log.File != want {
		t.Fatalf("log path: got %q, want %q", c.Log.File, want)
	}
	c.Bot.Count = 2
	sessions, err := c.sessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 || sessions[0].Nickname != "A & B" || !strings.HasSuffix(sessions[0].address, "displayName=A+%26+B") ||
		sessions[1].Nickname != "A & B 2" || !strings.HasSuffix(sessions[1].address, "displayName=A+%26+B+2") {
		t.Fatal(sessions)
	}
	c.Profile = "unknown"
	if _, err := c.sessions(); err == nil || !strings.Contains(err.Error(), "unknown profile") {
		t.Fatalf("expected a profile error, got %v", err)
	}
	c.Profile = profileStandard
	c.Bot.JoinInterval = -time.Second
	if _, err := c.sessions(); err == nil {
		t.Fatal("accepted negative join_interval")
	}
	c.Bot.JoinInterval = 0
	c.Bot.Room = "https://whereby.com.example.org/test"
	if _, err := c.sessions(); err == nil {
		t.Fatal("accepted a different host")
	}

	if err := os.WriteFile(path, []byte(yaml+"unknown: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path); err == nil || !strings.Contains(err.Error(), "field unknown not found") {
		t.Fatalf("expected an unknown field error, got %v", err)
	}
}

func TestConfigResourceLimits(t *testing.T) {
	makeConfig := func(profile runProfile, count int) Config {
		config := Config{Profile: profile}
		config.Bot.Count = count
		config.Bot.Nickname = "Test"
		config.Bot.Room = "https://whereby.com/test-room"
		config.Bot.Duration = time.Minute
		config.Bot.JoinTimeout = time.Minute
		config.Bot.KnockInterval = 5 * time.Second
		return config
	}

	if _, err := makeConfig(profileStandard, maxStandardBots+1).sessions(); err == nil || !strings.Contains(err.Error(), "standard profile limit") {
		t.Fatalf("expected standard bot limit, got %v", err)
	}
	if _, err := makeConfig(profileLight, maxLightBots+1).sessions(); err == nil || !strings.Contains(err.Error(), "light profile limit") {
		t.Fatalf("expected light bot limit, got %v", err)
	}

	config := makeConfig(profileLight, 1)
	config.Bot.Duration = maxBotDuration + time.Second
	if _, err := config.sessions(); err == nil || !strings.Contains(err.Error(), "duration exceeds") {
		t.Fatalf("expected session duration limit, got %v", err)
	}
	config.Bot.Duration = time.Minute
	config.Bot.JoinTimeout = maxJoinTimeout + time.Second
	if _, err := config.sessions(); err == nil || !strings.Contains(err.Error(), "join_timeout exceeds") {
		t.Fatalf("expected join timeout limit, got %v", err)
	}
	config.Bot.JoinTimeout = time.Minute
	config.Bot.KnockInterval = maxKnockInterval + time.Second
	if _, err := config.sessions(); err == nil || !strings.Contains(err.Error(), "knock_interval exceeds") {
		t.Fatalf("expected knock interval limit, got %v", err)
	}
}

func TestConfigRejectsTestNoiseWithMedia(t *testing.T) {
	config := Config{Profile: profileStandard}
	config.Bot.Count = 1
	config.Bot.Nickname = "Test"
	config.Bot.Room = "https://whereby.com/test-room"
	config.Bot.Duration = time.Minute
	config.Bot.JoinTimeout = time.Minute
	config.Bot.KnockInterval = 5 * time.Second
	config.Media.File = "clip.mp4"
	config.Media.TestNoise = true
	if _, err := config.sessions(); err == nil || !strings.Contains(err.Error(), "media.test_noise") {
		t.Fatalf("expected test noise/media conflict, got %v", err)
	}
}

func TestBotOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	const yaml = `bot:
  nickname: Guest
  room: https://whereby.com/common-test-room
  count: 10
  duration: 30s
  join_timeout: 60s
  rejoin_on_kick: true
browser:
  headless: true
media:
  file: video/common.mp4
bot_overrides:
  10:
    room: https://whereby.com/another-test-room
    duration: 10s
    rejoin_on_kick: false
    browser:
      headless: false
    media:
      file: video/other.mp4
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := c.sessions()
	if err != nil || len(sessions) != 10 {
		t.Fatalf("expected 10 sessions, got %d: %v", len(sessions), err)
	}
	for _, session := range sessions[:9] {
		if session.Room != c.Bot.Room || session.media != (mediaInput{video: c.Media.File, audio: c.Media.File}) || session.Duration != c.Bot.Duration ||
			!session.headless || !session.RejoinOnKick {
			t.Fatalf("default session: %+v", session)
		}
	}
	special := sessions[9]
	other := filepath.Join(filepath.Dir(path), "video", "other.mp4")
	if special.address != "https://whereby.com/another-test-room?displayName=Guest+10" || special.Duration != 10*time.Second ||
		special.media != (mediaInput{video: other, audio: other}) || special.headless || special.RejoinOnKick ||
		special.JoinTimeout != 60*time.Second || special.KnockInterval != 3*time.Second {
		t.Fatalf("overridden session: %+v", special)
	}

	override := c.BotOverrides[10]
	empty := ""
	override.Room = nil
	override.Media.File = &empty
	c.BotOverrides[10] = override
	sessions, err = c.sessions()
	if err != nil || len(sessions) != 10 || sessions[9].media != (mediaInput{}) || sessions[9].Room != c.Bot.Room {
		t.Fatalf("expected media off and inherited room: %v", err)
	}

	c.BotOverrides[11] = botOverride{}
	if _, err := c.sessions(); err == nil {
		t.Fatal("accepted an override outside the bot count")
	}
}

func TestSeparateMedia(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	const yaml = `bot:
  nickname: Guest
  room: https://whereby.com/test-room
  count: 4
  duration: 30s
  join_timeout: 60s
media:
  video: media/animation.gif
  audio: media/voice.mp3
bot_overrides:
  2:
    media:
      audio: media/other.mp3
  3:
    media:
      file: media/clip.mp4
  4:
    media:
      file: ""
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := config.sessions()
	if err != nil || len(sessions) != 4 {
		t.Fatalf("expected four sessions, got %d: %v", len(sessions), err)
	}
	animation := filepath.Join(dir, "media", "animation.gif")
	clip := filepath.Join(dir, "media", "clip.mp4")
	want := []mediaInput{
		{video: animation, audio: filepath.Join(dir, "media", "voice.mp3")},
		{video: animation, audio: filepath.Join(dir, "media", "other.mp3")},
		{video: clip, audio: clip},
		{},
	}
	for i, session := range sessions {
		if session.media != want[i] {
			t.Errorf("bot %d media: got %+v, want %+v", i+1, session.media, want[i])
		}
	}

	config.Media.File = clip
	if _, err := config.sessions(); err == nil {
		t.Fatal("accepted a combined file alongside separate sources")
	}
	config.Media = mediaConfig{Video: animation}
	if _, err := config.sessions(); err == nil {
		t.Fatal("accepted an incomplete pair of media sources")
	}
	config.Media = mediaConfig{File: clip}
	sessions, err = config.sessions()
	if err != nil || sessions[1].media != (mediaInput{video: clip, audio: want[1].audio}) {
		t.Fatalf("expected to inherit the video track from the combined file: %v", err)
	}
}

func TestKickedKeepsRemainingDuration(t *testing.T) {
	ctx := context.Background()
	const duration = time.Second
	var output bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&output, nil))
	started := time.Now()
	err := lifecycle(ctx, ctx, duration, time.Millisecond, time.Millisecond, time.Second, log, nil, func(_ context.Context, phase string, _ map[string]bool) (string, error) {
		if phase == "join" {
			return "CONNECTED", nil
		}
		return "KICKED", nil
	})
	var kick *kicked
	if !errors.As(err, &kick) || kick.remaining <= 0 || kick.remaining >= duration {
		t.Fatalf("expected kick with remaining duration, got %v", err)
	}
	lines := bytes.Split(bytes.TrimSpace(output.Bytes()), []byte{'\n'})
	if len(lines) != 2 {
		t.Fatalf("expected connection and kick events, got %s", &output)
	}
	var event struct {
		Message       string        `json:"msg"`
		Phase         string        `json:"phase"`
		DetectedAt    time.Time     `json:"detected_at"`
		LastConnected time.Time     `json:"last_seen_connected_at"`
		Remaining     time.Duration `json:"remaining"`
	}
	if err := json.Unmarshal(lines[1], &event); err != nil {
		t.Fatal(err)
	}
	if event.Message != "KICKED" || event.Phase != "stay" || event.LastConnected.Before(started) ||
		event.DetectedAt.Before(event.LastConnected) || event.DetectedAt.After(time.Now()) || event.Remaining != kick.remaining {
		t.Fatalf("unexpected kick event: %+v", event)
	}
}

func TestFlow(t *testing.T) {
	for _, locked := range []bool{false, true} {
		seq := []string{"JOIN", "CONNECTED"}
		const knockInterval = 10 * time.Millisecond
		var firstKnock time.Time
		if locked {
			seq = []string{"KNOCK", "KNOCK", "CONNECTED"}
		}
		var start time.Time
		root := context.Background()
		join, cancel := context.WithTimeout(root, time.Second)
		err := lifecycle(root, join, 20*time.Millisecond, 2*time.Millisecond, 2*time.Millisecond, knockInterval, slog.Default(), nil, func(ctx context.Context, p string, d map[string]bool) (string, error) {
			switch p {
			case "join":
				s := seq[0]
				if s == "KNOCK" && d["KNOCK"] {
					return "WAITING_APPROVAL", nil
				}
				seq = seq[1:]
				if s == "KNOCK" {
					if firstKnock.IsZero() {
						firstKnock = time.Now()
					} else if time.Since(firstKnock) < knockInterval {
						t.Fatal("knocked again before the interval elapsed")
					}
				}
				if s == "CONNECTED" {
					start = time.Now()
					cancel()
				}
				return s, nil
			case "stay":
				return "CONNECTED", nil
			default:
				if time.Since(start) < 20*time.Millisecond {
					t.Fatal("early exit")
				}
				if d["LEAVE"] {
					return "LEFT", nil
				}
				return "LEAVE", nil
			}
		})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestFailure(t *testing.T) {
	for _, s := range []string{"DENIED", "WRONG_NAME", "WAITING_APPROVAL", "LOST"} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		err := lifecycle(ctx, ctx, time.Second, time.Millisecond, time.Millisecond, time.Second, slog.Default(), nil, func(_ context.Context, p string, _ map[string]bool) (string, error) {
			if s == "LOST" && p == "join" {
				return "CONNECTED", nil
			}
			return s, nil
		})
		cancel()
		if err == nil {
			t.Fatal(s)
		}
	}
}

func TestStayPollUsesSlowerInterval(t *testing.T) {
	ctx := context.Background()
	const duration = 120 * time.Millisecond
	const stayPoll = 30 * time.Millisecond
	stayCalls := 0
	err := lifecycle(ctx, ctx, duration, 5*time.Millisecond, stayPoll, time.Second, slog.Default(), nil, func(_ context.Context, phase string, _ map[string]bool) (string, error) {
		switch phase {
		case "join":
			return "CONNECTED", nil
		case "stay":
			stayCalls++
			return "CONNECTED", nil
		default:
			return "LEFT", nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if stayCalls < 2 || stayCalls > 8 {
		t.Fatalf("expected ~%d stay polls at %s, got %d", duration/stayPoll, stayPoll, stayCalls)
	}
}

func TestRoomChangeWakesLightProfile(t *testing.T) {
	ctx := context.Background()
	changes := make(chan struct{}, 1)
	var output bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&output, nil))
	err := lifecycle(ctx, ctx, 100*time.Millisecond, time.Millisecond, time.Second, time.Second, log, changes, func(_ context.Context, phase string, _ map[string]bool) (string, error) {
		switch phase {
		case "join":
			changes <- struct{}{}
			return "CONNECTED", nil
		case "stay":
			return "KICKED", nil
		default:
			return "LEFT", nil
		}
	})
	var kick *kicked
	if !errors.As(err, &kick) || kick.remaining <= 0 ||
		!strings.Contains(output.String(), `"phase":"stay"`) || !strings.Contains(output.String(), `"detected_at"`) {
		t.Fatalf("expected a kick detected by room change, got %v and log %s", err, output.String())
	}
}
