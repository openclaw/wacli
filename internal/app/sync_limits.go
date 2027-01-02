package app

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/openclaw/wacli/internal/wa"
)

type syncStorageLimits struct {
	app    *App
	opts   SyncOptions
	cancel context.CancelFunc

	mu                sync.Mutex
	err               error
	persistenceFailed atomic.Bool
	appStatePending   atomic.Int64
}

func (l *syncStorageLimits) canRecordFreshness() bool {
	// Completion stores any failure before reducing the pending count.
	return l == nil || (l.appStatePending.Load() == 0 && !l.persistenceFailed.Load())
}

func (l *syncStorageLimits) StoreParsedMessage(ctx context.Context, pm wa.ParsedMessage, options messageStoreOptions) error {
	if l.opts.MaxMessages <= 0 && l.opts.MaxDBSizeBytes <= 0 {
		err := l.app.storeParsedMessage(ctx, pm, options)
		if err != nil {
			l.persistenceFailed.Store(true)
		}
		return err
	}
	before := l.opts
	if options.historySync && before.MaxMessages > 0 {
		// The tail of a chunk may be entirely duplicates after the last
		// new row filled the cap. The byte limit still applies to updates.
		chat := canonicalJIDString(l.app.canonicalStoreJID(ctx, pm.Chat))
		if _, err := l.app.db.GetMessage(chat, pm.ID); err == nil {
			before.MaxMessages = 0
		}
	}
	return l.write(before, func() error { return l.app.storeParsedMessage(ctx, pm, options) })
}

func (l *syncStorageLimits) write(before SyncOptions, store func() error) error {
	if err := l.app.checkSyncStorageLimits(before); err != nil {
		l.setErr(err)
		l.stopIfLimited()
		return err
	}
	if err := store(); err != nil {
		l.persistenceFailed.Store(true)
		return err
	}
	if err := l.app.checkSyncStorageLimits(l.opts); err != nil {
		l.setErr(err)
	}
	return nil
}

func (l *syncStorageLimits) Err() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

func (l *syncStorageLimits) setErr(err error) {
	if l == nil || err == nil {
		return
	}
	l.mu.Lock()
	if l.err == nil {
		l.err = err
	}
	l.mu.Unlock()
}

// A post-write cap still permits the last message and its history receipt
// to finish. A pre-write rejection stops the partial chunk immediately.
func (l *syncStorageLimits) stopIfLimited() {
	if l.cancel != nil && l.Err() != nil {
		l.cancel()
	}
}
