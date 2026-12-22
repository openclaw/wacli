package wa_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/types"
)

const nameTransportAccountName = "Shop Account"

// WACLI_PROOF_SNAPSHOT_DIR captures the first sync for cross-version checks.
func TestOwnMessageNamesNewChatRealTransport(t *testing.T) {
	fixture := newTransportFixture(t)
	dir := nameTransportDir(t)
	wa.PairedSessionStoreAt(t, filepath.Join(dir, "session.db"))
	chat := types.NewJID("5551230000", types.DefaultUserServer)
	base := time.Unix(1700000000, 0).UTC()

	deliverNamedMessage(t, fixture, dir, chat, "first sync, own message to a new chat", nameTransportMessage{id: "own-1", own: true, notify: nameTransportAccountName, at: base})
	got := nameTransportChatName(t, dir, chat, "after the own message")
	nameTransportCLI(t, dir, "after the own message")
	nameTransportSnapshot(t, dir)
	if got != chat.String() {
		t.Errorf("chat name after an own message = %q, want the JID %q", got, chat)
	}

	deliverNamedMessage(t, fixture, dir, chat, "reopened store, message from the customer", nameTransportMessage{id: "in-1", own: false, notify: "Ana", at: base.Add(time.Minute)})
	got = nameTransportChatName(t, dir, chat, "after the customer's message")
	if got != "Ana" {
		t.Errorf("chat name after the customer's message = %q, want Ana", got)
	}

	deliverNamedMessage(t, fixture, dir, chat, "reopened store, another own message", nameTransportMessage{id: "own-2", own: true, notify: nameTransportAccountName, at: base.Add(2 * time.Minute)})
	got = nameTransportChatName(t, dir, chat, "after a later own message")
	output := nameTransportCLI(t, dir, "after a later own message")
	if got != "Ana" {
		t.Errorf("chat name after a later own message = %q, want it kept as Ana", got)
	}
	if os.Getenv("WACLI_PROOF_CLI") != "" && strings.Contains(output, nameTransportAccountName) {
		t.Errorf("CLI chats list shows the account's own name %q", nameTransportAccountName)
	}
}

// The legacy fixture named this chat after the sender's own account.
func TestOwnMessageUpgradedStoreRealTransport(t *testing.T) {
	dir := os.Getenv("WACLI_PROOF_UPGRADE_STORE")
	if dir == "" {
		t.Skip("WACLI_PROOF_UPGRADE_STORE not set")
	}
	fixture := newTransportFixture(t)
	chat := types.NewJID("5551230000", types.DefaultUserServer)
	base := time.Unix(1700001000, 0).UTC()

	if got := nameTransportChatName(t, dir, chat, "legacy store, as opened"); got != nameTransportAccountName {
		t.Fatalf("legacy store names the chat %q, want %q written by the previous build", got, nameTransportAccountName)
	}
	nameTransportCLI(t, dir, "legacy store, as opened")

	deliverNamedMessage(t, fixture, dir, chat, "legacy store, own message", nameTransportMessage{id: "own-3", own: true, notify: nameTransportAccountName, at: base})
	if got := nameTransportChatName(t, dir, chat, "legacy store, after an own message"); got != nameTransportAccountName {
		t.Errorf("chat name = %q, want the stored name left alone", got)
	}

	deliverNamedMessage(t, fixture, dir, chat, "legacy store, message from the customer", nameTransportMessage{id: "in-3", own: false, notify: "Ana", at: base.Add(time.Minute)})
	if got := nameTransportChatName(t, dir, chat, "legacy store, after the customer's message"); got != "Ana" {
		t.Errorf("chat name = %q, want Ana", got)
	}
	nameTransportCLI(t, dir, "legacy store, after the customer's message")
}

type nameTransportMessage struct {
	id     string
	own    bool
	notify string
	at     time.Time
}

func nameTransportDir(t *testing.T) string {
	t.Helper()
	if dir := os.Getenv("WACLI_PROOF_KEEP_STORE"); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	return t.TempDir()
}

// nameTransportSnapshot copies the store to WACLI_PROOF_SNAPSHOT_DIR, when set,
// so a later build can open the state this build left after the first message.
func nameTransportSnapshot(t *testing.T, dir string) {
	t.Helper()
	dst := os.Getenv("WACLI_PROOF_SNAPSHOT_DIR")
	if dst == "" {
		return
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || e.Name() == "LOCK" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("SNAPSHOT: store after the first message copied for an upgrade check")
}

func nameTransportChatName(t *testing.T, dir string, chat types.JID, label string) string {
	t.Helper()
	a, err := app.New(app.Options{StoreDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	c, err := a.DB().GetChat(chat.String())
	if err != nil {
		t.Fatalf("%s: chat not stored: %v", label, err)
	}
	t.Logf("STORE %s: chats.name = %q", label, c.Name)
	return c.Name
}

func nameTransportCLI(t *testing.T, dir, label string) string {
	t.Helper()
	cli := os.Getenv("WACLI_PROOF_CLI")
	if cli == "" {
		t.Logf("CLI step skipped for %s (WACLI_PROOF_CLI not set)", label)
		return ""
	}
	cmd := exec.Command(cli, "--store", dir, "--read-only", "chats", "list")
	cmd.Env = append(os.Environ(), "TZ=UTC", "HOME="+dir, "XDG_STATE_HOME="+dir, "XDG_CONFIG_HOME="+dir)
	output, err := cmd.CombinedOutput()
	t.Logf("CLI `wacli chats list` %s (real command, read-only):\n%s", label, output)
	if err != nil {
		t.Fatalf("CLI: %v", err)
	}
	return string(output)
}

func deliverNamedMessage(t *testing.T, fixture transportFixture, dir string, chat types.JID, label string, item nameTransportMessage) {
	t.Helper()
	fixture.sync(t, dir, func(ctx context.Context, s transportSync) error {
		from := chat
		if item.own {
			from = *s.device.ID
			from.Device = 1
		}
		sender := newTransportSender(t, t.Context(), s.device, from)
		s.deliver(t, ctx, item.id, sender(item.id, chat, item.at, item.notify, "synthetic message "+item.id))
		t.Logf("%s: delivered %s with notify=%q", label, item.id, item.notify)
		return nil
	})
}
