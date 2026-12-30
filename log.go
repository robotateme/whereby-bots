package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

func newRunLogger(path string, console io.Writer) (*slog.Logger, *os.File, error) {
	output := console
	var file *os.File
	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, nil, fmt.Errorf("create log directory: %w", err)
		}
		var err error
		file, err = os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, nil, fmt.Errorf("open log file: %w", err)
		}
		output = io.MultiWriter(console, file)
	}
	runID := fmt.Sprintf("%d-%d", time.Now().UnixNano(), os.Getpid())
	return slog.New(slog.NewTextHandler(output, nil)).With("run_id", runID), file, nil
}

func logCleanup(log *slog.Logger, message string, err error) {
	if err != nil {
		log.Warn(message, "error", err)
	}
}
