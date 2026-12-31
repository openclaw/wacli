# send

Read when: sending text, files, stickers, locations, contact cards, polls, status broadcasts, quoted replies, or reactions.

`wacli send` requires authentication, a live connection, and writable mode. Send attempts are bounded and retry once after reconnect for known stale-session/usync timeout failures. `Sent to ...` and JSON `sent: true` mean WhatsApp accepted the send request and returned a message ID; they do not confirm recipient delivery. After a successful send, wacli keeps the connection alive briefly so whatsmeow can handle retry receipts from devices that could not decrypt the first copy. Repeated send commands within 5 seconds print a stderr warning so tight loops make WhatsApp rate-limit/account-risk visible.

A standalone send stores [queued messages](sync.md#queued-messages) as they arrive. You can send without first running `sync --once`. Attachments are saved as metadata only and no message webhooks run.

When `sync --follow` is already running for the same store, send commands delegate the send to that running process instead of opening a second WhatsApp session. This keeps scripts usable while continuous sync owns the store lock.

Generic connection errors do not automatically start a fresh send: a disconnect can happen after a message frame was submitted but before its acknowledgement arrived. The outcome can therefore be uncertain. Inspect history before deciding whether to send again. Known preparation/lookup failures can still retry once; an ordinary message-acknowledgement timeout also does not trigger a fresh outer send. This policy does not establish recipient delivery or guarantee server-side deduplication.

## Commands

```bash
wacli send text --to RECIPIENT --message TEXT [--message-escapes] [--pick N] [--mention USER] [--no-preview] [--allow-self] [--ephemeral] [--ephemeral-duration DURATION] [--reply-to MSG_ID] [--reply-to-sender JID] [--reply-to-chat GROUP_JID] [--post-send-wait 2s]
wacli send file --to RECIPIENT --file PATH [--pick N] [--caption TEXT [--mention USER]] [--filename NAME] [--mime TYPE] [--as auto|document|audio|image|video] [--ptt [--seconds N] [--waveform L1,...,L64]] [--reply-to MSG_ID] [--reply-to-sender JID] [--post-send-wait 2s]
wacli send sticker --to RECIPIENT --file PATH [--pick N] [--reply-to MSG_ID] [--reply-to-sender JID] [--post-send-wait 2s]
wacli send voice --to RECIPIENT --file PATH [--pick N] [--mime TYPE] [--seconds N] [--waveform L1,...,L64] [--reply-to MSG_ID] [--reply-to-sender JID] [--post-send-wait 2s]
wacli send location --to RECIPIENT --latitude LAT --longitude LNG [--name TEXT] [--pick N] [--post-send-wait 2s]
wacli send contact --to RECIPIENT (--name TEXT --phone NUMBER [--phone NUMBER] [--org TEXT] | --vcard FILE|- [--name TEXT]) [--pick N] [--post-send-wait 2s]
wacli send react --to PHONE_OR_JID --id MSG_ID [--reaction TEXT] [--sender JID] [--post-send-wait 2s]
wacli send poll --to RECIPIENT --question TEXT --option TEXT --option TEXT [--multi N] [--ephemeral] [--post-send-wait 2s]
wacli send status [--message TEXT] [--file PATH] [--mime TYPE] [--background-color '#RRGGBB'] [--font N] [--post-send-wait 2s]
wacli send select --to RECIPIENT --id MSG_ID (--label TEXT | --button-id ID | --index N) [--type list_row|quick_reply] [--pick N] [--sender JID] [--post-send-wait 2s]
wacli poll vote --to RECIPIENT --id MSG_ID --option TEXT [--option TEXT] [--sender JID] [--post-send-wait 2s]
wacli poll show --to RECIPIENT --id MSG_ID [--json]
wacli polls list [--chat RECIPIENT] [--limit N] [--json]
```

## Recipients

- `send text`, `send file`, `send sticker`, `send voice`, `send location`, and `send contact` accept a JID, phone number, or synced contact/group/chat name.
- Channel JIDs use `...@newsletter`; `send text` and `send file` can target channels when the authenticated account has posting permission.
- If a name matches multiple recipients, interactive terminals prompt.
- In scripts, use `--pick N` to choose a displayed match.
- wacli checks phone registration on every send. When the registered phone number and linked ID (LID) match the pair already saved in the session, it skips an extra profile lookup that can trigger a `429: rate-overlimit` warning. An explicit LID also skips that lookup when the saved mapping agrees in both directions. New or changed pairs still get the lookup. Device discovery and private reply author checks run separately. Restart `sync --follow` after upgrading.
- Phone numbers may use common formatting such as `+1 (234) 567-8900`.
- `send text` rejects the linked account's own phone-number or LID target by default. Pass `--allow-self` to explicitly attempt the send. WhatsApp may acknowledge these self-DMs without delivering them to Message Yourself, so `sent: true` still does not confirm device delivery. The flag also works when the send is delegated through a running `sync --follow` process.
- Restart `sync --follow` after upgrading before using `--allow-self`: an older daemon retains its self-send rejection, which the CLI reports as an error. Upgrading the CLI does not change an already-running daemon.

## Replies and reactions

- `send text` fetches Open Graph metadata for the first `http://` or `https://` URL and sends it as a WhatsApp link preview. It reads at most the first 1 MiB of HTML, so larger pages can still supply a preview when their metadata appears within that prefix.
- Preview images (`og:image`, up to 5 MB and 16 megapixels; JPEG, PNG, or GIF) are re-encoded as JPEG: a small inline thumbnail is always embedded, and an image at least 300 px wide is also uploaded as a high-resolution link thumbnail (up to 1200 px) so WhatsApp shows the wide banner preview instead of the small square. If the upload fails, the small preview is sent and a warning is printed to stderr by the sending command; for sends delegated to a running `sync --follow`, the warning is returned to the sender, so it never enters the sync process's `--events` stream.
- Set `WACLI_LINKPREVIEW_SMALL=1` to restore inline-only thumbnails and the 300 KiB image download cap. For delegated sends set it in the `sync --follow` environment and restart the daemon.
- Preview metadata fetches time out after 10 seconds and fall back to plain text.
- Pass `--no-preview` to disable link-preview fetching.
- When a preview cannot be fetched, the message is still sent as plain text and a `warning: link preview skipped for URL: reason (message text was still sent without a preview; pass --no-preview to send without fetching one)` line is printed to stderr after the send succeeds. Pass `--no-preview` when a skipped preview is expected. For sends delegated to a running `sync --follow`, the warning is returned to the sending command and printed there, so it never enters the sync process's `--events` stream.
- Preview fetches refuse localhost, private, link-local, and other reserved addresses. Behind a fake-IP DNS proxy (for example Clash/Surge/sing-box TUN mode, which resolves every host into `198.18.0.0/15`), set `WACLI_LINKPREVIEW_ALLOW_CIDRS` to a comma-separated list of CIDRs to exempt, such as `WACLI_LINKPREVIEW_ALLOW_CIDRS=198.18.0.0/15`. It is empty by default. Every entry must be a canonical IPv4 or IPv6 network CIDR (no host bits, empty entries, or IPv4-mapped IPv6 prefixes); an invalid list disables preview fetching and produces a warning. These exceptions permit SSRF into the configured networks from message URLs, redirects, and image URLs. Only allow networks you explicitly trust; broad ranges such as `0.0.0.0/0` remove the IPv4 destination protection. Configure the environment of `sync --follow` for delegated sends and restart it after changing the setting. The exemption applies only to link preview fetches: sync webhooks still refuse those addresses unless `--webhook-allow-private` is set.
- `--ephemeral` sends text with `ContextInfo.Expiration`, matching the disappearing-send path. For groups, wacli uses the live group timer when available; otherwise it falls back to a 7-day default. Set `--ephemeral-duration` to choose an explicit expiration.
- `--message` is literal by default. Pass `--message-escapes` to interpret `\n`, `\r`, `\t`, `\\`, and `\"` before sending.
- Use repeatable `--mention USER` with a phone number or user JID to add WhatsApp mentions to `send text`.
- `send file` takes the same repeatable `--mention USER` to tag people in an image, video or document caption. It needs `--caption`; audio and voice notes have no caption, so they refuse it. Delegated sends use the `file_mentions` request kind. Restart `sync --follow` after upgrading: an older daemon rejects this kind rather than sending the caption without its tags.
- `send text`, `send file`, `send voice`, and `send sticker` build the same quote for `--reply-to`: they reconstruct the stored text or supported media quote content (image, video/GIF, audio, document, or sticker), looking the message up under the chat's phone or LID identity; stored media must have complete sync metadata. Local history retains the quoted ID and sender for sticker replies too.
- A `--reply-to` message that is not in the local store, was deleted, or has content that cannot be quoted is refused before any upload or send. Run `wacli sync` first.
- For unsynced group replies, pass `--reply-to-sender`; the reply then quotes the message ID and sender without its content.
- To reply privately to a group message, send to its author and pass `--reply-to-chat GROUP_JID` with `--reply-to`. The quote carries the stored message and names the group it came from. Only `send text` has this flag.
- A private reply requires a message stored in that group and a recipient matching its saved sender address. A matching linked ID remains valid after a phone number change. For a phone destination, wacli asks WhatsApp to confirm that the number still belongs to the saved linked ID. The quote and delivery both use the verified linked ID. `--reply-to-sender` may repeat the stored author but cannot replace it, and it does not make an unsynced message quotable.
- Sync preserves the original linked ID when WhatsApp supplies it as the group participant. A cached alias alone is insufficient. A private quote requires that ID. An older message containing only a phone number cannot establish who owned the number when the message was sent. Wacli refuses these quotes and any conflicting identity information. You can still send an unquoted message.
- Local history uses an existing phone chat when a fresh lookup confirms it belongs to the linked ID. Otherwise it keeps the requested address. Sync verifies the mapping before moving these replies into a phone chat. A later number change does not move a previously verified phone chat's history. New sends still check the current owner.
- History retains the quoted ID and original linked ID and omits the source group. Wacli keeps the outgoing ID, destination and linked ID after a payload purge so a replay can find the deletion record.
- Delegated private replies use the `text_private_reply` request kind. Restart `sync --follow` after upgrading: an older daemon rejects this kind rather than sending the reply without its group quote.
- `send react` defaults to thumbs-up.
- Pass `--reaction ""` to clear a reaction.
- Sent reactions are stored locally immediately under the canonical phone/LID chat, including reaction target and display text. Sent text replies also retain their quoted display text before the next sync.
- In direct chats, `send react` uses the target message in the local store to distinguish your messages from the other person’s. If the target is absent, it keeps the own-message default and prints a warning; pass `--sender` for an unsynced incoming message.
- For group reactions, pass `--sender` for the original message sender.
- Use `--post-send-wait 0` to disable the retry-receipt grace window for latency-sensitive scripts.
- If any send command (text, file, voice, sticker, location, contact, status, react, poll, poll vote, select, or message forward) delivers a message but recording it in local history fails (disk full, locked store), the command still succeeds with the delivered id and prints a warning to stderr; JSON output carries the failure in `store_warning`, including for sends delegated to a running `sync --follow` process. Do not retry such a send — the recipient already has the message.

## Polls

- `send poll` accepts 2-12 repeatable `--option` values.
- `--multi N` sets how many options a voter may select. The default is `1`.
- Outbound single-select polls use WhatsApp's V3 poll creation field. Multi-select polls use the base poll creation field. Community announcement groups use V2 when live group metadata identifies the target as both announce-only and a community parent.
- Incoming polls and poll votes are stored during sync in the local poll tables.
- `poll vote` validates selected options when the original poll is present in the local store.
- For unsynced group polls, pass `--sender` with the poll author's JID.
- `poll show` prints current aggregates and per-voter selections from the local store. JSON output includes `unknown_hashes` for vote hashes that could not be matched to a stored option. Retracted votes are omitted, while their timestamps remain in the store so older replay cannot restore a withdrawn selection.
- `polls list` shows recently synced or sent polls, optionally filtered with `--chat`.

## Buttons and lists

- `send select` selects a stored inbound WhatsApp quick-reply button or list row.
- Sync the target chat first, then pass the inbound button or list message ID with `--id`.
- Select exactly one option with `--label`, `--button-id`, or `--index`.
- `--label` matches stored display text exactly after trimming whitespace. Ambiguous labels fail before sending.
- `--button-id` matches the stored WhatsApp option ID exactly after trimming whitespace.
- `--index` is 1-indexed and counts selectable controls only. URL buttons, call buttons, and list container buttons are excluded.
- Use `--type list_row` or `--type quick_reply` to narrow the candidate set.
- List rows from older stores are safely inferred as list responses, but older quick replies without `response_type` fail with a sync-again error.
- Synced list rows and plain quick replies send the selected display text as a quoted reply to the original message.
- This intentionally treats selection as a quoted text reply, not as a synthetic phone-tap event.
- Native-flow quick replies are detected but not sent yet; wacli returns an explicit unsupported error instead of guessing the wire format.
- Sent selections are stored locally as `Selected: <display text>` and support JSON output for scripts.

## Status broadcasts

- `send status` posts to WhatsApp's `status@broadcast` target. Text and media statuses delegate to a running `sync --follow` for the same store, sharing its send queue and timeout budget. Restart sync after upgrading so it recognizes status requests.
- `--message` or `--file` is required.
- Text statuses use `--message`; media statuses use `--file` and can use `--message` as the caption.
- Text statuses accept `--background-color` as `#RRGGBB` or `#AARRGGBB`.
- Text statuses accept `--font N` to pass a WhatsApp text status font number.
- Media statuses reuse the normal upload path, including MIME detection and `--mime` overrides.
- Sent and synced statuses are stored in the local `status_messages` table, separate from normal chat `messages`.

## Locations

- `send location` sends a native WhatsApp location pin from decimal degrees.
- `--latitude` and `--longitude` are both required and must be finite; latitude is bounded to -90..90 and longitude to -180..180. Both flags must be passed explicitly, because 0,0 is a real coordinate and cannot be distinguished from an omitted flag.
- `--name` is optional and labels the pin; it is omitted from the message when empty.
- A pin carries no caption, mentions, or quoted reply: `LocationMessage` has no field for them.
- Received and sent pins are stored in the `message_locations` table (`chat_jid`, `msg_id`, `latitude`, `longitude`, `name`, `address`, `is_live`), and the message row records `media_type=location` with the display text `Sent location`. Live location shares are stored the same way with `is_live=1`.
- Coordinates are removed by `messages purge` and by the chat cleanup commands, on the same terms as any other retained message payload. See [store](store.md).
- Locations synced before this table existed have no coordinates and cannot be backfilled.

## Contact cards

- `send contact` sends a native WhatsApp contact card (vCard), which recipients can open to message or save the contact.
- Build the card with `--name` and one or more repeatable `--phone` values, plus an optional `--org`. Phone numbers must be in international format with the country code; they accept the same formatting as `--to` (spaces, dashes, dots, parentheses, one leading `+`) and must have 7-15 digits.
- The built card is vCard 3.0 with `N`, `FN`, optional `ORG`, and one `TEL;type=CELL;waid=<digits>:+<digits>` line per number. The `waid` parameter is what makes WhatsApp show the Message and Add contact buttons.
- Pass `--vcard FILE` (or `--vcard -` to read stdin) to send an existing card as-is, up to 64 KiB. It must hold exactly one card from `BEGIN:VCARD` to `END:VCARD`, and it cannot be combined with `--phone` or `--org`. The name shown on the message comes from `--name` when set, otherwise from the card's `FN` line. Numbers in a raw card get the buttons only if their `TEL` lines carry `waid=`.
- A contact card carries no caption, mentions, or quoted reply.
- Sent cards are stored in local history immediately with the same text sync gives a received card, such as `Contact: Jane Doe (+15550100)`, so they show up in `messages list` and search.

## Files

- Set `WACLI_MEDIA_ROOTS` to a platform path-list of absolute directories (`:` on Unix, `;` on Windows) to confine which local files `send file`, `send voice`, `send sticker` and `send status --file` may upload. The file must resolve, symlinks included, to a path inside one of them; anything else is refused before the store is opened or a running `sync --follow` is asked to send. Unset or empty keeps the default of no restriction. Relative roots and nonempty lists without directories are errors; missing roots are skipped. Set the variable in both the invoking CLI and the `sync --follow` environment: the CLI checks before delegation, and an upgraded daemon enforces its own roots when it opens the upload. Restart sync after configuring this policy. Symlinked roots work; symlinks that escape all configured roots are refused. This is an upload guardrail, not an OS sandbox for a process that can change its own environment or the allowed files.
- File and voice send attempts allow 45 seconds plus one second per 64 KiB of file size for slower uploads. The overall `--timeout` still takes precedence (default 5 minutes); increase it for large files or slow connections.
- File uploads are capped at 100 MiB by default, because the whole file is read into memory before upload. `send file --max-size-mb N` raises the cap for one send, up to 2048 MiB (WhatsApp's document limit). When a running `sync` handles the send, the requested cap travels with the request and is validated again. Restart an older `sync` after upgrading: older versions ignore the new cap and retain the 100 MiB limit. Large files can require substantially more memory than their size during upload. Use `--as document` when sending large files as documents.
- MIME type is detected automatically unless `--mime` is set. Detection maps `.m4a` to `audio/mp4`.
- WhatsApp derives the message bubble (image, video, audio, or document) from the message type, which wacli picks from the MIME by default. Use `--as auto|document|audio|image|video` to force it. For example, `--mime audio/mpeg --as document` delivers an mp3 as a downloadable document instead of an inline audio bubble, matching how the mobile app attaches files. `--as auto` (the default) keeps MIME-based detection. `--ptt` only accepts `--as auto` or `--as audio`.
- `--filename` changes the displayed document name.
- Captions apply to images, videos, and documents.
- Files sent to channels use WhatsApp's unencrypted newsletter media upload path and include the upstream media handle required by `whatsmeow`.
- Quoted file replies and `--ptt` voice-note mode are not supported for channel sends.
- `send sticker` requires 512x512 WebP input. Static stickers are capped at 100 KiB; animated stickers are capped at 500 KiB and are sent with animation metadata.
- `send voice` is a shortcut for `send file --ptt`.
- Voice notes require OGG/Opus audio (`audio/ogg; codecs=opus`).
- A voice note carries its length and a 64-sample waveform. A caller that measured them passes `--seconds N` (whole seconds, at least 1) and `--waveform L1,...,L64` (exactly 64 comma-separated levels, each 0..100); each one given is sent as given and its probe is not run, so a voice note goes out whole on a host without ffmpeg. They apply only to voice notes (`send voice`, `send file --ptt`); a malformed value, or one on any other file, is refused before the store is opened or anything is uploaded, naming the field.
- Delegated sends with explicit metadata use the `voice_metadata` request kind, carrying `seconds` (an integer) and `waveform` (a JSON array of 64 integers). The daemon validates the values again. Restart `sync --follow` after upgrading: an older daemon rejects this kind rather than silently discarding the values. Ordinary voice notes without explicit metadata retain their existing request kinds.
- Each one not given is measured from the file: `ffprobe` sets the duration and `ffmpeg` generates the waveform from decoded PCM audio. When a probe fails, or the tool is not installed, the voice note is sent without that part and a `warning: voice note length not measured: …` or `warning: voice note waveform not measured: …` line is printed to stderr. A delegated send returns it to the sender as `voice_warning`, and the `sync --follow` process reports it too: as a `warning` event with `code` `voice_note_metadata_not_measured` and the same text as `message` when it runs with `--events`, so its stderr stays one JSON object per line, else as that `warning:` line.
- Waveform decoding is capped at 2 MiB (about 131 seconds). Longer voice notes use that initial segment for the waveform; the complete audio file and its full duration are still sent.

## Examples

```bash
wacli send text --to mom --message "landed"
wacli send text --to mom --message "auto delete this" --ephemeral
wacli send text --to mom --message "auto delete this in 7 days" --ephemeral-duration 7d
wacli send text --to "Family" --message "auto delete this" --ephemeral
wacli send text --to mom --message "line1\nline2" --message-escapes
wacli send text --to "Family" --pick 2 --message "on my way"
wacli send text --to "Family" --message "hey @15551234567" --mention +15551234567
wacli send file --to "Family" --file ./photo.jpg --caption "well done @15551234567" --mention +15551234567
wacli send text --to 1234567890 --message "replying" --reply-to ABC123
wacli send text --to 1234567890 --message "replying privately" --reply-to ABC123 --reply-to-chat 123456789@g.us
wacli send file --to 1234567890 --file ./pic.jpg --caption "hi"
wacli send file --to 1234567890 --file /tmp/report --filename report.pdf
wacli send sticker --to 1234567890 --file ./sticker-512.webp
wacli send voice --to 1234567890 --file ./voice.ogg
wacli send voice --to 1234567890 --file ./voice.ogg --seconds 24 --waveform "$LEVELS"
wacli send location --to 1234567890 --latitude 51.4779 --longitude -0.0015 --name "Royal Observatory"
wacli send contact --to 1234567890 --name "Jane Doe" --phone "+1 555 0100" --org "Example Inc"
wacli send contact --to "Family" --vcard ./jane.vcf
wacli send react --to 1234567890 --id ABC123 --reaction "❤️"
wacli send poll --to "Family" --question "Dinner?" --option "Pizza" --option "Sushi" --multi 1
wacli send status --message "available today" --background-color '#1f7a8c' --font 1
wacli send status --file ./photo.jpg --message "new update"
wacli send select --to "Example Bot" --id ABC123 --label "View available lessons" --json
wacli send select --to "Example Bot" --id ABC123 --index 2 --type list_row
wacli poll vote --to "Family" --id ABC123 --option "Pizza"
wacli poll show --to "Family" --id ABC123 --json
wacli polls list --chat "Family" --limit 10
```

Accepted text and attachment sends retain their native quote ID and canonical quote sender in immediate local history. Attachments use the same verified phone/LID chat identity as text; the wire recipient is unchanged. A local history-save failure warns without sending the accepted message again.
