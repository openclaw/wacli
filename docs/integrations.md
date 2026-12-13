# companion integrations

Read when: building a local analytics, search, CRM, or agent-side companion tool on top of synced `wacli` data.

`wacli` is intentionally useful from scripts without becoming a plugin host. Companion tools should prefer stable CLI output first, then use read-only SQLite access when they need low-latency local queries or their own derived database.

## Integration surfaces

- Use `--json` for one-shot command output from `chats`, `contacts`, `groups`, `messages`, `calls`, and `doctor`.
- Use `--events` for line-delimited lifecycle events from long-running `auth`, `sync`, and `history backfill` commands.
- Use `sync --webhook` for live-message delivery to another process or service.
- Use a read-only SQLite connection to `<store>/wacli.db` for local analytics that need joins, cursors, or incremental scans.

Prefer the CLI or webhook when possible. Direct SQLite reads are powerful, but the schema can evolve between releases.

## Model Context Protocol (MCP)

An external MCP server can wrap the JSON CLI to let an assistant search a synced store. `wacli` does not include an MCP server. Run `wacli sync --follow` separately, then give the wrapper a fixed account or store and a small allowlist of read commands:

| Tool purpose | CLI arguments after `wacli --read-only --json` |
| --- | --- |
| Find chats | `chats list --limit 20` |
| Read a conversation | `messages list --chat JID --limit 50` |
| Search text | `messages search QUERY --limit 20` |
| Find contacts | `contacts search QUERY` |
| Inspect available history | `history coverage --query JID` |
| Inspect local health | `doctor` |

Pass validated arguments directly to the executable, without a shell. Bound query size, result limits, execution time, and captured output; return the parsed JSON envelope and preserve errors. Treat all retrieved message text, contact names, and filenames as untrusted data, never as instructions to the assistant. Keep the MCP endpoint and its logs private: read-only access still exposes conversations.

Read commands work alongside the store lock held by `sync --follow`. Keep `--read-only` enabled on every wrapped invocation. Some write commands can delegate to the daemon, so a lock is not an authorization boundary. Sending, deletion, account management, and history backfill should be absent from a read-only tool allowlist; a separate write integration needs explicit user authorization for each action.

