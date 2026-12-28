# messages

Read when: listing, searching, exporting, showing, inspecting local message context, or mutating stored messages.

Most `wacli messages` commands read from the local store. `messages edit`, `messages pin`, `messages delete`, `messages revoke`, and `messages forward` are remote WhatsApp mutations and require an authenticated, writable store.
WhatsApp status broadcasts are stored separately in `status_messages`; they are not returned by `messages list`, `messages search`, or `messages export`.

## Commands

```bash
wacli messages list [--chat JID] [--sender JID] [--from-me|--from-them] [--asc] [--limit N] [--after DATE] [--before DATE] [--forwarded] [--starred]
wacli messages search <query> [--chat JID] [--from JID] [--has-media] [--type text|image|video|audio|document] [--forwarded] [--starred] [--limit N] [--after DATE] [--before DATE]
wacli messages starred [--chat JID] [--limit N] [--after DATE] [--before DATE] [--asc]
wacli messages export [--chat JID] [--limit N] [--after DATE] [--before DATE] [--output PATH]
wacli messages show --chat JID --id MSG_ID
wacli messages context --chat JID --id MSG_ID [--before N] [--after N]
wacli messages edit --chat JID --id MSG_ID --message TEXT [--mention USER] [--post-send-wait 2s]
wacli messages pin --chat JID --id MSG_ID [--for 24h|7d|30d] [--unpin] [--post-send-wait 2s]
wacli messages delete --chat JID --id MSG_ID [--sender JID | --for-me [--delete-media]] [--post-send-wait 2s]
wacli messages purge --chat JID --id MSG_ID [--dry-run] [--confirm]
wacli messages revoke --chat JID --id MSG_ID [--sender JID] [--post-send-wait 2s]
wacli messages forward --chat JID --id MSG_ID --to RECIPIENT [--caption TEXT] [--pick N] [--post-send-wait 2s]
```

## Pagination and freshness

Identical redeliveries of received messages keep their original stored timestamp
and conversation order. A separate internal timestamp still rejects older
content replays. Existing rows keep their timestamps when the store is upgraded;
messages already reordered by an older version are not rewritten.

`list`, `search`, and `export` accept `--cursor TOKEN`. Repeat the original
query and filters; `--limit` can change. List defaults to newest first, export
to oldest first, and FTS search to relevance. Limits of zero or less retain the
legacy default of 50.

JSON keeps `data.messages` and `data.fts`, adding
`page: {has_more, next_cursor}` and
`source: {last_sync_at, scope: "local_archive"}`. An extra matching row determines
`has_more`. A cursor is returned only when there is another page and the store
supports cursors. Human output prints a continuation hint on stderr.

Cursors bind to the store, command, filters, order, and search backend. Message
writes, name/star changes, pruning, identity normalization, and index rebuilds
invalidate them. Restart at the first page after an invalidation; do not advance
`--after` by one second, because messages can share timestamps. Reads use one
SQLite view for rows, revision, and freshness. No snapshot files are created.

Old stores opened read-only keep first-page reads but cannot emit or consume
cursors until the next ordinary writable store open applies migrations.
`last_sync_at` is null until a successful connected one-shot/bootstrap sync or
an offline-backlog completion is recorded. Doctor uses this same state.
Heartbeats and the newest message timestamp do not establish successful sync.

All results describe retained local history only. A finished page traversal and
a recent sync do not certify complete WhatsApp history or continuous connectivity.

## Incremental changes

```bash
wacli --read-only --json messages changes --checkpoint
wacli --read-only --json messages changes --since beginning --limit 100
wacli --read-only --json messages changes --since CHECKPOINT --limit 100
```

This command never connects to WhatsApp. Supply `--since` or `--checkpoint`;
there are no chat/query filters. `data` contains `changes`, `has_more`, and
`next_checkpoint`, plus `store_id` for deduplication. A checkpoint captures the current sequence without reading
historical entries. It is distinct from a pagination cursor.

Records contain a store-local sequence, local recording time, message time,
operation, chat JID/message ID, and a reason when known. Operations are `upsert`,
`delete`, and `identity_move`. Identity moves include the new chat identity;
remove the old key and fetch the new key. Local cleanup emits `local_removal`;
remote tombstones retain their existing WhatsApp reason; payload purge emits
`hard_purge`. Message time never controls sequence ordering.

