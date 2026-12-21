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
	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/types"
)

// Redeliver m1 after reopening the store, with fresh ciphertext and a later stanza time.
func TestRedeliveryKeepsOrderRealTransport(t *testing.T) {
	fixture := newTransportFixture(t)
	dir := t.TempDir()
	wa.PairedSessionStoreAt(t, filepath.Join(dir, "session.db"))
	chat := types.NewJID("5551230000", types.DefaultUserServer)
	base := time.Unix(1700000000, 0).UTC()
	ids := []string{"m1", "m2", "m3"}
	// Keep the same remote sender across both local connections.
	var sender transportSender
	type item struct {
		id string
		at time.Time
	}
	deliver := func(items ...item) {
		t.Helper()
		fixture.sync(t, dir, func(ctx context.Context, s transportSync) error {
			if sender == nil {
				sender = newTransportSender(t, t.Context(), s.device, chat)
			}
			for _, item := range items {
				s.deliver(t, ctx, item.id, sender(item.id, chat, item.at, "", "synthetic message "+item.id))
			}
			return nil
		})
	}

	storedOrder := func(label string) ([]string, time.Time) {
		t.Helper()
		a, err := app.New(app.Options{StoreDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		for _, id := range ids {
			m, err := a.DB().GetMessage(chat.String(), id)
			if err != nil {
				t.Fatalf("%s: %s not stored: %v", label, id, err)
			}
			t.Logf("STORE %s: %s ts=%s text=%q", label, id, m.Timestamp.UTC().Format("15:04:05"), m.Text)
		}
		msgs, err := a.DB().ListMessages(store.ListMessagesParams{ChatJID: chat.String(), Limit: 10, Asc: true})
		if err != nil {
			t.Fatal(err)
		}
		var order []string
		for _, m := range msgs {
			order = append(order, m.MsgID)
		}
		first, err := a.DB().GetMessage(chat.String(), "m1")
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("STORE %s: conversation order (ts ascending) = %v", label, order)
		return order, first.Timestamp.UTC()
	}

	cli := os.Getenv("WACLI_PROOF_CLI")
	listCLI := func(label string) string {
		if cli == "" {
			t.Logf("CLI step skipped for %s (WACLI_PROOF_CLI not set)", label)
			return ""
		}
		cmd := exec.Command(cli, "--store", dir, "--read-only", "messages", "list", "--chat", chat.String(), "--asc")
		cmd.Env = append(os.Environ(), "TZ=UTC", "HOME="+dir, "XDG_STATE_HOME="+dir, "XDG_CONFIG_HOME="+dir)
		output, err := cmd.CombinedOutput()
		t.Logf("CLI `wacli messages list --chat %s --asc` %s (real command, read-only):\n%s", chat, label, output)
		if err != nil {
			t.Fatalf("CLI: %v", err)
		}
		return string(output)
	}

	deliver(item{"m1", base}, item{"m2", base.Add(time.Minute)}, item{"m3", base.Add(2 * time.Minute)})
	order, ts := storedOrder("after first sync")
	listCLI("after first sync")
	if got := strings.Join(order, ","); got != "m1,m2,m3" {
		t.Fatalf("order after first sync = %s, want m1,m2,m3", got)
	}

	deliver(item{"m1", base.Add(40 * time.Minute)})
	order2, ts2 := storedOrder("after redelivery of m1 (stanza t=+40m)")
	output := listCLI("after redelivery of m1")
	if !ts2.Equal(ts) {
		t.Errorf("m1 ts after redelivery = %s, want the original %s", ts2.Format("15:04:05"), ts.Format("15:04:05"))
	}
	if got := strings.Join(order2, ","); got != "m1,m2,m3" {
		t.Errorf("order after redelivery = %s, want m1,m2,m3", got)
	}
	if cli != "" {
		i1, i2, i3 := strings.Index(output, "synthetic message m1"), strings.Index(output, "synthetic message m2"), strings.Index(output, "synthetic message m3")
		if i1 < 0 || i2 < 0 || i3 < 0 || !(i1 < i2 && i2 < i3) {
			t.Errorf("CLI output is not in conversation order m1, m2, m3")
		}
	}
}
