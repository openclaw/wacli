package main

import (
	"context"
	"errors"
	"github.com/openclaw/wacli/internal/store"
	"path/filepath"
	"testing"
	"time"
)

func TestMessageWaitTimeoutAndExitCode(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	result, err := waitForMessage(ctx, db, []string{"123@s.whatsapp.net"}, "", false)
	if !errors.Is(err, errMessageWaitTimeout) || result.NextCheckpoint == "" || commandExitCode(err) != 3 {
		t.Fatalf("result=%+v error=%v", result, err)
	}
	if commandExitCode(errors.New("failure")) != 1 || commandExitCode(nil) != 0 {
		t.Fatal("exit codes")
	}
}