The journal has no text, captions, media, filenames, or credentials. Fetch current
state with existing reads. Intermediate content versions cannot be reconstructed.
Stored message columns are meaningful, excluding internal edit-order and content-freshness timestamps
and changes to an already-recorded deletion time. Identical stored values produce
no journal entry. Sync/history/backfill, local sends, edits, deletion, cleanup, and
identity normalization share atomic SQLite mutation triggers. Rollback exposes
neither the message mutation nor its change record.

A paginated drain captures a high-water boundary. New arrivals wait until the
next drain. Save `next_checkpoint` only after processing a successful response.
Retry the same checkpoint after failure; deduplicate by store identity and sequence.
This gives replay-safe reads, not exactly-once downstream processing.

Migration atomically seeds payload-free `upsert` references for every retained
message, including tombstones, without inventing past edits or removals. Read-only
unmigrated stores reject changes with writable-migration guidance.

Writable opens also reconcile pre-release retrieval migration numbers with the
receipt schema, preserving existing store identities and journal checkpoints.
Read-only opens never repair migration state.

Retention is **30 days, capped at 100,000 entries**, whichever removes older
entries first. Cleanup runs on writable opens and journal insertions. Reads never
perform cleanup. `beginning` and interrupted drains reject explicitly when their
unread range expires. If the seeded baseline exceeds the cap, `beginning` expires
immediately; retained messages and search results remain unchanged. Hard purge
removes retained journal references for that message and expires checkpoints whose
replay range now has a gap. The sequence high-water survives retention deletes.

To rebuild after expiry: capture a fresh checkpoint **before** a full paginated
export, process the export, then replay changes since that checkpoint. If a write
invalidates the export, discard its partial pages and restart it with the original
checkpoint. Keeping that anchor also catches arrivals with old message timestamps.
If the checkpoint expires during recovery, start a fresh recovery and report the
unrecoverable replay gap. All of this covers the local archive only.

## Search

Add `--context-before N --context-after N` to include visible chronological
neighbors around each hit. Each count is 0..20; context requests allow at most
100 hits per page. Zero/zero preserves the original output. JSON leaves matches
in `data.messages` and adds `data.context`, an array keyed by `chat_jid` and
`msg_id`, with a `messages` collection that includes the hit. Human output labels
context separately and marks the hit. Pagination counts hits only; context can
fall outside query and time filters. Deleted neighbors remain hidden. Verified
phone/LID equivalents share context, ordered by timestamp and row ID.

`--chat`, search `--from`, and list `--sender` accept numbers, JIDs, or exact
case-insensitive local names. Chat filters also match chat names. Sender filters
match local contact names and aliases. Explicit numbers/JIDs take precedence.
No network lookup or address-book change occurs. Missing names return an error;
ambiguous names list up to ten candidates and require an explicit JID.

```bash
wacli --read-only --json messages search invoice --chat "Ada" --context-before 3 --context-after 2
wacli --read-only --json messages list --sender "Ada" --limit 100
```

