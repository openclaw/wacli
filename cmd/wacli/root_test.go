package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openclaw/wacli/internal/config"
	"github.com/openclaw/wacli/internal/lock"
)

func captureRootStderr(t *testing.T, fn func()) string {
	t.Helper()
	return captureRootOutput(t, &os.Stderr, fn)
}

func captureRootStdout(t *testing.T, fn func()) string {
	t.Helper()
	return captureRootOutput(t, &os.Stdout, fn)
}

func captureRootOutput(t *testing.T, stream **os.File, fn func()) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	orig := *stream
	*stream = f
	defer func() { *stream = orig }()
	fn()
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(output)
}

func TestWriteRootErrorEventsUsesNDJSON(t *testing.T) {
	raw := captureRootStderr(t, func() {
		writeRootError(rootFlags{events: true}, errors.New("boom"))
	})

	var evt struct {
		Event string         `json:"event"`
		Data  map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &evt); err != nil {
		t.Fatalf("root error was not NDJSON: %q: %v", raw, err)
	}
	if evt.Event != "error" {
		t.Fatalf("event = %q, want error", evt.Event)
	}
	if evt.Data["message"] != "boom" {
		t.Fatalf("message = %#v, want boom", evt.Data["message"])
	}
}

func TestRootFlagsReadOnlyFlag(t *testing.T) {
	flags := &rootFlags{readOnly: true}

	if !flags.isReadOnly() {
		t.Fatal("isReadOnly = false, want true")
	}
	err := flags.requireWritable()
	if err == nil || !strings.Contains(err.Error(), "read-only mode") {
		t.Fatalf("requireWritable error = %v", err)
	}
}

func TestRootFlagsReadOnlyEnv(t *testing.T) {
	t.Setenv("WACLI_READONLY", "yes")

	if !(&rootFlags{}).isReadOnly() {
		t.Fatal("isReadOnly = false, want true")
	}
}

func TestResolveStoreDirAccount(t *testing.T) {
	isolateAccountConfigHome(t)
	cfgPath := config.DefaultConfigPath()
	cfg := &config.AccountsConfig{
		Accounts: map[string]config.AccountEntry{
			"work": {Store: "accounts/work"},
		},
	}
	if err := config.SaveAccountsConfig(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	got, err := resolveStoreDir(&rootFlags{account: "work"})
	if err != nil {
		t.Fatalf("resolveStoreDir: %v", err)
	}
	want := filepath.Join(filepath.Dir(cfgPath), "accounts", "work")
	if got != want {
		t.Fatalf("storeDir = %q, want %q", got, want)
	}
}

func TestResolveStoreDirStoreAndAccountConflict(t *testing.T) {
	_, err := resolveStoreDir(&rootFlags{storeDir: "/tmp/wacli", account: "work"})
	if err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("resolveStoreDir error = %v, want conflict", err)
	}
}

func TestResolveStoreDirEnvBeatsDefaultAccount(t *testing.T) {
	isolateAccountConfigHome(t)
	cfgPath := config.DefaultConfigPath()
	cfg := &config.AccountsConfig{
		DefaultAccount: "work",
		Accounts: map[string]config.AccountEntry{
			"work": {Store: "accounts/work"},
		},
	}
	if err := config.SaveAccountsConfig(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	envStore := filepath.Join(t.TempDir(), "env-store")
	t.Setenv(config.EnvStoreDir, envStore)

	got, err := resolveStoreDir(&rootFlags{})
	if err != nil {
		t.Fatalf("resolveStoreDir: %v", err)
	}
	if got != envStore {
		t.Fatalf("storeDir = %q, want %q", got, envStore)
	}
}

func isolateAccountConfigHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv(config.EnvStoreDir, "")
	t.Setenv(config.EnvConfig, "")
}

func TestOpenLiveAppReleasesLockWhenUnauthenticated(t *testing.T) {
	t.Setenv("WACLI_READONLY", "")
	flags := &rootFlags{storeDir: t.TempDir()}
	a, lk, err := openLiveApp(t.Context(), flags)
	if err == nil {
		closeApp(a, lk)
		t.Fatal("empty store opened a live session")
	}
	if !strings.Contains(err.Error(), "not authenticated") {
		t.Fatal(err)
	}
	next, err := lock.Acquire(flags.storeDir)
	if err != nil {
		t.Fatalf("reopen after failed authentication: %v", err)
	}
	if err := next.Release(); err != nil {
		t.Fatal(err)
	}
}
