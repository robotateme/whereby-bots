package main

import (
	"context"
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
	const yaml = `bot:
  nickname: "A & B"
  room: "https://whereby.com/test-room"
  duration: 30s
  join_timeout: 60s
media:
  file: "fixtures/example.mp4"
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
	if want := filepath.Join(filepath.Dir(path), "fixtures", "example.mp4"); c.Media.File != want {
		t.Fatalf("media path: got %q, want %q", c.Media.File, want)
	}
	c.Bot.Count = 2
	sessions, err := c.sessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 || sessions[0].nickname != "A & B" || !strings.HasSuffix(sessions[0].address, "displayName=A+%26+B") ||
		sessions[1].nickname != "A & B 2" || !strings.HasSuffix(sessions[1].address, "displayName=A+%26+B+2") {
		t.Fatal(sessions)
	}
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

func TestKickedKeepsRemainingDuration(t *testing.T) {
	ctx := context.Background()
	const duration = time.Second
	err := lifecycle(ctx, ctx, duration, time.Millisecond, time.Second, slog.Default(), func(_ context.Context, phase string, _ map[string]bool) (string, error) {
		if phase == "join" {
			return "CONNECTED", nil
		}
		return "KICKED", nil
	})
	var kick *kicked
	if !errors.As(err, &kick) || kick.remaining <= 0 || kick.remaining >= duration {
		t.Fatalf("expected kick with remaining duration, got %v", err)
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
		err := lifecycle(root, join, 20*time.Millisecond, 2*time.Millisecond, knockInterval, slog.Default(), func(ctx context.Context, p string, d map[string]bool) (string, error) {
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
		err := lifecycle(ctx, ctx, time.Second, time.Millisecond, time.Second, slog.Default(), func(_ context.Context, p string, _ map[string]bool) (string, error) {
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
