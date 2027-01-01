package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
)

var buildVersion = "dev"
var buildCommit = "unknown"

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

func execute(ctx context.Context, config Config, base string, log *slog.Logger) error {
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
	if config.Bot.WaitForRoom {
		if err := waitForRoom(ctx, bin, sessions[0], log); err != nil {
			return err
		}
	}
	sessions, testMediaDir, err := addTestCameraFallback(sessions, config.Media.TestNoise)
	if err != nil {
		if testMediaDir != "" {
			err = errors.Join(err, os.RemoveAll(testMediaDir))
		}
		return fmt.Errorf("prepare green test camera: %w", err)
	}
	if testMediaDir != "" {
		defer func() {
			logCleanup(log, "TEST_CAMERA_CLEANUP_FAILED", os.RemoveAll(testMediaDir))
		}()
	}
	media, err := prepareSessionMedia(ctx, sessions, config.Profile)
	if err != nil {
		return err
	}
	defer func() { logCleanup(log, "MEDIA_CLEANUP_FAILED", media.cleanup()) }()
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := execute(ctx, config, base, log); err != nil {
		log.Error("FAILED", "error", err)
		return 1
	}
	log.Info("FINISHED")
	return 0
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "-version" {
		fmt.Printf("whereby-bots %s (%s)\n", buildVersion, buildCommit)
		return
	}
	os.Exit(exitCode())
}
