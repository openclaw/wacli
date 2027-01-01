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
	if ownPN := r.resolveOwnIdentity(ctx, jid); !ownPN.IsEmpty() {
		return ownPN
	}
	var user string
	if err := r.db.QueryRowContext(ctx, "SELECT pn FROM whatsmeow_lid_map WHERE lid=?", jid.User).Scan(&user); err != nil {
		return jid
	}
	return types.JID{User: user, Device: jid.Device, Server: types.DefaultUserServer}
}

func (r *readOnlySessionResolver) ResolvePNToLID(ctx context.Context, jid types.JID) types.JID {
	if jid.Server != types.DefaultUserServer {
		return jid
	}
	if ownLID := r.resolveOwnIdentity(ctx, jid); !ownLID.IsEmpty() {
		return ownLID
	}
	var user string
	if err := r.db.QueryRowContext(ctx, "SELECT lid FROM whatsmeow_lid_map WHERE pn=?", jid.User).Scan(&user); err != nil {
		return jid
	}
	return types.JID{User: user, Device: jid.Device, Server: types.HiddenUserServer}
}

// The linked device can supply its own identity pair before the LID map does.
func (r *readOnlySessionResolver) resolveOwnIdentity(ctx context.Context, jid types.JID) types.JID {
	rows, err := r.db.QueryContext(ctx, "SELECT jid, lid FROM whatsmeow_device")
	if err != nil {
		return types.EmptyJID
	}
	defer rows.Close()
	for rows.Next() {
		var source, target string
		if err := rows.Scan(&source, &target); err != nil {
			return types.EmptyJID
		}
		server := types.HiddenUserServer
		if jid.Server == types.HiddenUserServer {
			source, target = target, source
			server = types.DefaultUserServer
		}
		from, err := types.ParseJID(strings.TrimSpace(source))
		if err != nil || from.ToNonAD() != jid.ToNonAD() {
			continue
		}
		to, err := types.ParseJID(strings.TrimSpace(target))
		if err == nil && to.Server == server {
			return types.JID{User: to.User, Device: jid.Device, Server: server}
		}
	}
	return types.EmptyJID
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
	encoded, err := json.Marshal(users)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, `SELECT lid,pn FROM whatsmeow_lid_map
 WHERE lid IN (SELECT value FROM json_each(?))`, string(encoded))
	if err != nil {
		return nil, ctx.Err()
	}
	defer rows.Close()
	phones := make(map[string]string)
	for rows.Next() {
		var lid, pn string
		if err := rows.Scan(&lid, &pn); err != nil {
			return nil, err
		}
		if lid != "" && pn != "" {
			phones[types.NewJID(lid, types.HiddenUserServer).String()] = types.NewJID(pn, types.DefaultUserServer).String()
		}
	}
	return phones, rows.Err()
}
