# Reading WhatsApp

All commands here: `wacli --read-only --json …`. Data is the local mirror (see SKILL.md, freshness).

## JSON shapes

Keys are snake_case for chats and contacts but PascalCase for messages: a guessed `.id` or
`.text` on a message is `null`.

| Command | Path | Useful fields |
|---|---|---|
| `chats list` | `.data[]` | `jid`, `kind` (`dm`/`group`), `name`, `unread_count`, `last_message_ts`, `muted_until`, `archived`, `pinned` |
| `contacts search` / `show` | `.data[]` / `.data` | `jid`, `phone`, `name`, `alias`, `system_name` |
| `messages list` / `search` | `.data.messages[]` | `MsgID`, `ChatJID`, `ChatName`, `SenderJID`, `SenderName`, `FromMe`, `Timestamp`, `Text`, `MediaType`, `Filename`, `MediaCaption` |
| (same) | `.data.page` | `has_more`, `next_cursor` |
| (same) | `.data.source` | `last_sync_at` (freshness) |
| `messages context` | `.data[]` | same message fields |
| `write-access` | `.data` | `mode`, `until` (absent: no end) |

Empty results are `null`, not `[]` (`.data.messages // []`). A message is ~0.8 KB of JSON, so
project before reading:

```bash
wacli --read-only --json messages list --chat <jid> --limit 15 \
  | jq -c '.data.messages // [] | .[] | {t: .Timestamp, me: .FromMe, from: (if (.SenderName // "") == "" then .SenderJID else .SenderName end), id: .MsgID, x: (.Text[0:300])}'
```

A message ID means nothing without its chat: always carry `ChatJID` + `MsgID`.

## What's new

1. `chats list --unread --no-archived --no-muted --limit 20` → `.data[] | {jid, name, unread_count}`.
   `chats list` has no "more" marker: 20 rows may mean there are more.
2. For the 10 chats with the most unread, `messages list --chat <jid> --limit <min(unread_count,15)>`
   projected as above.
3. Summarize per chat (who, what, anything that needs an answer). Don't paste raw messages back.
   Reading the mirror does not mark anything read on the phone.

## Who wrote it

In groups `SenderName` is often empty. Resolve `SenderJID` with `contacts show --jid <jid>`
(`alias` → `system_name` → `name`), or several at once: `contacts resolve <jid> <jid> …`.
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
