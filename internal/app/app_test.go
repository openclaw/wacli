package app

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"
)

func TestOpenWAConcurrentInitialization(t *testing.T) {
	a := newTestApp(t)

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- a.OpenWA()
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("OpenWA: %v", err)
		}
	}
	if a.WA() == nil {
		t.Fatal("WA client was not initialized")
	}
}

func TestNewReadOnlyDoesNotCreateStoreDir(t *testing.T) {
	storeDir := filepath.Join(t.TempDir(), "missing")
	_, err := New(Options{StoreDir: storeDir, ReadOnly: true})
	if err == nil {
		t.Fatal("New read-only succeeded without an existing DB")
	}
	if _, statErr := os.Stat(storeDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("store dir stat err = %v, want not exist", statErr)
	}
}

func TestNewReadOnlyUsesReadOnlyStore(t *testing.T) {
	storeDir := t.TempDir()
	writer, err := New(Options{StoreDir: storeDir})
	if err != nil {
		t.Fatalf("New writer: %v", err)
	}
	if err := writer.db.UpsertChat("123@s.whatsapp.net", "dm", "Alice", time.Now().UTC()); err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	writer.Close()

	assertNoAppSQLiteSidecars(t, filepath.Join(storeDir, "wacli.db"))

	reader, err := New(Options{StoreDir: storeDir, ReadOnly: true})
	if err != nil {
		t.Fatalf("New read-only: %v", err)
	}
	defer reader.Close()
	count, err := reader.db.CountChats()
	if err != nil {
		t.Fatalf("CountChats: %v", err)
	}
	if count != 1 {
		t.Fatalf("CountChats = %d, want 1", count)
	}
	if err := reader.db.UpsertChat("456@s.whatsapp.net", "dm", "Bob", time.Now().UTC()); err == nil || !strings.Contains(strings.ToLower(err.Error()), "readonly") {
		t.Fatalf("read-only UpsertChat err = %v, want readonly error", err)
	}

	assertNoAppSQLiteSidecars(t, filepath.Join(storeDir, "wacli.db"))
}

func TestOpenWARejectsReadOnlyWithoutCreatingSession(t *testing.T) {
	storeDir := t.TempDir()
	writer, err := New(Options{StoreDir: storeDir})
	if err != nil {
		t.Fatalf("New writer: %v", err)
	}
	writer.Close()

	reader, err := New(Options{StoreDir: storeDir, ReadOnly: true})
	if err != nil {
		t.Fatalf("New read-only: %v", err)
	}
	defer reader.Close()

	if err := reader.OpenWA(); err == nil || !strings.Contains(err.Error(), "read-only mode") {
		t.Fatalf("OpenWA err = %v, want read-only error", err)
	}
	if _, err := os.Stat(filepath.Join(storeDir, "session.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session.db stat err = %v, want not exist", err)
	}
}

func openTestSessionResolver(t *testing.T, dir string, seed func(string)) LocalResolver {
	t.Helper()
	writer, err := New(Options{StoreDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	writer.Close()
	session := filepath.Join(dir, "session.db")
	seed(session)
	reader, err := New(Options{StoreDir: dir, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reader.Close)
	t.Cleanup(func() { assertNoAppSQLiteSidecars(t, session) })
	resolver, err := reader.LocalResolver()
	if err != nil {
		t.Fatal(err)
	}
	return resolver
}

func TestReadOnlyLocalResolverMappings(t *testing.T) {
	for _, source := range []string{"map", "device", "percent-escaped path", "device before map"} {
		t.Run(source, func(t *testing.T) {
			dir := t.TempDir()
			if source == "percent-escaped path" {
				dir = filepath.Join(dir, "store%3fprod%23one")
			}
			pn := types.NewJID("15551234567", types.DefaultUserServer)
			lid := types.NewJID("999123456789", types.HiddenUserServer)
			r := openTestSessionResolver(t, dir, func(session string) {
				switch source {
				case "device", "device before map":
					writeSessionDeviceLID(t, session, "15551234567:23@s.whatsapp.net", lid.String())
					if source == "device before map" {
						writeSessionLIDMap(t, session, "123", pn.User)
					}
				default:
					writeSessionLIDMap(t, session, lid.User, pn.User)
				}
			})
			if source == "device before map" {
				stale := types.NewJID("123", types.HiddenUserServer)
				if got := r.ResolveLIDToPN(t.Context(), stale); got != stale {
					t.Errorf("stale identity resolved to %s", got)
				}
			}
			phones, err := r.(*readOnlySessionResolver).linkedPhones(t.Context(), []string{lid.User, "123"})
			if err != nil || phones[lid.String()] != pn.String() || len(phones) != 1 {
				t.Fatalf("batch = %v, err %v", phones, err)
			}
			for _, device := range []uint16{0, 7} {
				pn.Device, lid.Device = device, device
				if got := r.ResolvePNToLID(t.Context(), pn); got != lid {
					t.Errorf("ResolvePNToLID(%s)=%s, want %s", pn, got, lid)
				}
				if got := r.ResolveLIDToPN(t.Context(), lid); got != pn {
					t.Errorf("ResolveLIDToPN(%s)=%s, want %s", lid, got, pn)
				}
			}
		})
	}
}

func TestReadOnlyLocalResolverUsesRedactedPhoneName(t *testing.T) {
	jid := types.NewJID("15551234567", types.DefaultUserServer)
	r := openTestSessionResolver(t, t.TempDir(), func(session string) { writeSessionContact(t, session, jid.String(), "+1***4567") })
	if got := r.ResolveChatName(t.Context(), jid, ""); got != "+1***4567" {
		t.Fatalf("ResolveChatName = %q, want redacted phone", got)
	}
}

func newTestApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	a, err := New(Options{StoreDir: dir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

func newFakeSyncApp(t *testing.T) (*App, *fakeWA) {
	t.Helper()
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	return a, f
}

func writeSessionContact(t *testing.T, path, jid, redacted string) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("Open session sqlite: %v", err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE whatsmeow_contacts (
			our_jid TEXT,
			their_jid TEXT,
			first_name TEXT,
			full_name TEXT,
			push_name TEXT,
			business_name TEXT,
			redacted_phone TEXT,
			PRIMARY KEY (our_jid, their_jid)
		);
		INSERT INTO whatsmeow_contacts (our_jid, their_jid, redacted_phone) VALUES (?, ?, ?);
	`, "me@s.whatsapp.net", jid, redacted)
	if err != nil {
		t.Fatalf("seed session contact: %v", err)
	}
}

func writeSessionDeviceLID(t *testing.T, path, pn, lid string) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("Open session sqlite: %v", err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE whatsmeow_device (jid TEXT PRIMARY KEY, lid TEXT);
		INSERT INTO whatsmeow_device (jid, lid) VALUES (?, ?);
	`, pn, lid)
	if err != nil {
		t.Fatalf("seed session device LID: %v", err)
	}
}

func writeSessionLIDMap(t *testing.T, path, lid, pn string) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("Open session sqlite: %v", err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE whatsmeow_lid_map (lid TEXT PRIMARY KEY, pn TEXT UNIQUE NOT NULL);
		INSERT INTO whatsmeow_lid_map (lid, pn) VALUES (?, ?);
	`, lid, pn)
	if err != nil {
		t.Fatalf("seed session LID map: %v", err)
	}
}

func assertNoAppSQLiteSidecars(t *testing.T, path string) {
	t.Helper()
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		sidecar := path + suffix
		if _, err := os.Stat(sidecar); err == nil {
			t.Fatalf("unexpected SQLite sidecar %s", sidecar)
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stat %s: %v", sidecar, err)
		}
	}
}