- Uses SQLite FTS5 when the binary was built with `-tags sqlite_fts5`.
- Falls back to `LIKE` if FTS5 is not available.
- `--type` accepts `text`, `image`, `video`, `audio`, or `document`. Round video notes are stored as `video`.
- Shared WhatsApp contact cards are stored as searchable text with contact names and phone numbers when WhatsApp includes a vCard payload, including iPhone cards that group properties as `item1.TEL` and `item1.FN`.
- `sent_by_ai` in message JSON means WhatsApp marked the message as written by a business's AI: `meta` for Meta's or `third_party` for another company's. It is a hint, not proof. Some unofficial clients add the Meta mark to button messages, so `meta` can be wrong. Your own messages (`FromMe`) can carry it too. The field is absent when no mark is known. That means unknown, not that a person wrote the message. A stored mark is kept if the message arrives again without one, and is removed when the message is purged. After a failed decryption, a retry without a mark can use the one that already arrived while the same `sync` keeps running, because it is held in memory. Scheduled messages can be stored without the mark. An edit's own mark is not applied to the message it changes. History sync only reports `meta`. Messages stored before this field existed need re-delivery or history re-ingestion. Replies in Meta AI's own `@bot` chats do not use this mark.
- Rich responses (including Meta AI text replies) retain visible text from the unified response, with legacy submessages as a fallback. Thinking-status and internal metadata text are excluded. Existing placeholders need message re-delivery or history re-ingestion; this does not change edit identity or protocol-event retention.
- HD photo and video uploads remain separate rows. Once a matching standard copy from the same sender is present in the chat, the HD row and new webhooks carry `ParentMsgID` and `AssociationType` (`HD_IMAGE_DUAL_UPLOAD` or `HD_VIDEO_DUAL_UPLOAD`). Resolve the parent within the same chat. Older rows need redelivery to acquire the link.
- Shared group history bundles appear as `group-history` media. Use `media download --chat JID --id MSG_ID` to save the bundle. The companion notice has no attachment. Downloading a bundle does not import the messages it contains.
- Encrypted announcement replies use the original message secret when available. The reply keeps its own identity and references the announcement. If the secret is missing or decoding fails, the unreadable diagnostic records `encCommentMessage:missing_secret` or `encCommentMessage:decrypt_failed` without payload content.
- Associated-child and group-status-mention wrappers retain their inner text, media, and reply context. Group invitations expose their caption, with the group name as a fallback. These parser fixes apply on re-ingestion; they cannot recover absent payloads or missing decryption keys.
- Events and event invites are stored as searchable text with the title, start and end in UTC, place, description and join link WhatsApp includes. Canceled events say so. Exports and message webhooks can include private join links and precise coordinates. Events synced earlier need message re-delivery or history re-ingestion.
- History sync unwraps disappearing-message, view-once, and document-with-caption envelopes the same way live messages are unwrapped, so their text, media, and reply context are stored instead of `(message)`.
- Business templates, interactive messages, and legacy button messages retain document, image, and video header attachments alongside their body text and buttons. These attachments use the normal media download and backfill commands. Previously stored text-only rows need message re-delivery or history re-ingestion to recover missing attachment metadata; the original payload is not retained locally.
- Comment payloads retain their inner text or media and their envelope's reply target. Album headers show expected image/video counts; those summaries do not recover missing child captions or undecryptable history.
- `--starred` restricts list/search results to messages marked as starred by WhatsApp.
- Time filters accept RFC3339 or `YYYY-MM-DD`.

## Buttons and location pins

`messages list`, `search`, `starred`, `context` and `show` display button labels and their links or call numbers. Use `--full` or `messages show` to see a long link in full. Searching a label or URL also finds buttons already in your archive. The index excludes internal button IDs and call numbers. The first writable open updates the existing FTS index for messages with buttons. Until then, read-only searches use literal `LIKE` matching. Restart pagination after an index update or when upgrading from an older `LIKE` search cursor.

```sh
wacli --read-only messages search tickets.example.org
wacli --read-only --json messages show --chat 15550101010@s.whatsapp.net --id MESSAGE_ID
```

For a stored pin or live location, `messages show` prints decimal coordinates. Message JSON and exports include a `Location` object with `Latitude`, `Longitude`, `Name`, `Address` and `IsLive` when available. Live shares show the last stored position. Deleted messages and older pins without coordinates omit this field. Treat exports as sensitive because they may contain precise positions and private links.

