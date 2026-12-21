package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appPkg "github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/lock"
	"github.com/openclaw/wacli/internal/store"
)

func TestParseLockOwnerPID(t *testing.T) {
	tests := []struct {
		name string
		info string
		want int
	}{
		{name: "pid line", info: "pid=50394\nacquired_at=2026-04-05T12:30:11Z", want: 50394},
		{name: "trimmed pid", info: " pid= 42 ", want: 42},
		{name: "missing pid", info: "acquired_at=2026-04-05T12:30:11Z"},
		{name: "invalid pid", info: "pid=abc"},
		{name: "zero pid", info: "pid=0"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseLockOwnerPID(tc.info); got != tc.want {
				t.Fatalf("parseLockOwnerPID() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestDoctorConnectionState(t *testing.T) {
	tests := []struct {
		name      string
		authed    bool
		connected bool
		lockHeld  bool
		connect   bool
		want      string
	}{
		{name: "connected wins", authed: true, connected: true, lockHeld: true, want: "connected"},
		{name: "locked paired session", authed: true, lockHeld: true, want: "locked_by_other_process"},
		{name: "connect requested stays disconnected", authed: true, lockHeld: true, connect: true, want: "disconnected"},
		{name: "plain disconnected", authed: true, want: "disconnected"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := doctorConnectionState(tc.authed, tc.connected, tc.lockHeld, tc.connect, false)
			if got != tc.want {
				t.Fatalf("doctorConnectionState() = %q, want %q", got, tc.want)
			}
		})
	}
}

func readDoctorReport(t *testing.T, dir string) doctorReport {
	t.Helper()
	stdout := captureRootStdout(t, func() {
		if err := execute([]string{"--store", dir, "--read-only", "--json", "doctor"}); err != nil {
			t.Fatal(err)
		}
	})
	var got struct {
		Data doctorReport `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, stdout)
	}
	return got.Data
}

func TestWriteDoctorReportIncludesLinkedJIDAndStats(t *testing.T) {
	var b bytes.Buffer
	writeDoctorReport(&b, doctorReport{
		StoreDir:        "/tmp/wacli",
		Authed:          true,
		LinkedJID:       "1234567890@s.whatsapp.net",
		ConnectionState: "disconnected",
		FTSEnabled:      true,
		Store: &doctorStoreStats{
			DoctorCounts: &DoctorCounts{Messages: 9, Chats: 8, Contacts: 7, Groups: 6},
			LastSyncAt:   "2024-04-01T10:30:00Z",
		},
	})

	out := b.String()
	for _, want := range []string{
		"LINKED_JID",
		"1234567890@s.whatsapp.net",
		"MESSAGES",
		"9",
		"CHATS",
		"8",
		"CONTACTS",
		"7",
		"GROUPS",
		"6",
		"LAST_SYNC",
		"2024-04-01T10:30:00Z",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("doctor output missing %q:\n%s", want, out)
		}
	}
}

func TestDoctorReadOnlyDoesNotCreateStoreFiles(t *testing.T) {
	storeDir := filepath.Join(t.TempDir(), "store")
	stdout := captureRootStdout(t, func() {
		if err := execute([]string{"--store", storeDir, "--read-only", "doctor"}); err != nil {
			t.Fatalf("execute doctor: %v", err)
		}
	})
	if !strings.Contains(stdout, "STORE") {
		t.Fatalf("stdout = %q", stdout)
	}
	for _, name := range []string{"wacli.db", "session.db", "LOCK"} {
		if _, err := os.Stat(filepath.Join(storeDir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s stat error = %v, want not exist", name, err)
		}
	}
}

func TestDoctorReadOnlyIgnoresStaleLockText(t *testing.T) {
	storeDir := filepath.Join(t.TempDir(), "store")
	lk, err := lock.Acquire(storeDir)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if err := lk.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}

	if readDoctorReport(t, storeDir).LockHeld {
		t.Fatal("lock_held = true for stale lock text")
	}
}

func TestDoctorCountsJSON(t *testing.T) {
	for _, tc := range []struct {
		counts *DoctorCounts
		want   string
	}{
		{nil, `{"last_activity_at":"now"}`},
		{&DoctorCounts{}, `{"messages":0,"chats":0,"contacts":0,"groups":0,"last_activity_at":"now"}`},
	} {
		got, err := json.Marshal(doctorStoreStats{DoctorCounts: tc.counts, LastActivityAt: "now"})
		if err != nil || string(got) != tc.want {
			t.Errorf("store JSON = %s, err = %v, want %s", got, err, tc.want)
		}
	}
}

func TestDoctorHeartbeatWithAndWithoutStore(t *testing.T) {
	dir := t.TempDir()
	want := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC).Format(time.RFC3339)
	if err := os.WriteFile(filepath.Join(dir, "HEARTBEAT"), []byte(want), 0600); err != nil {
		t.Fatal(err)
	}
	missing := readDoctorReport(t, dir)
	if missing.StoreError == "" || missing.Store == nil || missing.Store.LastActivityAt != want || missing.Store.DoctorCounts != nil {
		t.Fatalf("heartbeat without database: %+v, error=%q", missing.Store, missing.StoreError)
	}
	db, err := store.Open(filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertChat("123@s.whatsapp.net", "dm", "Alice", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	got := readDoctorReport(t, dir)
	if got.StoreError != "" || got.Store == nil || got.Store.LastActivityAt != want || got.Store.DoctorCounts == nil || *got.Store.DoctorCounts != (DoctorCounts{Chats: 1}) || got.Store.LastSyncAt != "" {
		t.Fatalf("populated database: %+v, error=%q", got.Store, got.StoreError)
	}
}

func TestDoctorReportsCorruptStore(t *testing.T) {
	storeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(storeDir, "wacli.db"), []byte("not sqlite"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if readDoctorReport(t, storeDir).StoreError == "" {
		t.Fatal("store_error is empty for corrupt store")
	}
}

func TestDoctorReportsRevokedSessionAsLoggedOut(t *testing.T) {
	storeDir := t.TempDir()
	if err := appPkg.MarkSessionRevoked(storeDir, "logged_out"); err != nil {
		t.Fatalf("MarkSessionRevoked: %v", err)
	}

	got := readDoctorReport(t, storeDir)
	if got.Authed || !got.SessionRevoked || got.ConnectionState != "logged_out" {
		t.Fatalf("revoked doctor state = %+v", got)
	}
}
