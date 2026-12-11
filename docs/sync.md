# sync

Read when: running continuous capture, one-shot sync, contact/group refresh, or background media download.

`wacli sync` requires an existing authenticated store and never displays a QR code. It captures WhatsApp Web events into the local SQLite store.

Startup repairs historical LID identities using indexed message lookups without rebuilding unchanged search content. Interrupting startup stops identity repair between individual identities; the next run resumes any remaining repairs.

Broadcast-list chat names come from the local WhatsApp contact store, then the message's push name, then the list JID. Sync does not query group metadata for broadcast lists.

A message sent by this account never names its chat from its push name, because that is the account's own: chat names come from the contact or group, then the JID, and a name already stored is never replaced by the bare JID. Names stored by earlier versions are not rewritten; a contact or an incoming message renames the chat.

Remote logout stops sync and emits `logged_out`; it retains the existing successful-stop exit status. `auth status` and `doctor` remember the observed revocation until a confirmed login.

## Command

```bash
wacli sync [--once] [--follow] [--idle-exit 30s] [--max-reconnect 5m] [--stale-threshold DURATION] [--presence-mode normal|quiet] [--send-spacing DURATION|MIN-MAX] [--max-messages N] [--max-db-size SIZE] [--download-media] [--refresh-contacts] [--refresh-groups] [--refresh-channels] [--events] [--webhook URL] [--webhook-secret SECRET] [--webhook-events LIST]
```

## Modes

