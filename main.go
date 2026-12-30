package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
)

func execute() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	base := filepath.Dir(exe)
	path := flag.String("config", filepath.Join(base, "config.yaml"), "YAML path")
	flag.Parse()
	config, err := loadConfig(*path)
	if err != nil {
		return err
	}
	sessions, err := config.sessions()
	if err != nil {
		return err
	}
	chrome := "chrome-linux64/chrome"
	if runtime.GOOS == "windows" {
		chrome = "chrome-win64/chrome.exe"
	}
	bin := filepath.Join(base, "browser", chrome)
	if _, err = os.Stat(bin); err != nil {
		return fmt.Errorf("run setup-browser first: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	media, err := prepareSessionMedia(ctx, sessions)
	if err != nil {
		return err
	}
	defer media.cleanup()
	return runBots(ctx, config.Bot.JoinInterval, bin, media, sessions, slog.Default())
}

func main() {
	if err := execute(); err != nil {
		slog.Error("FAILED", "error", err)
		os.Exit(1)
	}
	slog.Info("FINISHED")
}