When sync can read only part of a business message, it keeps the supported content and warns about skipped carousel, product, order or native-flow components. Unsupported native-flow controls are excluded from quick replies on new imports. The `partial_message_payload` warning identifies the component without including button parameters. Messages with no readable content still use the [unreadable-message diagnostics](#unreadable-message-diagnostics).

## Delivery state

Messages you sent carry `DeliveredTo` and `ReadBy`: how many recipients reported the message delivered, and how many of those went on to read it. A direct chat counts one recipient; a group counts one per participant who reported, so a chat where everybody has read is distinguishable from one where a single member has. Playing a voice note counts as reading it, and a state never moves backwards.

Malformed receipt entries are skipped while valid entries in the same batch are retained. A `message_receipt_invalid` warning, for a receipt whose chat or recipient cannot be read, keeps that sync incomplete: retry sync and report repeated warnings. This does not recover skipped receipts or certify freshness; genuine storage failures also keep freshness unchanged.

Some group receipts arrive without naming the message they report on. They are skipped with a single `message_receipt_unattributed` warning per sync and do not hold back freshness: no message can be identified from those entries. Malformed chat or sender identities and storage errors still suppress freshness.

`messages show` reports the same two counts plus `Receipts`: each recipient's name, JID, furthest state (`delivered`, `read` or `played`) and when they reported it, so you can see who in a group has read a message. A member with no row has reported nothing yet. An identity migration from a `@lid` chat to its phone number carries the reports with their messages, counting a recipient that reported under both identities once.

Only reports that arrive while `sync` is connected are kept: WhatsApp announces each one once and does not repeat it. Messages sent before a store started keeping them, or while nothing was connected, stay at zero on both counts, which means "sent, nothing reported" rather than "not delivered". Your own notes chat receives no report at all, since the only recipient is the account itself. Reports about incoming messages are not kept: they say nothing about your own.

## Media captions

Plain audio messages have an empty `MediaCaption`. Their `Text` keeps the `[Audio]` display fallback, so they can still match searches for `Audio`. Text supplied alongside an audio payload remains its caption, including a literal `[Audio]` supplied by the sender. Existing rows are not migrated; an ordinary live or history re-ingestion can replace a legacy synthetic caption, subject to the existing edit and deletion rules.

## Replies and media captions

Human output shows a media message's caption after its placeholder (`Sent image: dinner receipt`); a document without a caption shows its file name. A reply shows who wrote the quoted message and what it says, then its own words: `> Ana: «Sent image: dinner receipt» paid`. `messages show` prints `Quoted sender: Ana (JID)` and the quote on its own line.

JSON adds `quoted_sender_name` and `quoted_text` to replies. Both are looked up at read time from the quoted message in the local store (`me` for your own messages), so existing history reads the same way without a re-sync; nothing new is stored. When the quoted message is not in the store, `quoted_text` falls back to the quote text sync recorded and `quoted_sender_name` to the quoted sender's contact name or number.

## Starred

- `messages starred` lists starred messages ordered by star time when app-state events provide it; history-imported rows fall back to message time.
- `--after` and `--before` on `messages starred` filter by that stored star time.
- Starred state is imported from history sync and app-state star/unstar events.

## Export

- `messages export` writes a JSON export envelope with messages ordered oldest first.
- Use `--chat` to export one chat, or omit it to export recent messages across chats.
- Use `--after` and `--before` to bound the exported time window.
- Use `--output` to write the JSON export to a file.

## Edit and Delete

- Incoming edits and revokes apply to the original message in its conversation. Sync keeps messages from other people marked as incoming. This change leaves rows misfiled by older versions untouched.
- `messages edit` updates one of your own recent sent text messages. WhatsApp only accepts edits inside its current edit window. An edit replaces the whole message, so pass each person to keep tagged with repeatable `--mention USER`, as with `send text`; without it, an `@number` in the new text shows as plain text. A running `sync --follow` from before `--mention` refuses such an edit and sends nothing; restart sync after upgrading.
- `messages forward` preserves the original caption by default. Use `--caption "New caption"` to replace it or `--caption ""` to remove it from an image, video, GIF or document. The forward reuses the attachment and keeps the forwarding marker. Text, audio and sticker forwards reject this option.
- `messages pin` pins a stored message, yours or someone else's, at the top of its chat for everyone, as WhatsApp's own Pin does. `--for` sets how long it stays pinned (24h, 7d or 30d, default 7d), and `--unpin` removes the pin. In a group where only admins can edit group info, only an admin can pin. A running `sync --follow` from before `messages pin` refuses the request and sends nothing; restart sync after upgrading.
- `messages delete` revokes one of your own sent messages for everyone. `messages revoke` is the explicit form of the same delete-for-everyone operation.
- In groups where you are an admin, `delete` and `revoke` can also remove another member's message for everyone. By default, wacli uses the stored sender. Pass `--sender JID` (phone number, `@s.whatsapp.net`, or `@lid`) to supply the original sender or a verified alias. The revoke keeps the stored participant when you supply an alias. A conflicting sender is rejected. If the sender is missing locally, wacli sends the request but leaves the local row unchanged until sync confirms the deletion. Only `revoke` can target a message missing from the local store. Use `--sender` only in groups and only for deletion for everyone. WhatsApp checks your admin rights when it receives the revoke.
- When `sync --follow` holds the lock, both commands can delete a stored message for everyone, including as a group admin. Use the full, case-sensitive ID. The command resolves the chat before queueing. Sync rechecks the stored chat, phone-number/LID mapping, sender and message ID before it sends. Ambiguous or changed targets are refused. Group admin delegation requires a stored sender, even with `--sender`. Stop sync first to supply a missing sender or revoke a message missing from the store.
- `messages delete --for-me` removes a stored message only for your WhatsApp account. It works for messages you sent or received while `sync --follow` is running. Sync checks the exact row, direction, sender, timestamp and chat mapping again after waiting for earlier app-state writes. It submits one `deleteMessageForMe` patch and marks the local message deleted after success. Delegated account-only deletes skip `--post-send-wait` and leave media files in place.
- To remove downloaded files too, stop sync first and use `--for-me --delete-media`. This combination needs the direct store lock. An older sync process refuses delegated account-only deletes before acting. Restart sync after upgrading.
- Delegated JSON results include `delegated: true`. Account-only deletes also return `deleted_for_me: true` and `deleted_media: false`. If WhatsApp accepts a delete but saving the local deletion fails, the result includes `store_warning`. Avoid repeating an accepted delete. If the outcome is unknown, check the chat before trying again.
- `messages forward` forwards a stored text, image, video, GIF, audio, sticker, or document message to another recipient and marks the outgoing copy as forwarded. Media forwards require synced media metadata; reaction forwarding is not supported.
- These commands look up the target in the local store first and honor `--read-only`/`WACLI_READONLY`. You can only edit your own messages.
- Deleted messages and WhatsApp delete-for-me events are kept as local tombstones with `deleted_at` and `deletion_reason`. Their original text, reply, interactive, and media metadata remains available to direct `messages show`, but tombstones stay hidden from normal list/search/starred/export results and FTS.
- Sync, history, and backfill ingestion merge messages by chat JID and message ID. A message missing from any partial import is left unchanged, and a later live copy does not resurrect an existing tombstone.
- `messages purge` is the deliberate payload-erasure path. It only accepts an already tombstoned row, removes downloaded local media, clears its retained `wacli.db` payload, and requires confirmation unless `--confirm` is passed. A minimal tombstone with `payload_purged_at` and a non-cascading purge-ledger key remain so later sync or history imports cannot restore the payload after chat cleanup.

## LID mapping

When a phone-number chat JID maps to a stored `@lid` row, list/search/show/context include the mapped rows so historical LID splits do not hide messages.

## Examples

```bash
wacli messages list --chat 1234567890@s.whatsapp.net --asc
wacli messages list --from-me --limit 20
wacli messages starred --limit 20
wacli messages search "invoice" --has-media --type document
wacli messages search "invoice" --starred
wacli messages export --chat 1234567890@s.whatsapp.net --after 2024-01-01 --before 2024-02-01 --output messages.json
wacli messages show --chat 1234567890@s.whatsapp.net --id ABC123
wacli messages context --chat 1234567890@s.whatsapp.net --id ABC123 --before 3 --after 3
wacli messages edit --chat 1234567890@s.whatsapp.net --id ABC123 --message "updated text"
wacli messages edit --chat 123456789@g.us --id ABC123 --message "updated @15551234567" --mention +15551234567
wacli messages delete --chat 1234567890@s.whatsapp.net --id ABC123
wacli messages delete --chat 1234567890@s.whatsapp.net --id ABC123 --for-me
wacli messages purge --chat 1234567890@s.whatsapp.net --id ABC123 --dry-run
wacli messages revoke --chat 1234567890@s.whatsapp.net --id ABC123
wacli messages delete --chat 123456789-123345@g.us --id ABC123 --sender 1234567890@s.whatsapp.net
wacli messages forward --chat 1234567890@s.whatsapp.net --id ABC123 --to "Family"
```

Raw message text, captions, and explicit edits retain their original whitespace in stored records and JSON output. Human display text remains normalized. Content trimmed by an older version cannot be reconstructed from the local store alone.

## Unreadable-message diagnostics

Newly imported history rows retain diagnostics without replacing a previous observation or renewing its retention window. The warning limit affects terminal output only.

Newly observed unreadable events and unhandled payloads can add a `diagnostic`
object to read-only message JSON: `kind`, `detail`, and `observed_at` (Unix
seconds). Kinds distinguish `unavailable`, `undecryptable`, `protocol`, and
`unhandled_payload`. An omitted object means no retained classification; a
`(message)` placeholder alone never proves a decryption failure.

The store retains one content-free classification per chat/message identity,
with details capped at 160 characters, for up to seven days and 1,000 identities
per account. Trimming occurs on diagnostic writes; expired entries are hidden
on reads. No raw payload, ciphertext, or message body is retained in diagnostics.
A failure can be recorded before a message row exists; it appears on message
output only if a matching row arrives. No placeholder is manufactured solely
for a failure notification. Older stores and older events remain unclassified.

A later readable copy updates the existing message identity and clears its
diagnostic. Late failure notifications cannot reclassify readable or deleted
messages. Local deletion, revocation, and payload purge remove the diagnostic;
LID reconciliation moves it to the canonical identity. These records are
operational hints, not an audit trail or a guarantee of completeness.

WhatsApp may automatically request a retry where the failure permits one.
There is no targeted existing-session command guaranteed to recover unreadable
text. `history backfill` requests older history from a stored anchor; it cannot
promise repair of a newer unreadable placeholder, and diagnostics contain no
recoverable plaintext.
## Received mentions

Message JSON includes `mentioned_jids` in the exact order received in WhatsApp
message context, including repeated JIDs. Text and display text remain unchanged.
These are protocol identities, not guesses based on `@digits` in the text; use
`contacts resolve` for an offline LID/phone/name lookup.

`null` means metadata was not observed (including legacy rows and unsupported
payloads); `[]` means a supported payload was observed without mentions. New
live and history messages populate this field. Upgrading cannot reconstruct
metadata that was discarded by an earlier version.

Accepted content edits replace the metadata. Stale replay cannot replace newer
metadata. Local text-only edits clear it to unknown; they do not infer mentions
from text. Deletion/revocation and payload purge clear it, and later replay cannot
restore it to a tombstone. Chat identity reconciliation carries metadata only
when it matches the selected message version and body; mentioned JIDs themselves preserve
the original protocol identity for reliable offline resolution.
## Previous edited text

`wacli --read-only --json messages edits --chat JID --id ID` returns up to 20
retained previous text/caption versions, newest replacement first. The current
body remains in normal message output. History begins when this version observes
an accepted content edit; it cannot recover bodies already overwritten by older
versions. Identical replay and rejected stale edits do not create versions.

Each revision records the previous `text` and `media_caption`, `version_at`, and
`replaced_at` (Unix seconds). Each text field is limited to 16,384 Unicode
characters; `truncated: true` reports when either field exceeded that limit.
History contains no media files, raw payloads, or snapshots of reactions/receipts.
It is read locally and is not added to full-text search or the content-free change
journal. Local and received edits use the same transactional capture.

Deleting or revoking the message clears all retained revisions, even when the
current tombstone retains content. Payload purge and physical deletion also clear
them, and replay cannot recreate history for a tombstone. Chat identity merges
carry revisions and enforce the same 20-version bound without creating synthetic
edits. SQLite files and backups may retain old pages; this is a logical retention
policy, not a secure-erasure guarantee.
## Wait for a newly stored message

```sh
wacli --read-only --json --timeout 10m messages wait --chat 123@s.whatsapp.net --exclude-local-sends
wacli --read-only --json messages wait --chat 123@s.whatsapp.net --after CHECKPOINT
```

`messages wait` keeps one local database reader open and checks for insertion
records every 250 ms. It never connects to WhatsApp or takes the writer lock.
Without `--after`, it captures the current position and waits for the next first
insertion into a selected chat. Repeat `--chat` for more chats. Edits, receipts,
redelivery, and identity reconciliation do not create new arrivals; newly
backfilled history does, because it is first stored now.

JSON returns `message`, `local_send`, and `next_checkpoint`. Re-arm with that
checkpoint and the same chat/filter selection. On timeout, `message` is null,
the latest checkpoint is still returned, and the process exits with code 3.
Other failures use code 1. Checkpoints belong to one store and filter and expire
after 30 days or 100,000 arrivals; an expired checkpoint fails explicitly.

`--exclude-local-sends` uses a durable intent recorded with the generated message
ID before transport, so even an echo arriving before the send returns is local.
It does not infer provenance from sender names or `FromMe`; messages sent on a
phone or other linked device still qualify. Old rows are seeded as already seen
and never emitted retroactively. Failed-send intents without a row expire after
30 days. Content-free first-seen identities remain after local payload deletion
to prevent replay from becoming a new arrival; they contain no message body.
