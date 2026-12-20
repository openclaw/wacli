package app

import (
	"context"
	"fmt"
	"strings"

	"go.mau.fi/whatsmeow/types"
)

// SyncExclusions applies only to message ingestion for this invocation.
// A zero value keeps the existing behavior and does not resolve any JIDs.
type SyncExclusions struct {
	chats, communities map[types.JID]bool
}

func ParseSyncExclusions(chats, communities []string) (SyncExclusions, error) {
	x := SyncExclusions{make(map[types.JID]bool), make(map[types.JID]bool)}
	for _, set := range []struct {
		flag string
		ids  []string
		dest map[types.JID]bool
	}{{"exclude-chat", chats, x.chats}, {"exclude-community", communities, x.communities}} {
		for _, raw := range set.ids {
			raw = strings.TrimSpace(raw)
			j, err := types.ParseJID(raw)
			if err != nil || j.User == "" || j.Server == "" || strings.Count(raw, "@") != 1 || strings.ContainsAny(raw, " \t\n\r") {
				return SyncExclusions{}, fmt.Errorf("--%s requires a full chat JID", set.flag)
			}
			if set.flag == "exclude-community" && j.Server != types.GroupServer {
				return SyncExclusions{}, fmt.Errorf("--exclude-community requires a group JID")
			}
			set.dest[j.ToNonAD()] = true
		}
	}
	return x, nil
}

func (a *App) excludedFromSync(ctx context.Context, x SyncExclusions, j types.JID, parent string) bool {
	if len(x.chats) == 0 && len(x.communities) == 0 {
		return false
	}
	j = j.ToNonAD()
	if x.chats[j] || x.communities[j] {
		return true
	}
	if len(x.chats) > 0 {
		switch j.Server {
		case types.HiddenUserServer:
			return x.chats[a.wa.ResolveLIDToPN(ctx, j).ToNonAD()]
		case types.DefaultUserServer:
			return x.chats[a.wa.ResolvePNToLID(ctx, j).ToNonAD()]
		}
	}
	if j.Server != types.GroupServer || len(x.communities) == 0 {
		return false
	}
	if parent != "" {
		if p, err := types.ParseJID(parent); err == nil && x.communities[p] {
			return true
		}
	}
	// Membership may have changed since a history snapshot. Reuse the cache
	// invalidated by group updates; don't admit unknown groups on lookup failure.
	info, _, err := a.cachedGroupInfo(ctx, j)
	if err != nil || info == nil {
		a.emitWarning("sync_group_unverified", "skipping group: cannot verify community membership", nil)
		return true
	}
	return x.communities[info.LinkedParentJID]
}
