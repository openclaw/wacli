package app

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/types/events"
)

// One SDK callback survives reconnects. A command supplies policy for its
// lifetime; detaching it refuses late messages, including nodes still being
// decrypted when Disconnect returned.
type ingestionOwner struct {
	mu      sync.Mutex
	current *eventPolicy
	closed  bool
}

type eventPolicy struct {
	handle func(any) bool
	cancel context.CancelFunc
	writer *store.DB // standalone only
	active sync.WaitGroup
}

func (o *ingestionOwner) dispatch(evt any) bool {
	o.mu.Lock()
	current := o.current
	if current != nil {
		current.active.Add(1)
	}
	o.mu.Unlock()
	if current == nil {
		switch evt.(type) {
		case *events.Message, *events.UndecryptableMessage:
			return false
		default:
			return true
		}
	}
	defer current.active.Done()
	return current.handle(evt)
}

func (o *ingestionOwner) attach(p *eventPolicy) func() {
	o.mu.Lock()
	old := o.current
	// A delegated reconnect must not replace the running sync's policy.
	if o.closed || (p.writer != nil && old != nil && old.writer == nil) {
		o.mu.Unlock()
		p.drain()
		return func() {}
	}
	o.current = p
	o.mu.Unlock()
	old.drain()
	return func() {
		o.mu.Lock()
		if o.current == p {
			o.current = nil
		}
		o.mu.Unlock()
		p.drain()
	}
}

func (o *ingestionOwner) close() {
	o.mu.Lock()
	o.closed = true
	old := o.current
	o.current = nil
	o.mu.Unlock()
	old.drain()
}

func (p *eventPolicy) drain() {
	if p == nil {
		return
	}
	if p.cancel != nil {
		p.cancel()
	}
	p.active.Wait()
	if p.writer != nil {
		_ = p.writer.Close()
	}
}

type ingestionWriterKey struct{}

func (a *App) messageDB(ctx context.Context) *store.DB {
	if db, ok := ctx.Value(ingestionWriterKey{}).(*store.DB); ok {
		return db
	}
	return a.db
}

func (a *App) attachStandalone(ctx context.Context) error {
	writer, err := a.db.OpenIngestionWriter()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.WithValue(ctx, ingestionWriterKey{}, writer))
	var stored, last atomic.Int64
	handler, _ := a.newSyncEventHandler(ctx, SyncOptions{standalone: true}, &stored, &last, nil, nil, nil, nil, nil, nil, nil, nil)
	a.ingestion.attach(&eventPolicy{handle: handler, cancel: cancel, writer: writer})
	return nil
}
