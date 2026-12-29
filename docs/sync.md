# sync

Read when: running continuous capture, one-shot sync, contact/group refresh, or background media download.

`wacli sync` requires an existing authenticated store and never displays a QR code. It captures WhatsApp Web events into the local SQLite store.

Startup repairs historical LID identities using indexed message lookups without rebuilding unchanged search content. Interrupting startup stops identity repair between individual identities; the next run resumes any remaining repairs.

Broadcast-list chat names come from the local WhatsApp contact store, then the message's push name, then the list JID. Sync does not query group metadata for broadcast lists.

A message sent by this account never names its chat from its push name, because that is the account's own: chat names come from the contact or group, then the JID, and a name already stored is never replaced by the bare JID. Names stored by earlier versions are not rewritten; a contact or an incoming message renames the chat.

Remote logout stops sync and emits `logged_out`; it retains the existing successful-stop exit status. `auth status` and `doctor` remember the observed revocation until a confirmed login.

## Queued messages

Every command that connects stores readable chat messages before confirming delivery. A standalone command uses local metadata and saves attachment details without downloading files or posting webhooks. A later sync does not replay those side effects. Keep `sync --follow` running for continuous capture, downloads and webhook delivery.

If WhatsApp has announced a backlog and messages are still arriving, a standalone command allows up to three extra seconds before disconnecting. It stops waiting when the backlog finishes, after half a second without a message, or when the command timeout expires, whichever comes first.

If storage fails, `--events` reports `store_failed` with `chat`, `message_id` and `error`. Resolve the storage problem and restart sync. A message that exceeds a storage cap stays unconfirmed. A connection may end with backlog still queued. If WhatsApp redelivers an interrupted message, the client can reuse its buffered plaintext and the same local message ID. Redelivery depends on the server. If WhatsApp supplies a new linked identity for the sender between attempts, the SDK can still confirm a replay without delivering it to wacli.

When an encrypted reaction is missing the original message secret, wacli records the target and leaves the delivery pending for one retry. If the secret is still unavailable on redelivery, wacli warns and confirms the saved reaction without an emoji. Encrypted comments and poll updates also get one retry for a missing secret, including during history import. Encrypted edits get a retry while the failure diagnostic is retained, leaving the original unchanged if the secret remains unavailable. Live poll updates can wait one additional delivery for a missing poll. A partial history page can omit the poll entirely. Database errors still leave the delivery pending.

Standalone commands defer phone recovery and history downloads to sync. Sync sends the history receipt (`hist_sync`) only after it stores the chunk. The SDK can still acknowledge its own decryption panics and send a separate `peer_msg` receipt for a phone resend or peer-routed history notification before storage succeeds. Whether that receipt affects redelivery is unknown.

After an eligible decryption failure, a one-shot sync allows up to 75 seconds for the SDK’s phone request before treating the queue as idle. The wait ends early when the queue advances. The command timeout still applies.

## Incoming scheduled messages

For messages scheduled by someone else, wacli saves the encrypted envelope and WhatsApp’s release notification separately in `wacli.db`. They can arrive in either order and survive a restart. Protect the database and its backups. They can contain pending ciphertext and decryption keys.

The message becomes searchable when both parts arrive, with the scheduled time supplied by WhatsApp. A local timer never unlocks it. If the parts use different addresses for the same person, sync checks for a verified phone number and linked ID mapping at startup and once a minute in follow mode. If WhatsApp omits the time, wacli uses the release notification time. Cancellation suppresses the pending message. When a cancellation arrives before any envelope, it covers that message ID through the cancellation second. When the canceled key is known, a new key can replace it in the same second. A newer replacement envelope for the same message supersedes its old release key. If two envelopes have the same timestamp down to the second, the first valid release decides which one appears. Completion clears the pending content and retains identifiers to suppress replay.

Live sync queues one ordinary message webhook at release. As with other messages, webhook delivery is best effort. History imports and standalone commands do not post webhooks. Old empty rows need a new copy of the envelope and its release notification. This does not add scheduled sending.

## Command

```bash
wacli sync [--once] [--follow] [--idle-exit 30s] [--max-reconnect 5m] [--stale-threshold DURATION] [--presence-mode normal|quiet] [--send-spacing DURATION|MIN-MAX] [--max-messages N] [--max-db-size SIZE] [--download-media] [--refresh-contacts] [--refresh-groups] [--refresh-channels] [--events] [--webhook URL] [--webhook-secret SECRET | --webhook-secret-file PATH] [--webhook-events LIST]
```

## Modes