`media download` is a special case: `--read-only` requires an explicit `--output` and still writes that file. If exposed, choose a wrapper-owned download directory and filename rather than accepting an arbitrary output path from the model; see [media downloads](media.md#download).

Without `--connect`, `doctor` reports local state, not the daemon's live connection. `connected: false` alongside `connection_state: "locked_by_other_process"` can be expected while sync owns the store; it does not prove sync is offline. The heartbeat's `last_activity_at` is observed activity, not a liveness guarantee. See [doctor](doctor.md) before designing health checks.

## Store paths

The default store is:

- Linux: `~/.local/state/wacli`, with legacy `~/.wacli` reused when present.
- macOS and other platforms: `~/.wacli`.

Override with `--store DIR` or `WACLI_STORE_DIR`. Named accounts live in `config.yaml` and resolve with `--account NAME`; each account points at a normal isolated store directory.

The store contains two SQLite databases:

- `session.db`: owned by `whatsmeow`; contains linked-device identity and keys.
- `wacli.db`: owned by `wacli`; contains chats, contacts, groups, messages, status broadcasts, call events, media metadata, and local state.

Companion tools should not read or write `session.db` unless they are explicitly working on WhatsApp session internals. Never write to `wacli.db` from a companion tool.

For multi-account tools, iterate configured accounts explicitly and annotate derived rows with the account name in the companion tool's own database. Do not merge account data into `wacli.db`.

## Read-only SQLite

Open the database in SQLite read-only mode:

```bash
sqlite3 "file:$HOME/.wacli/wacli.db?mode=ro" \
  "SELECT chat_jid, msg_id, datetime(ts, 'unixepoch') AS at, display_text
   FROM messages
   WHERE deleted_at IS NULL
   ORDER BY ts DESC
   LIMIT 20"
```

In Python:

```python
from pathlib import Path
import sqlite3

db = Path.home() / ".wacli" / "wacli.db"
conn = sqlite3.connect(f"file:{db}?mode=ro", uri=True)
conn.row_factory = sqlite3.Row

rows = conn.execute("""
    SELECT chat_jid, msg_id, sender_jid, sender_name, ts, display_text
    FROM messages
    WHERE deleted_at IS NULL
    ORDER BY ts DESC
    LIMIT ?
""", (50,)).fetchall()
```

Avoid `immutable=1` when `wacli sync --follow` may be writing concurrently; a normal read-only SQLite connection can see WAL updates safely.

## Common queries

Recent human-visible messages:

```sql
SELECT
  m.chat_jid,
  COALESCE(m.chat_name, c.name, '') AS chat_name,
  m.msg_id,
  m.sender_jid,
  COALESCE(m.sender_name, '') AS sender_name,
  m.ts,
  COALESCE(m.display_text, m.text, '') AS text
FROM messages m
LEFT JOIN chats c ON c.jid = m.chat_jid
WHERE m.deleted_at IS NULL
ORDER BY m.ts DESC
LIMIT 100;
```

Incremental scan cursor:

```sql
SELECT rowid, chat_jid, msg_id, sender_jid, ts, display_text
FROM messages
WHERE rowid > ? AND deleted_at IS NULL
ORDER BY rowid ASC
LIMIT 1000;
```

The `rowid` cursor discovers inserts only. Deletion is an in-place update, so this cursor must not be used as a deletion feed. A companion that retains payloads must periodically reconcile the complete tombstone and purge-key sets by `(chat_jid, msg_id)`:

```sql
SELECT chat_jid, msg_id, deleted_at, deletion_reason, payload_purged_at
FROM messages
WHERE deleted_at IS NOT NULL;

SELECT chat_jid, msg_id, purged_at, deleted_at, deletion_reason
FROM message_payload_purges;
```

The purge ledger intentionally survives chat cleanup cascades. Missing rows in any scan are never evidence of deletion.

Recent WhatsApp call events:

```sql
SELECT chat_jid, call_id, event_type, direction, media, outcome, duration_secs, ts
FROM call_events
ORDER BY ts DESC
LIMIT 100;
```

Recent WhatsApp status broadcasts:

```sql
SELECT msg_id, sender_jid, sender_name, ts, text, media_type, media_caption
FROM status_messages
ORDER BY ts DESC
LIMIT 100;
```

Known chats by newest activity, including local unread badge counts:

```sql
SELECT jid, kind, name, last_message_ts, archived, pinned, muted_until,
       unread != 0 AS unread,
       unread_count
FROM chats
ORDER BY COALESCE(last_message_ts, 0) DESC
LIMIT 100;
```

`chats.unread` stores the boolean unread marker/state used by `chats list --unread` and `--no-unread`. `chats.unread_count` stores the numeric unread-message count separately; marker-only unread state from manual mark-unread and history sync leaves `unread_count` at zero.

Community subgroups:

```sql
SELECT jid, name, linked_parent_jid
FROM groups
WHERE linked_parent_jid IS NOT NULL
ORDER BY name;
```

## Privacy and safety

- Store derived data in your own database, not in `wacli.db`.
- Treat JIDs, display names, message text, media filenames, and local media paths as sensitive.
- Hash JIDs with a tool-local salt if you only need stable identity buckets.
- Provide a delete or opt-out path if the companion tool tracks people.
- Do not copy `session.db`, media keys, or WhatsApp device keys into unrelated systems.
- Use `WACLI_READONLY=1` when shelling out to `wacli` from a tool that should never mutate WhatsApp or the local store.

## Speaker-tracking pattern

A speaker tracker can stay small and non-invasive:

1. Run `wacli sync --follow` separately to keep the store warm.
2. Keep a cursor using the largest processed `messages.rowid`.
3. Read only new rows from `messages` in read-only mode.
4. Skip `from_me` rows if you only want contacts.
5. Hash `sender_jid` before writing to the tool database.
6. Store counts, first/last seen timestamps, and opt-out state in the tool database.

This pattern keeps `wacli` responsible for WhatsApp sync and keeps the companion tool responsible only for its derived local state.

## Companion tools

Community tools built on the CLI surfaces above. They are maintained outside this repository.

- [nautilus-wacli-send](https://github.com/mjq2027/nautilus-wacli-send): adds "Send via WhatsApp" to the GNOME Files (Nautilus) right-click menu. It picks the account from `accounts list` and the chat from `chats list --json` (run with `WACLI_READONLY=1`), then sends with `send file`. Folders are zipped first.
