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

func launchConfig() (Config, string, error) {
	exe, err := os.Executable()
	if err != nil {
		return Config{}, "", err
	}
	base := filepath.Dir(exe)
	path := flag.String("config", filepath.Join(base, "config.yaml"), "YAML path")
	profile := flag.String("profile", "", "Override YAML profile (standard or light)")
	flag.Parse()
	config, err := loadConfig(*path)
	if *profile != "" {
		config.Profile = runProfile(*profile)
	}
	return config, base, err
}

func execute(config Config, base string, log *slog.Logger) error {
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
	media, err := prepareSessionMedia(ctx, sessions, config.Profile)
	if err != nil {
		return err
	}
	defer media.cleanup()
	return runBots(ctx, config.Bot.JoinInterval, bin, media, sessions, config.Profile, log)
}

func exitCode() int {
	console := slog.New(slog.NewTextHandler(os.Stderr, nil))
	config, base, err := launchConfig()
	if err != nil {
		console.Error("FAILED", "error", err)
		return 1
	}
	log, file, err := newRunLogger(config.Log.File, os.Stderr)
	if err != nil {
		console.Error("FAILED", "error", err)
		return 1
	}
	if file != nil {
		defer file.Close()
	}
	if err := execute(config, base, log); err != nil {
		log.Error("FAILED", "error", err)
		return 1
	}
	log.Info("FINISHED")
	return 0
}

func main() {
	os.Exit(exitCode())
}
