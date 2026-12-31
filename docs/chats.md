# chats

Read when: listing known chats, filtering chat state, archiving/pinning/muting/marking chats, deleting a one-to-one chat from WhatsApp, or pruning stale local chat rows.

`wacli chats` reads chat rows from `wacli.db`. It can use session-backed PN/LID mappings to make historical `@lid` chat rows display as phone-number chats when possible. State commands normally send WhatsApp app-state patches through the authenticated session and update the local index after WhatsApp accepts the change. Explicit receipt mode uses the independent network receipt path described below.

## Commands

```bash
wacli chats list [--query TEXT] [--limit N] [--archived|--no-archived] [--pinned|--no-pinned] [--muted|--no-muted] [--unread|--no-unread]
wacli chats show --jid JID
wacli chats archive --chat CHAT [--pick N]
wacli chats unarchive --chat CHAT [--pick N]
wacli chats pin --chat CHAT [--pick N]
wacli chats unpin --chat CHAT [--pick N]
wacli chats mute --chat CHAT [--duration DURATION] [--pick N]
wacli chats unmute --chat CHAT [--pick N]
wacli chats mark-read --chat CHAT [--pick N] [--through-message-id ID] [--receipts]
wacli chats mark-unread --chat CHAT [--pick N]
wacli chats delete --chat JID --through TIME
wacli chats cleanup [--days N] [--jid JID] [--dry-run] [--confirm]
```

## Notes

- `list` is local and sorted by pinned chats first, then newest known message timestamp.
- During sync, a new incoming content message unarchives its chat when WhatsApp's **Keep chats archived** setting is off. History imports, duplicate messages, edits, reactions, and outgoing messages do not trigger this. The incoming message must be newer than both the archive action and the account setting; within the same timestamp second, a first live delivery after a known action wins, including actions queued behind startup recovery. The message and boundary are stored atomically, and an older archive replay cannot undo the resulting unarchive.
- When an upgrade leaves archive timestamps or **Keep chats archived** missing, sync requests a snapshot from the phone in the background. Missing metadata no longer starts a full replay. [Previously recorded replays](sync.md) can still run and can discard saved app state if verification fails.
- Only after sync stores every change in a complete `regular_low` snapshot does it fill in missing values. An omitted preference stays unknown and archived chats stay archived. For an archived chat with no action timestamp, only messages newer than the stored snapshot can trigger automatic unarchiving. A later phone unarchive still applies even if its timestamp precedes the local snapshot write.
- WhatsApp system events, such as a changed security code or a group notice, arrive as payloads with no content and are stored as `(message)` rows. They do not set that timestamp, so they cannot move a chat up the list; a chat that holds nothing else has no timestamp and sorts last.
- On the next writable open, activity matching the newest locally stored message is recomputed from stored content. Activity newer than every local message is preserved. If an unstored message advertised by history has the exact same second as a local placeholder, the repair uses local content; syncing that message restores its activity.
- `--query` filters by chat name or JID.
- `list --json` and `show --json` include `archived`, `pinned`, `muted_until`, `unread`, and `unread_count`; `unread` is true for counted unread messages and marker-only unread chats, while `unread_count` only counts unread messages.
- `list --unread` matches counted and marker-only unread chats; `list --no-unread` excludes both.
- Replayed read signals reduce the unread count only through the messages they cover; older reads cannot restore already-read messages. Known message IDs distinguish arrivals in the same second, using their local insertion order. Without a known ID boundary, messages at the cutoff second remain unread. Content-free system events, reactions, and revocations do not add to live unread counts.
- A fresh message this account sends (from the phone, another linked device, or `wacli send`) acknowledges the chat through that reply. The unread count only decreases; arrivals beyond the reply remain unread, including later rows in the same second. A manual marker clears only when no readable messages remain beyond that boundary. Reactions, edits, revocations, deletions, poll votes, calls, and content-free protocol rows are not replies. Replaying a stored reply, including a deleted or revoked one, changes nothing. History imports never mark a chat read because of an own message, including newly imported or decoded replies; explicit conversation unread state is still synced. This updates local metadata, not outbound read receipts.
- Read and unread updates omit the participant for your own messages. For incoming group messages, they use the sender’s LID when the group uses LIDs and the mapping is available. Otherwise they keep the stored sender.
- `mark-unread` sets the unread marker without inventing an unread count; `mark-read` clears the marker and count through its captured message boundary; arrivals beyond it remain unread.
- `mark-read --through-message-id ID` fixes that boundary to an exact stored inbound message in the resolved chat, before app-state recovery starts. Missing, outgoing, deleted, revoked, reaction, and content-free placeholder anchors fail before any read update. Newer messages, including later rows in the same second, remain unread. Without this flag, mark-read keeps its existing behavior.
- Reading a chat on the phone clears it here too while `sync` is connected. WhatsApp reports that read as a `read-self` receipt only while read receipts are turned off; with them on it arrives as an ordinary read receipt sent by this account, and both are honoured.
- `show` accepts the stored JID. If a phone JID maps to a historical `@lid` row, it can show that row too.
- State commands use `--chat` and resolve names, phone numbers, groups, and JIDs like send commands. Use `--pick N` for ambiguous matches.
- After a same-store `sync --follow` process finishes startup and opens its local delegate socket, all state commands are delegated to it while it owns the store lock.
- `mark-read` and `mark-unread` run in the follow process's serialized delegate queue. `archive`, `unarchive`, `pin`, `unpin`, `mute`, and `unmute` run outside it, so an app-state sync or recovery before the change cannot hold queued sends; the caller's `--timeout` still bounds the operation.
- Restart an older `sync --follow` process after upgrading before using delegated state commands; older daemons return an unsupported `mark_read` or `chat_state` kind error.
- State commands print a compact success line by default and a stable JSON object with `--json`.
- `mute --duration 0` or omitting `--duration` mutes forever. Use `unmute` to clear it.
- Run `wacli sync` to catch up chat-state changes made on other devices; run `wacli contacts refresh` to improve chat names.
- `cleanup` only deletes local `wacli.db` rows. It does not delete chats or messages from WhatsApp.
- `cleanup --days N` skips chats with no known local activity timestamp; use `--jid` for an explicit local row.
- Use `cleanup --dry-run` before deleting and `--confirm` only for scripts that already reviewed the target list.