- Default behavior follows continuously.
- `--once` exits after sync becomes idle.
- `--idle-exit` controls idle exit timing in once mode.
- `--max-reconnect 0` keeps reconnecting indefinitely.
- If WhatsApp revokes the linked session, sync emits a terminal `logged_out` event, cancels any reconnect already in progress, and exits cleanly. Re-pair with `wacli auth logout` followed by `wacli auth --phone`.
- `--max-messages N` stops before storing more than `N` total messages locally.
- `--max-db-size SIZE` stops when `wacli.db` plus SQLite sidecars reaches `SIZE` (`500MB`, `2GB`, etc.).
- `--download-media` runs a bounded media downloader for sync events. Clean one-shot and bootstrap runs finish queued downloads before exiting; cancellation, errors, and storage-limit exits stop immediately.
- `--send-spacing DURATION|MIN-MAX` paces serialized operations delegated to a running follow process. A single duration such as `2s` sets a fixed minimum gap; a range such as `500ms-5s` chooses a fresh random gap for each operation. It is disabled by default. With or without pacing, the caller's command timeout includes time queued behind earlier operations, pacing, and the operation itself; a request that is still queued when its caller's deadline is reached is refused with an explicit "it was not sent" error and is never dispatched later (#446). If the caller times out waiting for a reply after dispatch, the error says the operation may still have gone through, so check before retrying. Delegated `chats mark-read`, `chats mark-unread`, `contacts check`, `groups create`, and `groups invite link` share this queue and timeout budget; delegated archive, pin, mute, and `contacts save` changes skip the queue and pacing but keep the same timeout budget. Those are app-state writes: the app serializes them with its own app-state coordinator, which also owns their pre-write sync and recovery and can wait minutes on it, so they must not hold the send queue (#454).
- `--refresh-contacts` imports contacts from the session store.
- `--refresh-groups` fetches joined groups live and updates local group metadata and participant snapshots.
- `--refresh-channels` fetches subscribed WhatsApp Channels live and updates local chat rows.
- `--webhook URL` posts successfully stored live message events as JSON on a bounded background worker. The payload includes `ChatName` when a locally resolved chat name is available.
- `--webhook-secret SECRET` signs webhook payloads with `X-Wacli-Signature: sha256=<hmac>`.
- `--webhook-events LIST` selects which event types are posted, as a comma-separated list of `message`, `receipt`, and `chat_presence`. The default is `message`, which preserves the earlier message event shape. A list that omits `message` stops message posts, so `--webhook-events receipt` posts receipts only. `chat_presence` needs `--presence-mode normal` (the default): WhatsApp only sends typing notifications to devices that mark themselves available. See [Webhook payloads](#webhook-payloads).
- Webhook delivery is best-effort: failures, request timeouts, and full-queue drops are logged as warnings and do not stop sync. Retries/backoff are intentionally out of scope for this flag.
- If neither storage cap is configured, sync prints one warning because WhatsApp history can grow the local database substantially.
- `WACLI_SYNC_MAX_MESSAGES` and `WACLI_SYNC_MAX_DB_SIZE` apply the same caps to `auth` bootstrap sync and `sync`.
- After `sync --follow` finishes startup and opens its local delegate transport, these commands for the same store are delegated to it so they do not fail on the store lock:
  - `send text`, `send file`, `send sticker`, `send voice`, `send status`, `send react`, `send location`, `send contact`, `send poll`, and `send select`.
  - `poll vote`, `presence typing`, `presence paused`, and `messages edit`.
  - `chats mark-read`, `chats mark-unread`, `chats archive`, `chats unarchive`, `chats pin`, `chats unpin`, `chats mute`, and `chats unmute`.
  - `contacts check` and `contacts save`.
  - `groups create`, `groups invite link get`, and `groups invite link revoke`.
- Restart `sync --follow` after upgrading to enable newly supported commands such as `send status`; an older process rejects unsupported requests without sending.
- After connecting, sync fetches WhatsApp chat app-state deltas (`regular_high` and `regular_low`) so starred, delete-for-me, mute, archive, pin, and mark-read changes made while `wacli` was offline are caught up instead of relying only on live push notifications.
- Sync also retains WhatsApp's **Keep chats archived** preference and orders automatic unarchives against archive actions. Upgraded stores recover missing preferences and archive timestamps through a full `regular_low` replay or phone recovery snapshot; until those are known, archived chats stay archived.
- Sync imports messages sent from your other linked devices into the destination chat with `from_me=true`, so local history covers both incoming and outgoing conversation sides.
- Sync decrypts encrypted message edits and updates the original local row only when the authenticated sender, chat, and target message match. For incoming one-to-one edits, a sender-relative target key may name this account’s phone JID or LID; the authenticated sender and original message must still match. Malformed, redirected, or unsupported edits are rejected without changing local history or emitting a message webhook.
- If whatsmeow reports an app-state LTHash mismatch, sync attempts one full refresh for that collection before requesting a phone snapshot. Contacts use the same recovery as other app-state writes. Recovery uses a durable intent and ordered local persistence; interrupted work is replayed at the next startup before incremental fetches. Full refresh and phone recovery have independent timeouts, and each collection gets at most one automatic recovery sequence per sync run. Failed recovery retains its intent and emits a warning while normal message/history handling continues.
- Empty app-state key shares are rejected before key storage, and their account-scoped unavailable status is retained in `wacli.db` across client restarts. A later usable key share clears that status. A collection that needs a known empty key uses the bounded full-refresh and phone-snapshot recovery path when it is next fetched or decoded, including one-shot chat-state commands. Ordinary missing keys keep waiting for normal delivery. Recovery succeeds only when usable snapshot keys are available; failure preserves recovery state and prevents the requested chat-state write.
- A phone snapshot request is a peer message to the primary phone (`COMPANION_SYNCD_SNAPSHOT_FATAL_RECOVERY`). It can be followed by a "Syncing with WhatsApp…" / "Sync completed" notification pair on an iPhone (#611). The background request on accounts whose full refresh never verifies is limited to once per collection every 6 hours within a process, so frequent `sync` restarts can repeat it. The global `--no-app-state-recovery-request` flag (or `WACLI_NO_APP_STATE_RECOVERY_REQUEST=1`) stops every such request: the full refresh from the server still runs, and each request that would have been sent emits an `app_state_recovery_skipped` warning with `name`, `reason` (`full_sync_failed`, `background`, or `replay`) and, after a failed full refresh, `error`. The trade-off: a collection that only a phone snapshot can repair stays unrecovered, its recovery intent is kept, and app-state writes that need it (such as `chats archive` or `chats mark-read`) fail with an error naming the option. Off by default.
- Sync stores WhatsApp call signaling and call-log metadata in `call_events`; inspect it with `wacli calls list`.
- Sync stores WhatsApp status broadcasts in `status_messages`, separate from normal chat `messages`.
- Sync stores location pins and live-location shares in `message_locations`, keyed by (`chat_jid`, `msg_id`); the message row keeps `media_type=location` (or `live_location`). Pins synced before this table existed have no coordinates and cannot be backfilled.
- Unreadable messages emit an `undecryptable_message` warning with chat, sender, and message ID. Its `recovery=requested_if_possible` field is conditional: the SDK requests a primary-device copy immediately when ciphertext is absent, or after a short delay on an eligible first decryption failure; repeated failures, cancelled requests, and bot-message secret failures can take different paths. `is_unavailable` also covers missing group sender keys, so it does not identify the exact retry path. The SDK skips recovery requests for unavailable content marked `view_once` or `sender_drop`; recovery does not guarantee a readable copy. Restart an existing `sync --follow` process after upgrading to enable the updated client behavior.
- Unsupported payloads retain a `(message)` row and emit `unhandled_message_payload`. For protocol messages, the warning's `payload` includes the subtype, such as `protocolMessage:APP_STATE_SYNC_KEY_SHARE`; unknown enum values appear as numbers, and a missing subtype remains `protocolMessage`. These diagnostics do not change retention or recover older payloads.
- In an interactive terminal, routine connected/history/progress updates share one updating stderr status line. Warnings and errors still print as separate lines so they remain visible.
- `--stale-threshold DURATION` in follow mode detects keepalive failures. If whatsmeow reports that the last successful keepalive is older than this duration, sync force-closes the connection and reconnects. Healthy quiet sessions are not reconnected just because no chat events arrive. Disabled by default (`0`); accepted values are `1s` up to but not including `2m20s`, which reserves one maximum keepalive probe interval plus response deadline before whatsmeow's own 3-minute auto-reconnect window.
- `--presence-mode normal|quiet` controls global linked-device presence during sync. `normal` is the default and preserves the existing behavior: sync sends available presence after connecting or receiving a push-name update, then sends unavailable presence on cleanup. `quiet` suppresses the available-presence sends while keeping the final unavailable cleanup; use it for personal-number mirrors where keeping primary-phone notifications audible matters. WhatsApp ultimately controls notification routing, so this mode avoids the active linked-device signal but cannot guarantee phone behavior on every platform.
- A `stale` NDJSON event is emitted when the threshold is exceeded, containing `threshold`, `idle_duration`, `error_count`, and `source` fields.
- While `sync --follow` is running, a `HEARTBEAT` file is written to the store directory (at most once per minute) with the last observed follow activity timestamp in RFC 3339 format. External watchdogs or `wacli doctor` can read this as an activity marker; quiet healthy sessions may not update it because successful keepalives are silent, and keepalive health is reported separately through `stale` events.
- `--events` emits one NDJSON lifecycle event per stderr line for machine consumers. Routine human progress/status lines, interrupt prompts, and command errors are emitted as events while events are enabled.
- With `--events`, traffic with the account's own phone is reported with ids and types only (no message content, names or numbers), so a sync notification on the phone can be matched to the `ts` of what this device did just before:
  - `peer_message_sent` for each peer message to the own phone, with `id`, `type`, `peer_request_type` (such as `COMPANION_SYNCD_SNAPSHOT_FATAL_RECOVERY` or `HISTORY_SYNC_ON_DEMAND`), `caller`, `push_priority` and `source` (`wacli`, or `whatsmeow` for requests the SDK sends itself; an app-state key request is named from the SDK's log line and marked `type_inferred`).
  - `protocol_receipt_sent` for `hist_sync` and `peer_msg` receipts, and `retry_receipt_sent_to_own_device` for retry receipts to one of the account's devices.
  - `peer_protocol_message_received` for protocol messages from the account's devices, with `sender_device` (0 is the phone), `type`, `sent_at`, and per type `sync_type`, `chunk_order` and `progress` (history sync notifications, `ON_DEMAND` included), `key_ids` (app-state key shares and requests), or `peer_request_type`, `stanza_id` and `results` (answers to peer requests).
  - `history_sync` also carries `sync_type`, `chunk_order` and `progress`.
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
wacli sync --follow --webhook https://example.com/wacli --webhook-secret "$WACLI_WEBHOOK_SECRET"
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
