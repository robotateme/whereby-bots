package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestLogFileAppendsAcrossRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "bot.log")
	var console bytes.Buffer
	for _, event := range []string{"KICKED", "RECONNECT_SUCCEEDED"} {
		log, file, err := newRunLogger(path, &console)
		if err != nil {
			t.Fatal(err)
		}
		log.Info(event)
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	logged, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(logged, console.Bytes()) || bytes.Count(logged, []byte("run_id=")) != 2 ||
		!bytes.Contains(logged, []byte("msg=KICKED")) || !bytes.Contains(logged, []byte("msg=RECONNECT_SUCCEEDED")) {
		t.Fatalf("unexpected log contents: %s", logged)
	}
}
