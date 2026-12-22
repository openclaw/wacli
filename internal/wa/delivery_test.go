package wa

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"go.mau.fi/whatsmeow"
)

// A refused message is only recoverable when whatsmeow can replay its
// plaintext on redelivery, so the real client must be built with the buffer.
func TestNewClientEnablesReplayOfRefusedEvents(t *testing.T) {
	c, err := New(Options{StorePath: newPairedSessionStore(t), KeyStateStore: newTestKeyStateStore(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if !c.client.EnableDecryptedEventBuffer {
		t.Fatal("without the decrypted-event buffer a refused message is dropped on redelivery (ErrOldCounter)")
	}
	if !c.client.AutomaticMessageRerequestFromPhone {
		t.Fatal("undecryptable messages are not re-requested from the phone")
	}
}

func TestDeliveryReservesSessionWriterBeforeDecrypt(t *testing.T) {
	path := newPairedSessionStore(t)
	c, err := New(Options{StorePath: path, KeyStateStore: newTestKeyStateStore(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	other, err := sql.Open("sqlite3", path+"?_busy_timeout=0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	buffer := c.client.Store.EventBuffer
	sentinel := errors.New("synthetic decrypt error")
	err = buffer.DoDecryptionTxn(t.Context(), func(ctx context.Context) error {
		if _, err := buffer.GetBufferedEvent(ctx, [32]byte{}); err != nil {
			t.Fatal(err)
		}
		if _, err := other.Exec("BEGIN IMMEDIATE"); err == nil {
			_, _ = other.Exec("ROLLBACK")
			t.Error("concurrent send acquired writer during decryption")
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) || errors.Is(err, whatsmeow.ErrEventBufferDB) {
		t.Fatalf("decrypt error=%v", err)
	}
	c.Close()
	err = buffer.DoDecryptionTxn(t.Context(), func(context.Context) error { return nil })
	if !errors.Is(err, whatsmeow.ErrEventBufferDB) {
		t.Fatalf("transaction begin error=%v", err)
	}
}
