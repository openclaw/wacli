# Reading WhatsApp

For a named profile, prefix each command with `wacli --account NAME --read-only --json`. For the default store, use `wacli --read-only --json`. Data is the local mirror (see SKILL.md, freshness).

## JSON shapes

Use `--compact` (with `--json`): every message becomes a short object, empty fields left out.

| Field | Meaning |
|---|---|
| `id`, `chat`, `chat_name` | message ID and its chat JID: carry the account, `chat` and `id` together |
| `me` | `true` when the user sent it (then no `from`) |
| `from`, `from_name` | sender JID and the local contact name, when known |
| `ts`, `text` | time (UTC) and text; `--max-text N` cuts it and appends `… [+K chars]` |
| `media`, `file`, `caption` | `image`/`video`/`audio`/`document`, file name, caption |
| `reply_to`, `reaction`, `reaction_to` | quoted message ID; a reaction and the message it targets |
| `forwarded`, `edited`, `deleted`, `starred` | present only when true |
| `snippet` | the matching fragment in `messages search` |

Around the messages:

| Command | Path |
|---|---|
| `inbox` | `.data.chats[] {jid, name, kind, unread_count, last_message_ts, messages[]}`, `.data.has_more` |
| `messages list` / `search` | `.data.messages[]`, `.data.page {has_more, next_cursor}`, `.data.source.last_sync_at` |
| `messages context` | `.data[]` |
| `chats list` | `.data[] {jid, kind, name, unread_count, last_message_ts, muted_until, archived, pinned}` |
| `contacts search` / `show` | `.data[]` / `.data` `{jid, phone, name, alias, system_name}` |
| `write-access` | `.data {mode, until?}` |

Without `--compact` messages are PascalCase (`MsgID`, `ChatJID`, `Text`) and ~0.8 KB each.

## What's new

`wacli --read-only --json --compact --max-text 300 inbox --limit 20 --per-chat 5`: unread chats
(not muted, not archived), newest first, each with its latest messages oldest-first. `has_more`
true means there are more unread chats. Summarize per chat (who, what, what needs an answer); don't
paste raw messages back. Reading the mirror does not mark anything read on the phone.

## Who wrote it

`from_name` comes from the local contacts and is absent for strangers. Look one up with
`contacts show --jid <from>`, or several at once: `contacts resolve <jid> <jid> …`.
`…@lid` JIDs are WhatsApp's hidden IDs; `contacts resolve` maps them to phone numbers when known.

## Search

- `messages search "<words>"` matches **whole words only** (no stems, no prefixes, `*` is literal):
  `счёт` will not find `счета`. Try other word forms or one short distinctive word; 0 hits does not
  mean it isn't there. File names are searchable too.
- Filters: `--chat <jid>`, `--from <jid>`, `--after/--before YYYY-MM-DD`, `--has-media`,
  `--type text|image|video|audio|document`.
- `--context-before 2 --context-after 2` returns neighbours with each hit, saving a
  `messages context` call.

## Names, JIDs, paging

- Resolve a person or group to a JID first (`chats list --query`, `contacts search`) and use the
  JID afterwards. On reads `--chat` also accepts a phone number or an exact local name.
- Paging: repeat the same command and filters with `--cursor <.data.page.next_cursor>` while
  `.data.page.has_more` is true. The human hint about the cursor goes to stderr.
- Missing older messages: `history coverage --chat <jid>`; `history backfill --chat <jid>
  --count 50` asks the phone (it must be online).
- Media: `media download --chat <jid> --id <MsgID> --output ~/Downloads/wa/` (needs `--output`
  under `--read-only`).
