package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	_ "github.com/mattn/go-sqlite3"
	"github.com/openclaw/wacli/internal/sqliteutil"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/types"
)

type readOnlySessionResolver struct {
	db *sql.DB
}

func openReadOnlySessionResolver(path string) (*readOnlySessionResolver, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("session db path is required")
	}
	if strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("session db path must not contain '?' or '#'")
	}
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", sqliteutil.ReadOnlyURI(path, true))
	if err != nil {
		return nil, fmt.Errorf("open session sqlite: %w", err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master").Scan(&n); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open read-only session sqlite: %w", err)
	}
	return &readOnlySessionResolver{db: db}, nil
}

func (r *readOnlySessionResolver) Close() error {
	if r == nil || r.db == nil {
		return nil
	}
	return r.db.Close()
}

func (r *readOnlySessionResolver) ResolveLIDToPN(ctx context.Context, jid types.JID) types.JID {
	if jid.Server != types.HiddenUserServer {
		return jid
	}
	pairs := r.deviceIdentities(ctx)
	if ownPN := resolveOwnIdentity(pairs, jid); !ownPN.IsEmpty() {
		return ownPN
	}
	var user string
	if err := r.db.QueryRowContext(ctx, "SELECT pn FROM whatsmeow_lid_map WHERE lid=?", jid.User).Scan(&user); err != nil {
		return jid
	}
	mapped := types.JID{User: user, Device: jid.Device, Server: types.DefaultUserServer}
	if !resolveOwnIdentity(pairs, mapped).IsEmpty() {
		return jid
	}
	return mapped
}

func (r *readOnlySessionResolver) ResolvePNToLID(ctx context.Context, jid types.JID) types.JID {
	if jid.Server != types.DefaultUserServer {
		return jid
	}
	pairs := r.deviceIdentities(ctx)
	if ownLID := resolveOwnIdentity(pairs, jid); !ownLID.IsEmpty() {
		return ownLID
	}
	var user string
	if err := r.db.QueryRowContext(ctx, "SELECT lid FROM whatsmeow_lid_map WHERE pn=?", jid.User).Scan(&user); err != nil {
		return jid
	}
	mapped := types.JID{User: user, Device: jid.Device, Server: types.HiddenUserServer}
	if !resolveOwnIdentity(pairs, mapped).IsEmpty() {
		return jid
	}
	return mapped
}

// The linked device can supply its own identity pair before the LID map does.
func resolveOwnIdentity(pairs map[types.JID]types.JID, jid types.JID) types.JID {
	for lid, pn := range pairs {
		if jid.ToNonAD() == lid {
			pn.Device = jid.Device
			return pn
		}
		if jid.ToNonAD() == pn {
			lid.Device = jid.Device
			return lid
		}
	}
	return types.EmptyJID
}

func (r *readOnlySessionResolver) deviceIdentities(ctx context.Context) map[types.JID]types.JID {
	rows, err := r.db.QueryContext(ctx, "SELECT jid,lid FROM whatsmeow_device")
	if err != nil {
		return nil
	}
	defer rows.Close()
	pairs := make(map[types.JID]types.JID)
	for rows.Next() {
		var phone, linked sql.NullString
		if err := rows.Scan(&phone, &linked); err != nil {
			return nil
		}
		pn, e1 := types.ParseJID(strings.TrimSpace(phone.String))
		lid, e2 := types.ParseJID(strings.TrimSpace(linked.String))
		if e1 == nil && e2 == nil && pn.Server == types.DefaultUserServer && lid.Server == types.HiddenUserServer && !pn.IsEmpty() && !lid.IsEmpty() {
			pairs[lid.ToNonAD()] = pn.ToNonAD()
		}
	}
	return pairs
}

func (r *readOnlySessionResolver) ResolveChatName(ctx context.Context, chat types.JID, pushName string) string {
	if chat.Server == types.GroupServer || chat.Server == types.NewsletterServer || chat.IsBroadcastList() {
		return chatNameFallback(chat, pushName)
	}
	var first, full, push, business, redacted sql.NullString
	err := r.db.QueryRowContext(ctx, `
		SELECT first_name, full_name, push_name, business_name, redacted_phone
		FROM whatsmeow_contacts
		WHERE their_jid=?
		ORDER BY full_name <> '' DESC, first_name <> '' DESC, business_name <> '' DESC, push_name <> '' DESC, redacted_phone <> '' DESC
		LIMIT 1
	`, chat.ToNonAD().String()).Scan(&first, &full, &push, &business, &redacted)
	if err == nil {
		info := types.ContactInfo{
			Found:         true,
			FirstName:     first.String,
			FullName:      full.String,
			PushName:      push.String,
			BusinessName:  business.String,
			RedactedPhone: redacted.String,
		}
		if name := wa.BestContactName(info); name != "" {
			return name
		}
	}
	return chatNameFallback(chat, pushName)
}

func chatNameFallback(chat types.JID, pushName string) string {
	if name := strings.TrimSpace(pushName); name != "" && name != "-" {
		return name
	}
	return chat.String()
}

// LinkedChatPhones reads the relevant identity pairs in one session query.
// As with ResolveLIDToPN, a missing session or map leaves chats unmapped.
func (a *App) LinkedChatPhones(ctx context.Context) (map[string]string, error) {
	users, err := a.DB().LinkedChatUsers()
	if err != nil || len(users) == 0 {
		return nil, err
	}
	r, err := a.readOnlySession()
	if err != nil {
		return nil, nil
	}
	return r.linkedPhones(ctx, users)
}
func (r *readOnlySessionResolver) linkedPhones(ctx context.Context, users []string) (map[string]string, error) {
	phones := make(map[string]string)
	owned := make(map[string]bool)
	for lid, pn := range r.deviceIdentities(ctx) {
		phones[lid.String()] = pn.String()
		owned[pn.User] = true
	}
	encoded, err := json.Marshal(users)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, `SELECT lid,pn FROM whatsmeow_lid_map
 WHERE lid IN (SELECT value FROM json_each(?))`, string(encoded))
	if err != nil {
		return phones, ctx.Err()
	}
	defer rows.Close()
	for rows.Next() {
		var lid, pn string
		if err := rows.Scan(&lid, &pn); err != nil {
			return nil, err
		}
		if lid != "" && pn != "" && !owned[pn] && phones[types.NewJID(lid, types.HiddenUserServer).String()] == "" {
			phones[types.NewJID(lid, types.HiddenUserServer).String()] = types.NewJID(pn, types.DefaultUserServer).String()
		}
	}
	return phones, rows.Err()
}