- Default behavior follows continuously.
- `--once` exits after sync becomes idle.
- `--idle-exit` controls idle exit timing in once mode.
- `--max-reconnect 0` keeps reconnecting indefinitely. Any other value ends sync if it can't reconnect in that time after a disconnect is reported. If only the check below finds sync offline, it keeps trying.
- Every minute, `sync --follow` reconnects if it is offline and nothing else is connecting. If WhatsApp refuses the login:
  - It retries after about 1, 2, 4… minutes, up to an hour, and never before a temporary ban (402) ends. A good login starts the count again. These waits are only for sync's own retries: a command that needs the connection, such as `presence typing`, can still make sync connect during them.
  - It does not retry until restarted when WhatsApp says the client is outdated (405, update wacli first) or rejects its user agent (409).
  - 401, 403 and 406 sign this device out instead, and 500, 503, 413 and 414 still reconnect at once.
  - `--max-reconnect` limits only opening the connection. Refused logins do not end sync.
  - The code is printed at the first refusal, when it changes and when a new ban is longer than the last one printed, with what happens next: `WhatsApp refused the login (400: unknown error). Next attempt in about 1m0s, then less often, down to once an hour.` With `--events` it is `login_refused`, with `reason`, `reason_code` and, if it will retry, `retry_in`.
