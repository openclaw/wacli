package wa

import (
	"context"
	"database/sql"
	"fmt"
	"os"

	_ "github.com/mattn/go-sqlite3"
	"github.com/openclaw/wacli/internal/sqliteutil"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types/events"
)

func (c *Client) init() (err error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	ctx := context.Background()
	dbLog := newWhatsmeowLogger("Database", "ERROR", os.Stderr)
	if err := sqliteutil.RestrictFiles(c.opts.StorePath); err != nil {
		return err
	}
	// Buffered decrypt reads then writes session.db while a send can write
	// concurrently. Reserve the writer up front: SQLite cannot wait when
	// upgrading a deferred read transaction to a write.
	// Buffered deliveries commit twice per message. Append to the WAL
	// instead of creating and syncing a rollback journal on every write.
	// Keep a sync at each commit so the session and buffer survive a crash.
	container, err := sqlstore.New(ctx, "sqlite3", sqliteutil.FileURI(c.opts.StorePath, "_foreign_keys=on&_txlock=immediate&_journal_mode=WAL&_synchronous=FULL"), dbLog)
	if err != nil {
		return fmt.Errorf("open whatsmeow store: %w", err)
	}
	defer func() {
		if err != nil {
			_ = container.Close()
		}
	}()
	if err := sqliteutil.RestrictFiles(c.opts.StorePath); err != nil {
		return err
	}

	deviceStore, err := container.GetFirstDevice(ctx)
	if err != nil {
		if err == sql.ErrNoRows {
			deviceStore = container.NewDevice()
		} else {
			return fmt.Errorf("get device store: %w", err)
		}
	}

	// Journal the contact store writes before the client exists, so every
	// name whatsmeow stores while applying critical_unblock_low is recorded
	// in application order (see ContactStoreJournal).
	c.contactJournal = journalContactStore(deviceStore)
	logger := newWhatsmeowLogger("Client", "ERROR", os.Stderr)
	logger.onError = c.observePairCodeFailure
	logger.onMessageAck = c.finishPhoneRecovery
	var cli *whatsmeow.Client
	logger.onMessage = func(node *waBinary.Node) { c.aiMarks.observe(cli, node) }
	c.client = whatsmeow.NewClient(deviceStore, logger)
	// FetchAppStateEvents fails closed without this: recovery snapshots must
	// return every mutation so wacli can rebuild its own database.
	c.client.EmitAppStateEventsOnFullSync = true
	// Persist recently-sent messages so whatsmeow can answer retry-receipts
	// across process restarts. Without this, recipients whose Signal session
	// has not been freshly bootstrapped (typically other linked devices) see
	// "Waiting for this message" indefinitely because whatsmeow can't find the
	// original plaintext to re-encrypt when the retry arrives.
	c.client.UseRetryMessageStore = true
	cli = c.client
	onEmptyKey := func(keyID []byte) {
		cli.DangerousInternals().DispatchEvent(&AppStateKeyUnavailable{KeyID: keyID})
	}
	guardAppStateKeys(deviceStore, c.opts.KeyStateStore, onEmptyKey)
	guardDecryptionTransactions(deviceStore)
	cli.AddEventHandler(func(evt any) {
		switch evt.(type) {
		case *events.Connected, *events.Disconnected, *events.LoggedOut, *events.StreamReplaced, *events.ConnectFailure:
			c.healthGeneration.Add(1)
		}
		if _, ok := evt.(*events.PairSuccess); ok {
			guardAppStateKeys(cli.Store, c.opts.KeyStateStore, onEmptyKey)
			guardDecryptionTransactions(cli.Store)
			// Pairing's Device.Save replaced the stores. whatsmeow dispatches
			// PairSuccess right after it answered the pairing request; the
			// server then closes the stream, and app state is only fetched
			// after the reconnect and login that follow, so nothing writes
			// cli.Store.Contacts while it is rewrapped here.
			journal := journalContactStore(cli.Store)
			c.mu.Lock()
			c.contactJournal = journal
			c.mu.Unlock()
		}
	})
	// Let whatsmeow own bounded primary-device retries and cancellation for
	// eligible decryption failures.
	c.client.AutomaticMessageRerequestFromPhone = true
	applyDeliveryGuarantees(c.client)
	c.container = container
	return nil
}

// Without persisted plaintext a redelivery after decryption hits
// ErrOldCounter because the Signal session already advanced.
// Learning a sender's linked identity between attempts can still make
// whatsmeow miss the buffered message and confirm it without dispatch.
func applyDeliveryGuarantees(cli *whatsmeow.Client) {
	cli.EnableDecryptedEventBuffer = true
	// Defer newsletter acks too. The SDK still acks its own decryption
	// panics and sends peer_msg independently for peer-routed phone
	// resends and history notifications, even with hist_sync disabled.
	cli.SynchronousAck = true
	cli.ManualHistorySyncDownload = true
	cli.DisableManualHistorySyncReceipt = true
}

// whatsmeow tags buffer read and write errors, but not failures starting
// or committing the transaction. Those must not trigger a retry receipt
// and stanza ack as though a valid ciphertext were unreadable.
type decryptionBuffer struct{ store.EventBuffer }

func guardDecryptionTransactions(device *store.Device) {
	if _, ok := device.EventBuffer.(*decryptionBuffer); !ok && device.EventBuffer != nil {
		device.EventBuffer = &decryptionBuffer{device.EventBuffer}
	}
}

func (b *decryptionBuffer) DoDecryptionTxn(ctx context.Context, decrypt func(context.Context) error) error {
	var inner error
	err := b.EventBuffer.DoDecryptionTxn(ctx, func(tx context.Context) error {
		inner = decrypt(tx)
		return inner
	})
	if err != nil && inner == nil {
		return fmt.Errorf("%w: decryption transaction: %w", whatsmeow.ErrEventBufferDB, err)
	}
	return err
}

// journalContactStore wraps the device's contact store in a
// ContactStoreJournal, and its app-state store so the journal also records
// the collection cursor writes, once, and returns the journal.
func journalContactStore(device *store.Device) *ContactStoreJournal {
	if device == nil || device.Contacts == nil {
		return nil
	}
	if journal, ok := device.Contacts.(*ContactStoreJournal); ok {
		return journal
	}
	journal := NewContactStoreJournal(device.Contacts)
	device.Contacts = journal
	if device.AppState != nil {
		device.AppState = journal.AppStateStore(device.AppState)
	}
	return journal
}