## Deleting a chat

`wacli chats delete --chat JID --through TIME` deletes a one-to-one chat from WhatsApp for your account, on every linked device, the way WhatsApp's own **Delete chat** does. It never deletes for the other person, and media already saved on the phone stays.

- `--chat` takes a JID (`@s.whatsapp.net` or `@lid`) or a phone number, never a name: a fuzzy match must not pick the chat a delete reaches. Groups, broadcast lists, status, channels, and bots (`@bot` addresses and legacy bot numbers on `@s.whatsapp.net`, such as Meta AI's) are refused with `not_one_to_one` before the command opens the store or connects.
- `--through` is an RFC 3339 time, such as `2026-10-22T09:30:00Z`. Pass the time of the newest message or edit you have read (`newer_messages` names an edit's time), not the current time: a message that waited for this device and is stored as the command connects can be earlier than now, and would be deleted unread. A time in the future is refused. The delete names the newest stored message at or before it (leaving out reactions, messages deleted for you, and those known only from an edit or deletion, whose own time is unknown) as the chat's last message, so WhatsApp keeps every message after that one. Stored times are whole seconds, so a message in `--through`'s second counts as at or before it. With no stored message at or before it, the delete reaches through `--through` itself.
- The delete names the chat by its `@lid` address, whichever form `--chat` takes: named by phone number, the phone keeps the range's last message. A phone number whose LID neither this store nor WhatsApp gives is refused with `lid_unknown`, and nothing is sent; try again later, or pass the `@lid` address.
- `deleted` means that WhatsApp accepted the delete, not that every device has applied it: a phone can still hold the messages more than ten minutes later.
- It is refused with `newer_messages` when `wacli.db` holds a message that came or was edited later than `--through`, anybody's, your own from the phone included: whoever chose the time has not seen it. Reactions and deleted messages do not count. A `(message)` row does: it can be a message of a kind this version does not know. Nothing is sent. A message still [waiting for this device](sync.md#queued-messages) counts if the command stores it before this check; otherwise the delete goes ahead and WhatsApp keeps that message, as it is later than the range.
- It is refused with `not_found` when `wacli.db` holds no row for the chat under its phone-number or LID form. That says what this store knows, not that WhatsApp has no such chat.
- The local store keeps the chat and its messages, as it does when a chat is deleted on the phone, and sync emits no event for the delete. `chats cleanup --jid JID`, with the JID that `chats list` shows, removes them.
- Through a same-store `sync --follow` process the command is delegated as the `delete_chat` kind and runs outside the send queue, like the other app-state writes. An older sync process rejects it and sends nothing; restart it after upgrading.
- The delete is submitted to WhatsApp once and never repeated on its own. When an error comes after WhatsApp, or the sync process, may have taken it, such as a lost connection or a timeout, the error says `chat delete outcome unknown`: the delete may still have gone through, so check the chat in WhatsApp before retrying. A caller that disconnects from the sync process while its delete is still waiting cancels it.
- With `--json`, success prints wacli's usual envelope on stdout, the result under `data`: `{"success":true,"data":{"ok":true,"action":"delete","code":"deleted","chat":JID,"last_message_id":ID,"deleted_through":TIME},"error":null}`, `last_message_id` left out when no message was named. If WhatsApp accepted the delete but wacli could not update its own app state afterwards, the result also has `store_warning`, and stderr a warning; do not repeat the delete. A refusal fails the command with an error that begins with its code; with `--json` it is the error envelope on stderr, such as `{"success":false,"data":null,"error":"newer_messages: …"}`.
- A program that talks to the delegate socket itself gets the raw delegate response instead, one JSON object with no envelope and no `action`: `{"ok":true,"code":"deleted","chat":JID,"last_message_id":ID,"deleted_through":TIME}` on success (`store_warning` added as above), `{"ok":false,"code":"newer_messages","error":"newer_messages: …"}` on a refusal (`code` is absent when the delete failed for any other reason).

## Read receipts

Read events carrying message IDs are applied as bounded ranges, including live echoes and later recovery replay. If newer readable messages remain, an existing marker-only unread state is preserved even when the event came from another device or a plain mark-read. Events containing only a timestamp keep their existing clearing behavior. Replaying an older range never restores a marker that has already been cleared.

Use `wacli chats mark-read --chat CHAT --receipts` to send receipts for stored unread incoming messages. Plain `mark-read` keeps its existing app-state behavior and does not notify message senders. `mark-unread` remains available through a running sync process.

Add `--through-message-id ID` to send receipts only for the current unread selection at or before that inbound message. The 100-message cap, group sender batching, and read-receipt privacy setting still apply. Repeat with the same ID to finish a capped selection; newer messages remain unread. Both direct execution and delegation honor this cutoff. Older sync processes reject the separate bounded request without falling back to an unbounded read; restart `wacli sync` after upgrading.

Receipt mode does not wait for app-state recovery, so it can run while the primary phone cannot provide an app-state snapshot. It works directly or through a same-store `sync --follow` process. Restart older sync processes after upgrading: the separate receipt request is rejected by an older daemon before it changes the chat.

Each call handles at most 100 messages, starting with the oldest messages in the current unread selection. Repeat the command for larger counts; unsent messages and arrivals during dispatch remain unread. Reactions, outgoing messages, content-free placeholders, and deleted messages are excluded before the limit. Group messages are batched by sender. Missing group sender identities or an unread count larger than a nonempty eligible local history fail before dispatch; sync the missing history first. A marker-only chat uses its latest eligible incoming message.

If no eligible incoming message is stored, receipt mode clears only the local unread count and marker, even when the phone reported an unread count. It sends no receipt or app-state patch and does not acknowledge unseen messages or change the phone's unread state. A newly stored eligible message prevents the local clear. Zero-receipt results include `local_only: true` in JSON; text output says `local state only; no messages acknowledged`. Sync the missing history if you need receipts for those messages.

WhatsApp's read-receipt privacy setting is respected and never changed. JSON output adds `receipts`, the number of dispatched messages. When nonzero it also includes `receipt` and `sender_notified`:

- `receipt: "read-self"`, `sender_notified: false`: explicitly sent only to the account's own devices, including when receipts are disabled.
- `receipt: "unknown"`, `sender_notified: null`: normal receipts were requested, but the transport may apply a newer privacy setting and does not report the emitted type. This is not confirmation that a sender saw blue ticks. Mixed group-batch outcomes are also reported as unknown.

The local read boundary advances after every selected batch has dispatched successfully. If a later batch fails, the error reports how many messages were already dispatched; retrying may resend those receipts. Receipt mode does not send an additional chat-state patch. `--read-only` rejects it because sending receipts changes WhatsApp state.

## Examples

```bash
wacli chats list
wacli chats list --query family --limit 20
wacli chats list --pinned
wacli chats show --jid 1234567890@s.whatsapp.net
wacli chats mute --chat "+1 555 123 4567" --duration 8h
wacli chats mark-read --chat family --pick 1
wacli chats mark-read --chat family --pick 1 --receipts --json
wacli chats mark-read --chat family --pick 1 --through-message-id HANDLED_MESSAGE_ID
wacli chats delete --chat 1234567890@s.whatsapp.net --through 2026-10-22T09:30:00Z --json
wacli chats cleanup --days 365 --dry-run
```

When the primary phone answers an app-state recovery after the command times out, a running process continues waiting for up to 24 hours and persists that snapshot. Closing the process stops that wait; durable recovery intents remain available for a later retry. A collection whose full snapshot fails hash verification retains a durable broken-snapshot flag. Subsequent writes can use an incremental sync only when the SDK has local collection state; older replay debt remains until a verified full sync or primary recovery covers it. This does not guarantee that the local chat index already includes every server-side mutation.

## WhatsApp Lists

Use [`labels list` and `labels show --id ID`](labels.md) to read observed Lists
and explicit chat/message associations offline. Coverage is always partial;
missing associations do not mean the chat is absent from a phone filter.