- If WhatsApp revokes the linked session, sync emits a terminal `logged_out` event, cancels any reconnect already in progress, and exits cleanly. Re-pair with `wacli auth logout` followed by `wacli auth --phone`.
- `--max-messages N` stops before storing more than `N` total messages locally.
- `--max-db-size SIZE` stops when `wacli.db` plus SQLite sidecars reaches `SIZE` (`500MB`, `2GB`, etc.).
- `--download-media` runs a bounded media downloader for sync events. Clean one-shot and bootstrap runs finish queued downloads before exiting; cancellation, errors, and storage-limit exits stop immediately.
- `--send-spacing DURATION|MIN-MAX` paces serialized operations delegated to a running follow process. A single duration such as `2s` sets a fixed minimum gap; a range such as `500ms-5s` chooses a fresh random gap for each operation. It is disabled by default. With or without pacing, the caller's command timeout includes time queued behind earlier operations, pacing, and the operation itself; a request that is still queued when its caller's deadline is reached is refused with an explicit "it was not sent" error and is never dispatched later (#446). If the caller times out waiting for a reply after dispatch, the error says the operation may still have gone through, so check before retrying. Delegated `chats mark-read`, `chats mark-unread`, `contacts check`, `groups create`, and `groups invite link` share this queue and timeout budget; delegated `groups info` and `profile picture-info` lookups skip the queue and pacing but keep the same timeout budget; delegated archive, pin, mute, and `contacts save` changes skip the queue and pacing but keep the same timeout budget. Those are app-state writes: the app serializes them with its own app-state coordinator, which also owns their pre-write sync and recovery and can wait minutes on it, so they must not hold the send queue (#454).
- `--refresh-contacts` imports contacts from the session store.
- `--refresh-groups` fetches joined groups live and updates local group metadata and participant snapshots.
- `--refresh-channels` fetches subscribed WhatsApp Channels live and updates local chat rows.
- `--webhook URL` posts successfully stored live message events as JSON on a bounded background worker. The payload includes `ChatName` when a locally resolved chat name is available.
- `--webhook-secret-file PATH` reads a signing secret once at startup and keeps its value out of process arguments. Use a private regular file (up to 64 KiB). One trailing LF or CRLF is removed. Empty or whitespace-only secrets are rejected. Use this option or `--webhook-secret SECRET`, never both. Signed requests include `X-Wacli-Signature: sha256=<hmac>`.
- `--webhook-events LIST` selects which event types are posted, as a comma-separated list of `message`, `receipt`, and `chat_presence`. The default is `message`, which preserves the earlier message event shape. A list that omits `message` stops message posts, so `--webhook-events receipt` posts receipts only. `chat_presence` needs `--presence-mode normal` (the default): WhatsApp only sends typing notifications to devices that mark themselves available. See [Webhook payloads](#webhook-payloads).
- Webhook delivery is best-effort: failures, request timeouts, and full-queue drops are logged as warnings and do not stop sync. Retries/backoff are intentionally out of scope for this flag.
- If neither storage cap is configured, sync prints one warning because WhatsApp history can grow the local database substantially.
- `WACLI_SYNC_MAX_MESSAGES` and `WACLI_SYNC_MAX_DB_SIZE` apply the same caps to `auth` bootstrap sync and `sync`.
- With `--lock-wait`, a supported command uses the first available connection to the running sync. A short-lived writer can still release the lock for direct execution. A sync that is starting can accept the command during the wait. The lock wait limits discovery. The original command timeout still covers the whole request, including its reply.
- If sync stops before any request bytes are written, the command can keep waiting for the lock. After a write, a lost reply or timeout leaves the outcome uncertain. Check the chat before retrying. An explicit refusal from an older sync is final. Restart sync after upgrading.
- On the macOS and Linux Unix socket, clients can close the write side after sending one JSON request and still read the reply. Closing the connection completely cancels queued work. An operation that already started may still complete.
- After `sync --follow` finishes startup and opens its local delegate transport, these commands for the same store are delegated to it so they do not fail on the store lock:
  - `send text`, `send file`, `send sticker`, `send voice`, `send status`, `send react`, `send location`, `send contact`, `send poll`, and `send select`.
  - `poll vote`, `presence typing`, `presence paused`, `messages edit`, `messages pin`, and [stored message deletion](messages.md#edit-and-delete) with `messages delete`, `messages revoke` or `messages delete --for-me`.
  - `chats mark-read`, `chats mark-unread`, `chats archive`, `chats unarchive`, `chats pin`, `chats unpin`, `chats mute`, and `chats unmute`.
  - `contacts check` and `contacts save`.
  - `groups create`, `groups invite link get`, `groups invite link revoke`, and `groups info`.
- Deletes for everyone use the send queue and make one revoke call. `messages delete --for-me` uses the app-state coordinator and makes one account-only patch. Adding `--delete-media` requires the direct lock. The original command timeout includes lock waiting, target lookup and queue time. An older sync process rejects unsupported requests before sending. Restart `sync --follow` after upgrading to enable deletion.
- Restart `sync --follow` after upgrading to enable newly supported commands such as `send status`; an older process rejects unsupported requests without sending.
- After connecting, sync fetches WhatsApp chat app-state deltas (`regular_high` and `regular_low`) so starred, delete-for-me, mute, archive, pin, and mark-read changes made while `wacli` was offline are caught up instead of relying only on live push notifications.
- After an upgrade, sync asks the phone for missing **Keep chats archived** settings and archive timestamps while incremental sync continues. Only a [fully stored snapshot](chats.md) can settle omitted values. Existing replay requests still run. Older versions used the same record for missing metadata and interrupted writes, so sync cannot safely discard those records on upgrade.
- If a snapshot write still fails after one retry, sync keeps the failed changes and tries again on later events and at shutdown. If the write still fails, sync saves which chat settings are missing. After a restart, a snapshot that omits a failed setting leaves recovery pending. If overlapping updates cannot establish which pin is newer or a read covers fewer messages, sync waits for the missing state before filling any gaps. Whatsmeow ignores phone answers at or below the saved version, so recovery can stay pending until a newer snapshot arrives. Sync can ask again on restart or after six hours in the same process. It leaves the saved version intact.
- Sync imports messages sent from your other linked devices into the destination chat with `from_me=true`, so local history covers both incoming and outgoing conversation sides.
- Sync decrypts encrypted message edits and updates the original local row only when the authenticated sender, chat, and target message match. For incoming one-to-one edits, a sender-relative target key may name this account’s phone JID or LID; the authenticated sender and original message must still match. Malformed, redirected, or unsupported edits are rejected without changing local history or emitting a message webhook.
- If whatsmeow reports an app-state LTHash mismatch, sync attempts one full refresh for that collection before requesting a phone snapshot. Contacts use the same recovery as other app-state writes. Recovery uses a durable intent and ordered local persistence; interrupted work is replayed at the next startup before incremental fetches. Full refresh and phone recovery have independent timeouts, and each collection gets at most one automatic recovery sequence per sync run. Failed recovery retains its intent and emits a warning while normal message/history handling continues.
- Empty app-state key shares are rejected before key storage, and their account-scoped unavailable status is retained in `wacli.db` across client restarts. A later usable key share clears that status. A collection that needs a known empty key uses the bounded full-refresh and phone-snapshot recovery path when it is next fetched or decoded, including one-shot chat-state commands. Ordinary missing keys keep waiting for normal delivery. Recovery succeeds only when usable snapshot keys are available; failure preserves recovery state and prevents the requested chat-state write.
- Sync stores WhatsApp call signaling and call-log metadata in `call_events`; inspect it with `wacli calls list`.
- Sync stores WhatsApp status broadcasts in `status_messages`, separate from normal chat `messages`.
- Sync stores location pins and live-location shares in `message_locations`, keyed by (`chat_jid`, `msg_id`); the message row keeps `media_type=location` (or `live_location`). Pins synced before this table existed have no coordinates and cannot be backfilled.
- Unreadable messages emit an `undecryptable_message` warning with chat, sender, and message ID. Its `recovery=requested_if_possible` field is conditional: sync requests a primary-device copy immediately when ciphertext is absent or on an eligible first decryption failure; repeated failures, cancelled requests, and bot-message secret failures can take different paths. `is_unavailable` also covers missing group sender keys, so it does not identify the exact retry path. The SDK skips recovery requests for unavailable content marked `view_once` or `sender_drop`; recovery does not guarantee a readable copy. Restart an existing `sync --follow` process after upgrading to enable the updated client behavior.
- Sync and history import skip standalone key exchanges (sender, app state, contact hash, group root and companion recovery), LID migration mappings, history notifications and group member label changes. These controls do not create message rows, count as stored messages, trigger message webhooks or emit unhandled-payload warnings. History downloads and [member label updates](groups.md#member-labels) still run. Content delivered alongside a control or later under the same ID is stored normally. Existing placeholders stay in place.
- Unsupported payloads still get a `(message)` row and an `unhandled_message_payload` warning. For protocol messages the warning includes the subtype. Unknown enum values appear as numbers, such as `protocolMessage:9999`. A missing subtype appears as `protocolMessage`.
- In an interactive terminal, routine connected/history/progress updates share one updating stderr status line. Warnings and errors still print as separate lines so they remain visible.
- `--stale-threshold DURATION` in follow mode detects keepalive failures. If whatsmeow reports that the last successful keepalive is older than this duration, sync force-closes the connection and reconnects. Healthy quiet sessions are not reconnected just because no chat events arrive. Disabled by default (`0`); accepted values are `1s` up to but not including `2m20s`, which reserves one maximum keepalive probe interval plus response deadline before whatsmeow's own 3-minute auto-reconnect window.
- `--presence-mode normal|quiet` controls global linked-device presence during sync. `normal` is the default and preserves the existing behavior: sync sends available presence after connecting or receiving a push-name update, then sends unavailable presence on cleanup. `quiet` suppresses the available-presence sends while keeping the final unavailable cleanup; use it for personal-number mirrors where keeping primary-phone notifications audible matters. WhatsApp ultimately controls notification routing, so this mode avoids the active linked-device signal but cannot guarantee phone behavior on every platform.
- A `stale` NDJSON event is emitted when the threshold is exceeded, containing `threshold`, `idle_duration`, `error_count`, and `source` fields.
- While `sync --follow` is running, a `HEARTBEAT` file is written to the store directory (at most once per minute) with the last observed follow activity timestamp in RFC 3339 format. External watchdogs or `wacli doctor` can read this as an activity marker; quiet healthy sessions may not update it because successful keepalives are silent, and keepalive health is reported separately through `stale` events.
- `--events` emits one NDJSON lifecycle event per stderr line for machine consumers. Routine human progress/status lines, interrupt prompts, and command errors are emitted as events while events are enabled.
- `history_sync` reports the number of conversations in each chunk processed by `sync` or `history backfill`. Optional `sync_type`, `chunk_order` and `progress` fields reflect what the phone sent. Chunk numbers can repeat across transfers. Noninteractive text output includes the same details.
- To diagnose repeated phone notifications, run `wacli sync --follow --events` and look for `history_sync` after reconnecting. The synced-message count also includes ordinary offline deliveries. Quiet presence does not suppress phone history transfers.
- `offline_sync_preview` reports the server's announced reconnect backlog with `total`, `messages`, `receipts`, `notifications`, and `app_data_changes`; `offline_sync_completed` reports the server's final `count`. Without `--events`, both print as status lines. Completion can arrive without a preview, including when there is no backlog.
- These are server replay signals on stderr. Webhooks use a separate background queue, so completion does not mean queued HTTP deliveries have finished. Storage failures or webhook drops can also make delivery counts differ from the announced counts. Do not use these signals to classify individual webhook messages as replayed or live. Webhook payloads keep their existing shape.
- With `--events`, typing and presence are reported too, under the JIDs the store uses for chats (a LID is mapped to the phone number when the mapping is known). Neither keeps an idle `--once` sync alive, and neither is printed without `--events`.
  - `chat_presence` has `chat_jid`, `sender_jid`, `state` (`composing` or `paused`) and `media` (`audio` while a voice note is being recorded, otherwise empty). WhatsApp sends these only while sync shows as available (`--presence-mode normal`).
  - `presence` has `jid`, `online` and, when WhatsApp shares it, `last_seen` (RFC 3339, UTC). It arrives only for contacts watched with [`presence subscribe`](presence.md), which the running sync keeps watching across reconnects (it asks again after each one); a `--presence-mode quiet` sync refuses the subscription.

On Windows, delegation uses a named pipe restricted to the current Windows user. It does not read, change, or remove legacy `.send.sock` files, including ones left inaccessible by older versions. Upgrade and restart the sync process and CLI together; both must use the new transport. On macOS and Linux the existing private Unix socket is unchanged.

## Webhook payloads

Webhook payloads remain flat JSON objects. Receipt and chat-presence payloads carry
an `EventType` discriminator. Message payloads deliberately omit it so existing
consumers retain the established object shape; a missing `EventType` means
`message`. Every JID field uses the same identity namespace as the local store:
known LIDs are resolved to phone JIDs, while unknown LIDs remain unchanged. Every
`Timestamp` is UTC (RFC 3339, `Z`), independent of the host's zone, matching the
store and the CLI's JSON output.

Messages use the stored live message payload documented above:

```json
{"Chat":"15551234567@s.whatsapp.net","ID":"3EB0…","SenderJID":"15551234567@s.whatsapp.net","Timestamp":"2026-07-25T10:00:00Z","FromMe":false,"Text":"hi","ChatName":"Alice"}
```

Media messages include a `Media` object containing only `Type`, `Caption`, `Filename`, `MimeType`, and `FileLength`; messages without media retain `Media: null`. Attachment retrieval fields (`MediaKey`, `DirectPath`, `FileSHA256`, and `FileEncSHA256`) are not exported. Older releases exposed these fields unintentionally: consumers that downloaded from them should use `--download-media` or `media download` instead. Local download and retry data remains available in the store. Review retained webhook logs and queues from older releases for attachment keys.

`EventType: "receipt"` reports delivery and read state for messages you sent. Only
`delivered`, `read`, and `played` cross the webhook; the protocol bookkeeping types
(`sender`, `retry`, `read-self`, `played-self`, `inactive`, `server-error`, `peer_msg`,
`hist_sync`) are dropped at the source so they cannot crowd out real messages. The
`delivered` type is spelled out explicitly, even though WhatsApp sends it as an empty
string on the wire. `MessageIDs` keeps WhatsApp's batching (one POST per receipt, not per message,
minus any blank IDs), and in groups `Sender` is the participant the receipt came
from:

```json
{"EventType":"receipt","Chat":"120363000000000000@g.us","Sender":"15551234567@s.whatsapp.net","MessageIDs":["3EB0…"],"Timestamp":"2026-07-25T10:00:01Z","Type":"delivered","IsFromMe":false}
```

`EventType: "chat_presence"` reports per-chat typing state. `Media` is `audio` while the
contact records a voice message and empty otherwise. Global presence (`online` / last
seen) is deliberately not forwarded:

```json
{"EventType":"chat_presence","Chat":"15551234567@s.whatsapp.net","Sender":"15551234567@s.whatsapp.net","State":"composing","Media":""}
```

## Examples

```bash
wacli sync --once
wacli sync --follow --max-reconnect 10m
wacli sync --follow --stale-threshold 2m
wacli sync --follow --presence-mode quiet
wacli sync --follow --send-spacing 500ms-5s
wacli sync --follow --max-messages 250000 --max-db-size 2GB
wacli sync --once --refresh-contacts --refresh-groups --refresh-channels
wacli sync --follow --download-media
wacli sync --once --events 2>events.ndjson
wacli sync --follow --stale-threshold 2m --events 2>events.ndjson
wacli sync --follow --webhook https://example.com/wacli --webhook-secret-file /run/secrets/wacli-webhook
wacli sync --follow --webhook https://example.com/wacli --webhook-events message,receipt,chat_presence
```

## On-demand transport health

`wacli --read-only --json sync health` asks the running `sync --follow` process
for one authenticated server round trip using its existing connection. It never
opens a second session or the app database. It bypasses the send queue and does
not consume a paced send slot. The command fails if no responsive daemon exists.

The complete request has a five-second maximum, or the shorter global
`--timeout`. Success returns `version: 1`, the request's random `nonce`, a
nonzero `connection_generation`, and `scope: "transport"`. A reply with a missing
or mismatched field is rejected. Each request performs a fresh IQ query without
retrying across a connection change; results are neither persisted nor cached.
Disconnect, logout, replacement, shutdown, timeout, and IQ error all fail the
probe. Only one probe may be outstanding; a concurrent probe fails immediately.
If SDK work outlives its caller deadline, it retains that slot until it finishes.
Upgrade and restart an older sync process to enable it.

This checks transport liveness at that instant, not archive completeness,
backlog drainage, or whether every message has been committed. It sends no chat
message, read receipt, or presence update and does not change send spacing.
