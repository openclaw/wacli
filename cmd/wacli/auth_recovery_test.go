package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appPkg "github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
)

func TestAuthLogoutClearsRevokedSessionOffline(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	sessions, err := sqlstore.New(ctx, "sqlite3", "file:"+filepath.Join(dir, "session.db")+"?_foreign_keys=on", nil)
	if err != nil {
		t.Fatal(err)
	}
	device := sessions.NewDevice()
	jid := types.NewJID("15550000001", types.DefaultUserServer)
	device.ID = &jid
	device.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte{1}, AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
	if err := device.Save(ctx); err != nil {
		t.Fatal(err)
	}
	if err := sessions.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertChat(jid.String(), "dm", "synthetic", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(store.UpsertMessageParams{ChatJID: jid.String(), MsgID: "kept", Text: "synthetic archive"}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := appPkg.MarkSessionRevoked(dir, "synthetic logout"); err != nil {
		t.Fatal(err)
	}
	output := captureRootStdout(t, func() {
		if err := execute([]string{"--store", dir, "--timeout", "2s", "--json", "auth", "logout"}); err != nil {
			t.Fatalf("offline logout: %v", err)
		}
	})
	if !strings.Contains(output, `"logged_out":true`) {
		t.Fatalf("output: %s", output)
	}

	sessions, err = sqlstore.New(ctx, "sqlite3", "file:"+filepath.Join(dir, "session.db")+"?_foreign_keys=on", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sessions.Close()
	devices, err := sessions.GetAllDevices(ctx)
	if err != nil || len(devices) != 0 {
		t.Fatalf("devices = %d, %v", len(devices), err)
	}
	db, err = store.Open(filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.GetMessage(jid.String(), "kept"); err != nil {
		t.Fatalf("archive lost: %v", err)
	}
	if revoked, err := appPkg.SessionRevoked(dir); err != nil || revoked {
		t.Fatalf("revoked marker = %v, %v", revoked, err)
	}
}

func TestAuthRejectsRevokedSessionBeforeConnect(t *testing.T) {
	dir := t.TempDir()
	if err := appPkg.MarkSessionRevoked(dir, "synthetic logout"); err != nil {
		t.Fatal(err)
	}
	if err := authSessionError(dir); err == nil || !strings.Contains(err.Error(), "auth logout") {
		t.Fatalf("revoked auth succeeded: %v", err)
	}
	if err := appPkg.ClearSessionRevoked(dir); err != nil {
		t.Fatal(err)
	}
	if err := authSessionError(dir); err != nil {
		t.Fatal(err)
	}
}

func TestAuthRequiresLogoutForRevokedEmptyStore(t *testing.T) {
	dir := t.TempDir()
	if err := appPkg.MarkSessionRevoked(dir, "synthetic logout"); err != nil {
		t.Fatal(err)
	}
	var runErr error
	captureRootStdout(t, func() { runErr = execute([]string{"--store", dir, "--json", "auth"}) })
	if runErr == nil || !strings.Contains(runErr.Error(), "auth logout") {
		t.Fatalf("revoked empty store: %v", runErr)
	}
	if _, err := os.Stat(filepath.Join(dir, "session.db")); !os.IsNotExist(err) {
		t.Fatalf("auth opened a session before logout: %v", err)
	}
}
