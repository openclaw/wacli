package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/types"
)

// Reuse a roster across a history chunk. Membership changes invalidate
// it immediately. A failed fetch should not block retries for as long.
const (
	groupInfoReuse        = 10 * time.Minute
	groupInfoFailureReuse = time.Minute
)

type groupInfoAnswer struct {
	request uint64
	info    *types.GroupInfo
	err     error
	expires time.Time
	stored  bool
	ready   chan struct{}
}

// finish wakes waiters. The cache mutex protects this and every entry field.
func (a *groupInfoAnswer) finish() {
	if a.ready != nil {
		close(a.ready)
		a.ready = nil
	}
}

type groupInfoCache struct {
	mu       sync.Mutex
	answers  map[types.JID]*groupInfoAnswer
	sequence uint64
	live     map[types.JID]*groupRefresh
}

// Invalidation drops the whole generation. A failed request never supersedes
// a successful one, even when the requests finish out of order.
type groupRefresh struct {
	pending    int
	successful uint64
}

// cachedGroupInfo shares concurrent lookups and discards answers invalidated
// while in flight. Network calls never hold the cache mutex.
func (a *App) cachedGroupInfo(ctx context.Context, jid types.JID) (*types.GroupInfo, bool, error) {
	c := &a.groupInfo
	for {
		c.mu.Lock()
		if ans := c.answers[jid]; ans != nil {
			if ans.ready != nil {
				ready := ans.ready
				c.mu.Unlock()
				select {
				case <-ready:
					continue
				case <-ctx.Done():
					return nil, false, ctx.Err()
				}
			}
			if nowUTC().Before(ans.expires) {
				info, unstored, err := ans.info, ans.info != nil && !ans.stored, ans.err
				c.mu.Unlock()
				return info, unstored, err
			}
		}
		c.sequence++
		ans := &groupInfoAnswer{request: c.sequence, ready: make(chan struct{})}
		if c.answers == nil {
			c.answers = make(map[types.JID]*groupInfoAnswer)
		}
		c.answers[jid] = ans
		// An automatic refresh that starts after a live request can finish
		// first. Put both answers on the same per-group clock.
		refresh := c.live[jid]
		c.mu.Unlock()

		info, err := a.wa.GroupInfoSnapshot(ctx, jid)
		if err != nil {
			info = nil
		}
		c.mu.Lock()
		if c.answers[jid] != ans {
			ans.finish()
			c.mu.Unlock()
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
			continue
		}
		if info != nil && info.JID != jid {
			info, err = nil, fmt.Errorf("unexpected group info for %s", jid)
		}
		if info != nil && ctx.Err() == nil {
			if err = a.wa.StoreGroupIdentities(ctx, info); err != nil {
				info = nil
			}
		}
		if ans.info != nil && (ctx.Err() != nil || info == nil) {
			// An explicit refresh completed while this newer request was pending.
			// Its successful answer remains usable when the pending request fails.
			ans.finish()
			c.mu.Unlock()
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
			continue
		}
		if ctx.Err() != nil {
			delete(c.answers, jid)
			ans.finish()
			c.mu.Unlock()
			return nil, false, ctx.Err()
		}
		reuse := groupInfoReuse
		if info == nil {
			reuse = groupInfoFailureReuse
		}
		if info != nil && refresh != nil {
			refresh.successful = max(refresh.successful, ans.request)
		}
		ans.info, ans.err, ans.expires, ans.stored = info, err, nowUTC().Add(reuse), false
		ans.finish()
		c.mu.Unlock()
		return info, info != nil, err
	}
}

// storeGroupChat orders both name and snapshot persistence with invalidation.
// Failed snapshot writes leave the current answer eligible for another attempt.
func (a *App) storeGroupChat(ctx context.Context, pm wa.ParsedMessage) (string, error) {
	c := &a.groupInfo
	for {
		info, _, _ := a.cachedGroupInfo(ctx, pm.Chat)
		c.mu.Lock()
		ans := c.answers[pm.Chat]
		if ans == nil || ans.ready != nil || ans.info != info || !nowUTC().Before(ans.expires) {
			if ctx.Err() == nil {
				c.mu.Unlock()
				continue
			}
			// Inline history still stores messages during shutdown. Use only a
			// current answer for naming, and leave cancelled lookups uncached.
			info = nil
			if ans != nil && ans.ready == nil && nowUTC().Before(ans.expires) {
				info = ans.info
			}
			ans = nil
		}
		name := a.keepStoredChatName(pm, groupChatName(pm.Chat, info, chatPushName(pm)))
		err := upsertMessageChat(a.db, pm, name)
		if err == nil && ans != nil && info != nil && !ans.stored {
			if a.storeGroupInfo(ctx, info) == nil {
				ans.stored = true
			}
		}
		c.mu.Unlock()
		return name, err
	}
}

