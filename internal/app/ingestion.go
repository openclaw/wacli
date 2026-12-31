package app

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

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

	// Standalone backlog signals are protected by the owner's mutex.
	done         <-chan struct{}
	backlog      chan struct{}
	lastDelivery time.Time
}

func (a *App) dispatchSessionEvent(evt any) bool {
	a.retryArchiveOnEvent(evt)
	o := &a.ingestion
	o.mu.Lock()
	current := o.current
	if current != nil {
		current.active.Add(1)
		if current.writer != nil {
			switch v := evt.(type) {
			case *events.OfflineSyncPreview:
				if v.Messages > 0 && current.backlog == nil {
					current.backlog = make(chan struct{})
					current.lastDelivery = time.Now()
				}
			case *events.Message, *events.ScheduledMessageReveal:
				current.lastDelivery = time.Now()
			case *events.OfflineSyncCompleted, *events.Disconnected:
				if current.backlog != nil {
					close(current.backlog)
					current.backlog = nil
				}
			}
		}
	}
	o.mu.Unlock()
	if current == nil {
		// The session can still dispatch cursor-advanced mutations while
		// disconnecting, after the command has stopped accepting messages.
		a.handleArchiveSnapshot(evt, nil)
		switch v := evt.(type) {
		case *events.Message, *events.ScheduledMessageReveal, *events.UndecryptableMessage:
			return false
		case *events.GroupInfo:
			// Unjournaled participant changes come back on the next connection.
			return !hasGroupParticipantChanges(v)
		default:
			return true
		}
	}
	defer current.active.Done()
	return current.handle(evt)
}

// Disconnect discards the SDK's queued nodes. Give an active offline replay
// a bounded chance to finish without waiting on a stalled or missing stream.
func (o *ingestionOwner) finishBacklog() {
	deadline := time.Now().Add(3 * time.Second)
	for {
		o.mu.Lock()
		p := o.current
		if p == nil || p.backlog == nil {
			o.mu.Unlock()
			return
		}
		completed := p.backlog
		idle := p.lastDelivery.Add(500 * time.Millisecond)
		o.mu.Unlock()
		wait := min(time.Until(deadline), time.Until(idle))
		if wait <= 0 {
			return
		}
		select {
		case <-p.done:
			return
		case <-completed:
			return
		case <-time.After(wait):
		}
	}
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
	a.ingestion.attach(&eventPolicy{handle: handler, cancel: cancel, writer: writer, done: ctx.Done()})
	return nil
}