// ErrGroupInfoSuperseded reports a live answer that was returned but not
// stored: WhatsApp announced a change to the group while it was in flight, so
// the stored copy may already be newer than this answer.
var ErrGroupInfoSuperseded = errors.New("the group changed while its info was being fetched; the local copy was left to the newer update")

// LiveGroupInfo is an explicit lookup's answer. StoreErr is set when the
// answer was not stored; the answer itself is still live.
type LiveGroupInfo struct {
	Info     *types.GroupInfo
	StoreErr error
}

// Explicit refreshes leave the cached answer available to message ingestion.
func (a *App) LookupGroupInfoLive(ctx context.Context, jid types.JID) (LiveGroupInfo, error) {
	c := &a.groupInfo
	c.mu.Lock()
	if c.live == nil {
		c.live = make(map[types.JID]*groupRefresh)
	}
	batch := c.live[jid]
	if batch == nil {
		batch = &groupRefresh{}
		c.live[jid] = batch
	}
	c.sequence++
	batch.pending++
	request := c.sequence
	c.mu.Unlock()

	info, err := a.wa.GroupInfoSnapshot(ctx, jid)
	c.mu.Lock()
	defer c.mu.Unlock()
	current := c.live[jid] == batch
	batch.pending--
	if current && batch.pending == 0 {
		delete(c.live, jid)
	}
	if err != nil {
		return LiveGroupInfo{}, err
	}
	if info == nil || info.JID != jid {
		return LiveGroupInfo{}, fmt.Errorf("group info not found for %s", jid)
	}
	if !current || request < batch.successful {
		return LiveGroupInfo{Info: info, StoreErr: ErrGroupInfoSuperseded}, nil
	}
	batch.successful = request
	// Commit mappings only for the accepted snapshot, before caching the
	// roster or resolving participants in the local mirror.
	if err := a.wa.StoreGroupIdentities(ctx, info); err != nil {
		return LiveGroupInfo{Info: info, StoreErr: fmt.Errorf("save group identities: %w", err)}, nil
	}
	if c.answers == nil {
		c.answers = make(map[types.JID]*groupInfoAnswer)
	}
	ans := c.answers[jid]
	if ans == nil || ans.ready == nil || ans.request < request {
		if ans != nil {
			ans.finish()
		}
		ans = &groupInfoAnswer{request: request}
		c.answers[jid] = ans
	}
	storeErr := a.storeGroupInfo(ctx, info)
	ans.info, ans.expires, ans.stored = info, nowUTC().Add(groupInfoReuse), storeErr == nil
	return LiveGroupInfo{Info: info, StoreErr: storeErr}, nil
}

// MarkGroupLeft marks a stored group left; held is false when the store has no
// such group. Storing a group's info clears the marker, so answers asked for
// before the leave are dropped under the same lock and cannot be stored after it.
func (a *App) MarkGroupLeft(jid types.JID, leftAt time.Time) (held bool, err error) {
	c := &a.groupInfo
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forget(jid)
	return a.db.MarkGroupLeft(jid.String(), leftAt)
}

func (a *App) forgetGroupInfo(jid types.JID) {
	c := &a.groupInfo
	c.mu.Lock()
	c.forget(jid)
	c.mu.Unlock()
}

// forget drops one group's answers; the caller holds the cache mutex.
func (c *groupInfoCache) forget(jid types.JID) {
	delete(c.live, jid)
	if ans := c.answers[jid]; ans != nil {
		ans.finish()
		delete(c.answers, jid)
	}
}

func (a *App) forgetAllGroupInfo() {
	c := &a.groupInfo
	c.mu.Lock()
	for _, ans := range c.answers {
		ans.finish()
	}
	clear(c.answers)
	clear(c.live)
	c.mu.Unlock()
}

// groupChatName names a group chat from its info the way ResolveChatName
// does, without asking the servers again.
func groupChatName(chat types.JID, info *types.GroupInfo, pushName string) string {
	if info != nil {
		if name := strings.TrimSpace(info.GroupName.Name); name != "" {
			return name
		}
	}
	if name := strings.TrimSpace(pushName); name != "" && name != "-" {
		return name
	}
	return chat.String()
}
