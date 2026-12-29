# Changelog

## Unreleased

- Use less memory when ranking many matching recipients for `--to`, while keeping the same `--pick` order.
- Skip redundant profile lookups that triggered `429: rate-overlimit` warnings when sending to a known phone/LID pair. Phone registration and device discovery still run. Restart `sync --follow` after updating. Thanks @nicolasbiondic (#713).
- `sync --follow` comes back online within about a minute when a reconnect fails unnoticed. Before, it could stay offline until you restarted it. If WhatsApp refuses the login, it retries less and less often, up to once an hour, and waits for a restart when retrying can't help (405, 409 or a ban with no end). `--max-reconnect` now limits the whole outage, refused logins included. Thanks @nicolasbiondic (#718).

## 0.31.0 - 2026-12-23

**Highlights:** Messages others schedule now appear at the set time instead of staying empty, even after a restart. Security fixes tighten Windows store permissions and escape control characters in text output.

**After updating, restart `sync --follow`** so your commands and sync use the same version.

- Sync shows scheduled messages when WhatsApp releases them. It skips canceled, replaced and duplicate messages. **Messages already empty in your archive fill in only if WhatsApp delivers them again.** Thanks @davegri (#695).
- With `--lock-wait`, supported commands go straight to a running `sync --follow`. Previously, `--lock-wait 60s` could add a minute per message. Commands still wait for short writes to finish. Thanks @brandon-julio-t (#701, #702).
- Use `messages delete --for-me` while sync is running. Stop sync first if you also want to remove downloaded files with `--delete-media`. Thanks @greenido (#699).
- Use `send text --reply-to-chat` with `--reply-to` to reply privately to a group message’s author. The quote includes the group and requires the author’s saved linked ID. Tests used a fake client. We haven’t verified how the quote looks on a phone. Thanks @GodsBoy (#696).
- Events and invitations keep their UTC times, places and join links in search, quotes and webhooks. Thanks @davegri (#694).
- Media downloads and message deletes now send replies to Unix socket clients that close only the write side of the connection. Thanks @brandon-julio-t (#704, #705).
- On Windows, opening a store for writing restricts access to the current account, including at custom store locations (#697).
- Text output shows control characters as codes in List names, member labels, edit history, recipient choices and cleanup previews. Labels stay on one line (#698).

## 0.30.2 - 2026-12-22

**Highlights:** Fixed a data-loss bug. Since v0.7.0, `chats cleanup --jid "" --confirm` deleted every eligible local chat and its messages. An empty `--store` (since v0.7.0) or `--account` (since v0.8.0) sent cleanup to the default archive (#691, #692).

Update scripts to omit an option instead of passing an empty value when you want the default. For single-chat cleanup, stop the script if the JID is missing. Omitting `--jid` still selects all eligible chats.

- CLI: reject blank arguments and show help before running commands. A blank `--jid` could permanently delete every eligible local chat and its messages during single-chat cleanup, and blank `--account` or `--store` could target the wrong archive. Export help leaves files untouched. Negative coordinates and text such as `--message "- milk"` still work with a space.
- Messages: show stored buttons, search their labels and URLs, and read location coordinates in `messages show` and JSON. Sync warns about partial business messages and no longer treats unsupported native-flow buttons as quick replies. Thanks @dimstunt (#680).

  Message exports can now include precise coordinates and private links. Check them before sharing. Restart pagination after the search index updates (#689).

- Accounts: use the maintained YAML parser without changing the account file format (#688).
- Docs: give wacli its own logo, show a real search in the README and on wacli.sh, and add a link preview image that apps can display. Maintainer notes no longer appear on published pages.

## 0.30.1 - 2026-12-22

**Highlights:** upgraded stores no longer schedule a full replay on every sync start just because archive settings are missing. This fixes the repeated replay listed as a known issue in 0.29.0 and 0.30.0 (#501).

- Sync: recover missing **Keep chats archived** settings without forcing a full replay on upgrade. A fully stored snapshot stops repeat requests, and later phone unarchives still apply. Thanks @nicolasbiondic (#501, #502).

  Back up your archive before upgrading. A full replay already queued by an older version can still run and discard saved app state if verification fails.

  If a write keeps failing, recovery stays pending and sync tries again later. Stock whatsmeow ignores snapshots at or below the saved version, so recovery may need a newer snapshot. We tested with a synthetic server. A live phone response with stock whatsmeow remains unverified.

## 0.30.0 - 2026-12-22

**Highlights:** one-shot commands such as `wacli send` now save messages that queued up while you were offline before confirming delivery. Group admins can delete other members’ messages, and you can delete or revoke messages while sync runs (#683).

- Sync: save queued messages during standalone sends and other connections before confirming delivery, and keep failed writes available for replay. Thanks @T-William and @anatoliykant (#540, #580).

  A rare gap remains in whatsmeow. If the connection drops after decryption but before wacli saves a message, WhatsApp may switch the sender from a phone number to a private ID before redelivery. In that case, whatsmeow can confirm the message without passing it back to wacli. Upgrading cannot recover messages lost before this version. History import can only help if WhatsApp supplies another readable copy. We tested this change against a synthetic server without connecting to live WhatsApp.

- Messages: let group admins delete another member’s message for everyone with the stored sender or a group-only `--sender`. Thanks @samuba (#519).
- Sync: delegate `messages delete` and `messages revoke` for stored messages to a running follow process, checking the target again before sending. Thanks @samuba and @rpavlovs (#520, #544).
- Chats: match the phone’s message keys for read and unread updates on your own messages and incoming LID group messages. Thanks @PedroPCardoso (#504).
- Sync: keep incoming edits and revokes in the original conversation under the correct sender. Thanks @Lawliiet and @brandon-julio-t (#523, #558).
- Sync: skip empty message rows for known housekeeping traffic and save group member label changes during live sync and history import. Thanks @3li7alaki and @brandon-julio-t (#546).
- Development: use the tiny AWS Crabbox class and automatic root disk sizing for routine checks.
- Known issues: back up your archive before upgrading. Recovery of the **Keep chats archived** setting can repeat on every sync start, and a failed full replay can discard saved app state (#501).

## 0.29.0 - 2026-12-21

**Highlights:** pin messages in chats and groups, change captions when forwarding media, and see which recipients read your messages. Go 1.27.5 fixes four security vulnerabilities that affect wacli.

- Messages: pin and unpin stored messages in direct and group chats, including through a running sync. Thanks @brandon-julio-t (#658, #659).
- Messages: replace or remove captions when forwarding images, video, GIFs and documents. Thanks @carlosrve (#655).
- Messages: show each recipient’s delivery and read state on outgoing messages. Thanks @brandon-julio-t (#632, #633).
- Sync: read webhook signing secrets from a private file with `--webhook-secret-file`. Thanks @ammichael (#614).
- Groups: delegate live `groups info` lookups to a running sync without blocking the send queue or overwriting newer roster updates. Thanks @carlosrve (#657).
- Auth: clear confirmed revoked sessions offline without losing the archive, reject revoked authentication results, and stop rejected phone-code waits and identify phone pairing timeouts. Thanks @bpdhuyve and @Alfredao (#617, #636).
- Send: resolve direct-chat reaction ownership from local history in direct and delegated sends; warn when the target is absent. Thanks @brandon-julio-t (#618, #619).
- Sync: read encrypted community replies when the original message secret is available and diagnose missing or unreadable replies. Thanks @espetro (#653).
- Messages: link HD image and video uploads to the standard copy in local results and webhooks. Thanks @greenido (#613).
- Send: preserve the quoted message and sender locally for sticker replies. Thanks @ViaxCo (#650).
- Sync: retain shared group history bundles for download and label the accompanying notice. Thanks @brandon-julio-t (#651, #652).
- Sync: show the history type, chunk and progress when reported by the phone. Thanks @nicolasbiondic and @leorsw (#640, #611).
- Sync: keep unreadable-message diagnostics on history import without extending their retention on replay. Thanks @brandon-julio-t (#644, #645).
- Dependencies: refresh WhatsApp, networking, SQLite and SQL tooling modules plus pnpm and Node after the 48-hour cooldown; build with Go 1.27.5 while retaining the Go 1.27.0 and Node 24 minimums.
- Docs: link the GNOME Files companion for sending files and folders. Thanks @mjq2027 (#642).

## 0.28.0 - 2026-12-08

**Highlights:** wait offline for new messages, inspect previous edits and observed labels, probe a running sync, and restore Linux compatibility with baseline x86-64 CPUs.

- Messages: add insertion-only offline `messages wait` with durable checkpoints and local-send exclusion recorded before transmission. Thanks @1yakub (#598).
- Sync: add an on-demand, bounded authenticated transport health probe over the running daemon connection. Thanks @dbrans-bot (#531).
- Messages: retain up to 20 previous text/caption versions for offline `messages edits`, with bounded fields and deletion/purge cleanup. Thanks @kk-spartans (#515).
- Messages: retain ordered received mention metadata, distinguish unknown from empty coverage, and clear stale metadata after edits or purge. Thanks @carlosrve (#548).
- Messages: expose bounded, content-free unreadable-message diagnostics with readable-redelivery and purge cleanup. Thanks @dueiriel (#595).
- Groups: retain observed participant member labels with explicit unknown/cleared states, timestamp ordering and participant-scoped output. Thanks @tkothe (#563).
- Lists: expose observed WhatsApp labels and chat/message associations with offline `labels list` and `labels show`, preserving removals and reporting partial coverage. Thanks @betobetico (#394).
- Messages: preserve explicit mentions in edits with `messages edit --mention`, including delegation to a running sync; older sync processes reject mention edits with an upgrade hint. Thanks @brandon-julio-t (#603, #604).
- Accounts: support `WACLI_CONFIG` to relocate the account config independently of store overrides, preserving relative store paths. Thanks @repoles (#426).
- Messages: extract searchable text from rich responses in live and history sync, including Meta AI replies. Thanks @ImLukeF and @greenido (#582, #591).
- Groups: delegate creation and invite-link get/reset through a running sync, preserving caller deadlines and rejecting non-group targets. Thanks @carlosrve and @rautility (#583, #551).
- Profile: delegate picture lookups through a running sync outside the send queue, preserving the original command timeout. Thanks @nicolasbiondic and @agents-nils (#527, #596).
- History: add `backfill --before MSG_ID` to recover gaps preceding a stored message. Thanks @ThomasMarcelin754 (#477).
- Send: add native contact cards from validated vCard input or name/phone fields, including delegation through a running sync. Thanks @BrOrlandi (#579, #578).
- Messages: show quoted authors and media captions while preserving complete quotes in full output and literal audio captions. Thanks @aleixrodriala (#576).
- Send: accept caller-provided voice-note duration and waveform, report missing probes, and reject metadata sends on older sync processes. Thanks @larskluge (#562).
- Groups: add pictures, join-approval and member-add controls, and community group listing/linking. Thanks @muriloprataviera (#479).
- Media: stream direct downloads with bounded memory and allow an explicit download cap up to 2 GiB, including delegated and phone-retry downloads. Thanks @GabrielRiosZ7 (#597).

- Linux: restore baseline x86-64 compatibility in release archives through the shared Ubuntu 24.04 CGO build and pre-publication ISA checks. Thanks @Tosko4 (#581; openclaw/release-workflows#101).

## 0.27.0 - 2026-12-05

**Highlights:** send status broadcasts through a running sync, preserve incoming edits and message order, and keep chat names and link previews intact.

- Send: delegate text and media status broadcasts to a running sync process, preserving styling and captions while keeping the original command timeout (#584).
- Sync: apply a contact's edits to messages in a 1:1 chat instead of dropping them with `encrypted_edit_chat_mismatch`. Thanks @brandon-julio-t (#602, #601).
- Sync: keep outgoing messages from naming chats after this account’s own push name, and preserve stored chat names when metadata is unavailable. Thanks @nicolasbiondic (#574).
- Messages: retain the original timestamp and conversation order when an identical received message is redelivered, while preserving content-freshness checks. Thanks @nicolasbiondic (#573).
- Chats: preserve pinned-first ordering when resolving hidden-user chats to phone-number identities. Thanks @JohanesPeterV (#605).
- Send: read link-preview metadata from the first 1 MiB of large pages instead of discarding the preview. Thanks @DarackNanto (#592).
- Sync: skip unattributed delivery receipts without permanently suppressing successful-sync freshness, and warn once per sync. Thanks @lnv-louis (#593).
- Dependencies: refresh eligible WhatsApp, networking and SQL tooling modules, pnpm, GoReleaser and pinned CI actions after the 48-hour cooldown; retain Go 1.27.0 and Node 24 minimums.
- Dependencies: refresh eligible WhatsApp and SQL tooling modules plus pnpm 12.26.0 after the 48-hour cooldown; skip recovery requests for unavailable view-once and sender-dropped messages, and retain Go 1.27.0 and Node 24 minimums and the patched Go 1.27.4 toolchain.
- Use the shared Crabbox skill for maintainer proof instead of a vendored workflow copy; document installation and preserve repository approval rules.

## 0.26.1 - 2026-11-15

**Highlights:** preserve call history and caller identities through chat reconciliation, and fix Go security vulnerabilities.

- Calls: preserve call history and caller identities when hidden-user chats are reconciled with phone-number chats. Thanks @rsampayo (#571).
- Security: build with Go 1.27.4 to fix GO-2026-6859 while retaining the Go 1.27.0 source minimum. Thanks @artemgetmann (#568).
- Dependencies: refresh eligible WhatsApp, SQLite, Go support and SQL tooling modules, pnpm, Node build tooling, GoReleaser, and the vulnerability scanner after the 48-hour cooldown; retain Go 1.27.0 and Node 24 minimums.

## 0.26.0 - 2026-11-05

**Highlights:** fresh own replies mark chats read, broadcast sync avoids long stalls, business attachments and M4A audio arrive intact, and networking security fixes.

- Chats: mark a chat read through a fresh reply from this account or `wacli send`, preserving later arrivals; history imports, duplicate replies, reactions, edits, calls, and poll votes leave unread state intact. Thanks @nicolasbiondic (#533).
- Sync: name broadcast-list chats from local contacts instead of a group query that WhatsApp never answers, so each broadcast message no longer blocks event handling for 75 seconds and stalls `sync --once`. Thanks @ViaxCo (#550).
- Send: send `.m4a` files as `audio/mp4` instead of the system MIME table's `audio/mp4a-latm`, which WhatsApp clients hide. Thanks @ViaxCo (#549).
- Messages: preserve document, image, and video header attachments from business templates, interactive messages, and button messages during live and history sync, keeping their body text and enabling normal media downloads. Thanks @daghreri (#543).
- Sync: keep valid delivery/read receipts after malformed entries in the same batch, report invalid input separately from storage failures, and keep incomplete syncs from advancing freshness. Thanks @jesusvillota (#537).
- Sync: name the protocol message type in unhandled-payload warnings (`protocolMessage:APP_STATE_SYNC_KEY_SHARE` instead of `protocolMessage`), so a `(message)` placeholder from an internal control can be told apart from a missed mutation. Thanks @3li7alaki (#547, #546).
- Dependencies: fix reachable HTML parsing vulnerabilities with x/net 0.62.0 and refresh eligible WhatsApp, SQL tooling, gRPC, YAML, and pnpm dependencies after the 48-hour cooldown, retaining Go 1.27.0 and Node 24 minimums.
- CI: schedule weekly CodeQL main scans while retaining PR and manual analysis.

## 0.25.1 - 2026-10-26

**Highlights:** reliable slow file and voice uploads, plus complete decoding of wrapped history and video notes.

- Send: extend the `send file` and `send voice` attempt timeout by one second per 64 KiB, so uploads slower than 45 seconds no longer fail with `send timed out after 45s`. Thanks @ViaxCo (#535, #534).

- Messages: read wrapped history payloads, grouped iPhone contact-card fields, and round video notes with their media and reply context. Thanks @emanuma03-alt (#529).

- Dependencies: update the GraphQL parser after the 48-hour cooldown, preserving Go 1.27.0 and Node 24 minimums.

## 0.25.0 - 2026-10-23

**Highlights:** opt-in file uploads up to 2048 MiB, durable poll vote retractions, and reliable uncached media downloads.

- Send: add `send file --max-size-mb` to raise the 100 MiB upload cap per send, up to 2048 MiB, with bounded validation and forwarding to a running `sync` delegate. Thanks @aleixrodriala (#525).
- Polls: retain timestamped vote retractions so older live/history replay, restarts, and phone/LID reconciliation cannot restore withdrawn selections. Thanks @shaun0927 (#516).
- Media: close the read-only cache database before opening a writer so uncached downloads work with WAL sidecars and no running sync. Thanks @stijnhoste (#524).
- Dependencies: refresh SQL parser and Google API/RPC modules after the 48-hour cooldown, retaining Go 1.27.0 and Node 24 minimums.

## 0.24.0 - 2026-10-21

- Send: quote file, voice, and sticker replies with stored text or media content, resolve phone/LID identities, and reject missing or unusable direct-chat quote targets before upload. Thanks @larskluge (#506).
- Send: use bounded high-resolution link-preview thumbnails by default; set `WACLI_LINKPREVIEW_SMALL=1` to restore inline-only thumbnails and the 300 KiB download cap. Thanks @samuba (#510).
- Send: report skipped previews and support explicit, strictly validated `WACLI_LINKPREVIEW_ALLOW_CIDRS` exceptions for trusted networks, preserving default SSRF denial and independent webhook permissions. Thanks @samuba (#509).
- Contacts: add delegated account contact saves and renames with required `--account-wide` consent and separate default-off `--phonebook` permission; mirror applied contact edits in order and retain recovery debt for incomplete batches. Thanks @nicolasbiondic and @muriloprataviera (#505, #500).
- Send: retain sync-compatible quoted display text and canonical reaction history for direct and delegated sends. Thanks @goutamadwant (#507, #503).

## 0.23.0 - 2026-10-20

- Security: build source, CI, Docker, and release artifacts with Go 1.27.3 to fix GO-2026-6809 while retaining the Go 1.27.0 source minimum.

- Windows: use a current-user-only named pipe for sync delegation, avoiding crashes and restart loops caused by inaccessible AF_UNIX socket files (#511).

- Dependencies: refresh WhatsApp protocol handling, utility and parser modules, SQLite WASM tooling, and pnpm 12.14.0 after the 48-hour cooldown, retaining Go 1.27.0 and Node 24 minimums.

- Dependencies: update x/exp after the 48-hour cooldown while retaining the Go 1.27.0 source minimum and Go 1.27.2 build toolchain.
- Sync: unarchive chats on eligible incoming messages when Keep chats archived is off, recover missing preferences on upgrade, and preserve newer unarchives across stale archive replays. Thanks @Luizssauro (#466).

- Known issues: back up your archive before upgrading; upgraded stores can repeat archive-state recovery on every sync start, and a failed full replay can discard saved app state (#501).

## 0.22.0 - 2026-10-16

**Highlights:** bounded message search context and cursor reads, a content-free incremental journal, safer sends and chat recovery, and five networking security fixes.

- Messages: add bounded chronological search context and exact local chat/contact name filters with explicit ambiguity errors.
- Messages: add bounded cursor reads for list, search, and export, with explicit archive invalidation and shared successful-sync freshness.
- Messages: add a content-free incremental journal, bounded drains, retention expiry, and identity reconciliation.
- Dependencies: update Go networking, crypto, terminal, protocol and parser modules, pnpm 12.13.0, and the dead-code checker after the 48-hour cooldown; fix five reachable x/net advisories while retaining Go and Node minimums.
- Chats: add an exact inbound mark-read boundary that preserves newer unread work through receipts, sync echoes, and recovery replay. Thanks @artemgetmann (#488).
- Chats: let `mark-read --receipts` clear local unread metadata when no eligible incoming message is stored, report the zero-receipt result as local-only, and preserve arrivals during the clear. Thanks @nicolasbiondic (#491).
- Media: reuse verified cached downloads and add bounded exact phone recovery through the running sync owner. Thanks @artemgetmann (#482).
- Send: avoid fresh message retries after ambiguous disconnects while retaining safe lookup and presence retries. Thanks @artemgetmann (#483).
- Send: retain native quote IDs and canonical sender identities in immediate text and attachment history, and save attachments under the canonical recipient. Thanks @artemgetmann (#485, #486).
- Messages: preserve exact raw text, captions, and edits, including surrounding whitespace. Thanks @artemgetmann (#484).
- Sync: count the first decoded group payload after a protocol placeholder once and preserve it across empty protocol replays without discarding explicit empty edits. Thanks @artemgetmann (#487).
- Chats: finish an app-state recovery the primary answers after the waiter timed out, persisting the late snapshot and clearing that attempt's replay markers. Thanks @nicolasbiondic (#489).
- Chats: on collections whose full sync is known not to verify, let chat-state writes proceed after an incremental sync instead of a failing full replay and a five-minute wait for the phone; only the pre-write attempt marker is cleared, while older recovery intents and each write's post-send intent are kept until a verified full replay or a primary recovery snapshot covers them. Thanks @nicolasbiondic (#490).
- Release: expose the shared workflow’s nonpublishing dry run for dependency and toolchain verification.

## 0.21.0 - 2026-10-11

**Highlights:** opt-in full-history pairing, live presence events, media retry filters, and Go standard-library security fixes.

- Auth: add opt-in full-history pairing and history day, per-chat, and size limits, with validation before creating named accounts. Thanks @zarmat99 (#442, #461).
- Presence: add contact subscriptions and presence/typing events, with bounded reconnect renewal and sync delegation. Thanks @zarmat99 (#451).
- Messages: retain per-recipient delivery/read receipts and expose counts in message queries, preserving identities through phone/LID reconciliation. Thanks @zarmat99 (#440).
- Media: add `media retry --type` to recover one kind of media, including voice notes with `--type audio`, while applying chat/date filters and row limits to matching messages. Thanks @zarmat99 (#450).
- Contacts: delegate `contacts check` to a running `sync --follow` process so registration lookups no longer fail on the store lock. Thanks @ceifa (#453, #425).
- Builds: use Go 1.27.2 for its standard-library security fixes across development, CI, Docker, and release verification, retaining the Go 1.27.0 source minimum.
- CI: attribute vulnerability findings to the vulnerable module rather than its callers, preserving standard-library failures and separate third-party notices.
- Dependencies: refresh whatsmeow, eligible Go modules, and pnpm 12.10.1 after the 48-hour cooldown; retain Go and Node minimums.
- Dependencies: update pnpm to 12.9.1, the dead-code checker to x/tools 0.51.0, and PostgreSQL and GraphQL tooling parsers after the 48-hour cooldown, preserving Go and Node minimums.
- Docs: explain read-only MCP wrappers, command mapping, store locks, media output, and local health checks. Thanks @wacli-me (#434).
- Release: verify the macOS 15.0 minimum on every Darwin binary slice before signing and publication.

## 0.20.0 - 2026-09-30

**Highlights:** offline phone/LID resolution, confined uploads, authenticated media retries, and chat-state commands alongside sync.

- Contacts: add offline `contacts resolve` for verified phone/LID pairs, with explicit unresolved results and read-only access alongside sync. Thanks @tsavo-at-pieces (#458).
- Send: add opt-in `WACLI_MEDIA_ROOTS` upload confinement, including symlink-aware CLI validation and confined file reads in sync daemons. Thanks @tsavo-at-pieces (#459).
- Media: recover authenticated retry uploads without reusing stale ciphertext hashes, while retaining HMAC, plaintext digest, and size verification. Thanks @danielfadul1-pixel (#462).
- Chats: delegate archive, pin, mute, and their inverses to a running sync without blocking the send queue, while preserving caller deadlines. Thanks @nicolasbiondic (#454).
- History: retry unanswered one-to-one backfill with the chat’s verified alternate phone/LID identity and reuse the identity that responds. Thanks @tsavo-at-pieces (#457, #444).
- Sync: enable bounded primary-device rerequests for eligible decryption failures and report unreadable messages with accurate recovery caveats. Thanks @zarmat99 (#441).
- Sync: recover collections that require explicitly empty app-state keys while preserving ordinary key delivery and one-shot chat-state writes. Thanks @jzmudzinski (#443).
- Sync: apply this account’s ordinary read receipts to local unread state so chats read on the phone are reflected locally with read receipts enabled. Thanks @zarmat99 (#439).
- Sync: reuse group information and participant snapshots instead of requesting them twice per message; invalidate on group changes and reconnects, and retry failed snapshot writes. Thanks @zarmat99 (#447).
- Sync: enforce caller deadlines for queued delegated operations even without send spacing, and warn against retrying ambiguous timeouts. Thanks @tsavo-at-pieces (#456, #446).
- Store: avoid scanning the full search index on open and sorting entire phone/LID histories for limited message reads. Thanks @zarmat99 (#455).
- Tests: compile store tests on Windows and isolate account tests from the real Windows home directory; keep both regressions in the normal gate. Thanks @parth-garg01 (#452, #448, #449).
- Dependencies: update pnpm to 12.8.1 and refresh Google API/RPC protocol modules after the 48-hour cooldown, preserving runtime minimums.
- Dependencies: update gRPC tooling dependencies and pnpm to eligible minor releases while retaining the Go/Node minimums and 48-hour package cooldown.

## 0.19.0 - 2026-09-24

**Highlights:** opt-in read receipts without app-state recovery, accurate unread counts, and stable chat activity order.

- Chats: add opt-in `mark-read --receipts` through an independent network path, with bounded batches, safe unread boundaries, sync delegation, and privacy-aware outcome reporting. Thanks @zarmat99 and @Adi-A (#432, #433).
- Sync: preserve messages beyond replayed read boundaries, keep read counts monotonic, resolve same-second boundaries by message ID, and exclude system events, reactions, and revocations from new unread counts. Thanks @zarmat99 (#435).
- Sync: keep content-free system events out of chat activity order and rebuild matching existing activity timestamps from stored content. Thanks @zarmat99 (#436).

## 0.18.3 - 2026-09-21

**Highlights:** webhooks omit media keys, backfill follows verified phone/LID identities, and sync recovery survives interruptions.

- Security: omit attachment decryption keys and retrieval fields from media webhooks while preserving descriptive metadata and local downloads. (#417 - thanks @hchittanuru3)
- History and contacts: resolve verified phone/LID pairs for backfill requests and contact lookup, preserve alias/tag edits through either identity, and keep opaque LIDs out of phone fields. (#427 - thanks @ugoi)
- History: wait for response persistence before checking backfill progress, preventing an asynchronous reply from stopping a multi-batch backfill early.
- Sync: decrypt encrypted message edits in live/history sync and bind updates to the authenticated sender, chat, and target. (#362, #363 - thanks @goutamadwant)
- Sync: repair LTHash mismatches with a durable full refresh before bounded phone recovery, and replay interrupted recovery at startup. (#367, #382 - thanks @shishiv)
- Messages: index associated-child and group-status-mention content and group-invite captions during live/history sync. (#365 - thanks @natea)
- Auth: retain observed session revocation in auth/doctor diagnostics until confirmed login, and wait for login confirmation before reporting a successful diagnostic connection. (#389 - thanks @0xble)
- CLI: keep libsignal diagnostics off stdout, preserve warnings and errors safely on stderr, and emit them as NDJSON warnings with `--events` without exposing raw cryptographic payloads. (#418, #419 - thanks @shishiv)
- Store: return failure when bulk chat/group cleanup cannot delete selected rows, preserving successful deletions and reporting the underlying errors instead of emitting a successful JSON result.
- Session: close the WhatsApp SQLite container on permanent shutdown and initialization failure, while keeping temporary reconnects usable and draining pending app-state persistence before closing either database.
- Dependencies: refresh WhatsApp protocol handling, Go modules, pnpm, GoReleaser, and Docker images; keep the Go and Node source requirements unchanged.
- Builds: share production/test dead-code checks between local and CI gates, validate documentation links in CI, isolate concurrent Windows lock cross-builds, and allow Go module maintenance while keeping CGO-disabled builds rejected.

## 0.18.2 - 2026-09-11

**Highlights:** mark chats read or unread while continuous sync owns the store.

- Chats: delegate `mark-read` and `mark-unread` through the same-store follow process, preserving read-only checks and command output; restart older daemons after upgrading. (#361, #380 - thanks @shishiv)
- Dependencies: refresh whatsmeow, Go networking and database tooling, vulnerability and dead-code checkers, GoReleaser 2.18.1, and pnpm 12.4.0 while retaining the 48-hour package release-age window.
- Builds: identify source builds as the upcoming 0.18.2 patch.

## 0.18.1 - 2026-09-07

**Highlights:** bounded memory use when generating waveforms for long voice notes.

- Send: cap voice-note waveform decoding at 2 MiB (about 131 seconds), preserve full audio and duration, and omit partial waveforms when ffmpeg fails. (#402 - thanks @SebTardif)

## 0.18.0 - 2026-09-07

**Highlights:** faster, interruptible upgrades, offline group rosters, and explicit opt-in self-chat sends.

- Sync: speed up historical identity repair with indexed lookups and selective search-index updates, and honor cancellation between identities during startup. (#395, #398 - thanks @amitav13)
- Groups: add `groups participants list` for offline roster snapshots with roles and timestamps, and refresh participant snapshots with `sync --refresh-groups`. (#359, #381 - thanks @shishiv)
- Send: add default-off `send text --allow-self` for direct and delegated self-chat attempts, retaining the default rejection and documenting acknowledgement-only delivery and daemon restart requirements. (#396 - thanks @frdteknikelektro)
- Sync: expose server backlog preview and completion lifecycle events without changing webhook payloads; document that they do not classify individual deliveries or indicate a drained webhook queue. (#379 - thanks @hchittanuru3)
- Builds: refresh pnpm to 12.3.4 with its verified integrity pin and identify source builds as the upcoming 0.18.0 minor.
- Release: require the exact version in dated changelog headings before local release preparation. (#397 - thanks @vincentkoc)

## 0.17.2 - 2026-09-05

**Highlights:** more complete searchable message history, bounded backfill retries, and clearer guidance for commands used alongside continuous sync.

- Messages: extract comment bodies and album summaries in live/history sync, preserving comment reply targets and matching quote metadata. (#383 - thanks @shishiv and @Entretoize)
- History: retry an unanswered backfill anchor once with the next local message, report both anchors, and keep retries bounded without deleting history or filtering message IDs. (#371 - thanks @Entretoize)
- Sync: serialize message and receipt webhook timestamps as UTC, preserving their instants while replacing host-local offsets with the documented `Z` form. (#386, #388 - thanks @hchittanuru3)
- Media: explain how `media download --read-only --output PATH` bypasses the store lock held by continuous sync. (#387 - thanks @hchittanuru3)
- Messages: omit synthetic audio captions while preserving supplied text and the `[Audio]` display fallback; re-ingestion can correct legacy captions without migrating untouched rows. (#378 - thanks @hchittanuru3)
- CLI: keep successful JSON commands successful when a pipe reader closes early, including Unix SIGPIPE and Windows closed-pipe errors. (#366 - thanks @SebTardif)
- Groups: warn on stderr when `groups list` truncates matching results, including JSON output, and keep `--events` warnings machine-readable. (#360 - thanks @hchittanuru3)
- Contacts: bound system-contact exports and their helper processes while preserving the existing 10 MiB file-import limit. (#376 - thanks @SebTardif)
- Docs: render nested heading links and table-of-contents labels safely, preserving links and stable heading anchors. (#370 - thanks @vincentkoc)
- WhatsApp compatibility: update socket-context handling, message identity parsing, group deletion handling, and disconnect event processing through whatsmeow updates.
- Builds: use Go 1.27.1 for development, CI, release verification, and Docker while retaining the Go 1.27.0 source minimum; source builds now identify the upcoming 0.17.2 patch.
- Dependencies: refresh Go modules, pnpm 12.3.1, CI actions, GoReleaser, and Docker images, retaining a verified package-manager integrity pin. (#384 - thanks @thedavidweng)

## v0.17.1 - 2026-08-14

### Fixed

- Auth: stop with an actionable error when WhatsApp requires unsupported passkey pairing instead of silently rotating unusable QR codes. (#355 - thanks @Avg8888)
- Sync: normalize resolvable LIDs in message, receipt, and chat-presence webhook payloads to match stored identities. (#352 - thanks @hchittanuru3)
## v0.17.0 - 2026-08-13

**Highlight:** group identities are finally stable — resolvable LIDs are
normalized everywhere they appear, and existing stores are repaired on upgrade.

### Fixed

- Sync: normalize resolvable LIDs in group owners, participants, and quoted senders, including historical store repair. (#348 - thanks @hchittanuru3)

### Added

- Messages: expose persisted edited state consistently in list, search, show, and context JSON output. (#347 - thanks @dvainrub)
- Sync: identify unhandled payload types when content extraction produces a placeholder, with bounded diagnostics during history replay. (#344 - thanks @dvainrub)

### Chore

- Dependencies: update `whatsmeow` for current socket headers, LID history tokens, status queries, and group creation behavior.

## 0.16.0 - 2026-08-02

### Added

- Locations: send native WhatsApp location pins and retain incoming static or live coordinates in local history with full purge, cleanup, and identity-migration lifecycle support. (#338 - thanks @0xlucuma)

### Fixed

- Groups: preserve message-derived chat activity when refreshing group metadata so `chats list` ordering is not replaced by refresh time. (#340 - thanks @goutamadwant)

### Chore

- Dependencies: update `go-sqlite3`, `whatsmeow`, database tooling, gRPC, WebAssembly, telemetry, and supporting Go modules.

## 0.15.2 - 2026-08-02

### Added

- Contacts: add `contacts check <phone> [phone...]` to query live whether numbers are registered on WhatsApp, with JSON output for scripting; per-number `responded` distinguishes a server non-answer from a confirmed "not registered". (#331)

### Fixed

- Send: surface local history failures after a delivered file, voice, or status send as a `store_warning` (stderr warning plus JSON field) instead of silently diverging local history, while keeping the delivered message id so scripts do not retry an already-sent message. (#328 - thanks @SebTardif)
- Send: extend the `store_warning` partial-success contract to every remaining send surface — text, sticker, reactions, polls, poll votes, button/list selections, and message forwarding — including sends delegated to a running `sync --follow` process.

### Docs

- README: align the project overview, install paths, quickstart, and command map with the shared documentation standard.

## 0.15.1 - 2026-08-01

### Added

- Sync: add opt-in `--send-spacing` fixed or randomized pacing for sends delegated to a running follow process. (#318 - thanks @cohnen)
- Sync: add opt-in receipt and chat-presence webhook events while keeping legacy message payloads unchanged. (#315 - thanks @Jaime-data)

### Fixed

- Sync: stop promptly when WhatsApp revokes the linked session, including while a reconnect is already in progress, and print the re-authentication steps. (#325 - thanks @cohnen)
- Send: keep self-chat storage under the canonical phone-number chat and reject text sends to the linked account itself instead of reporting an acknowledgement that may never reach Message Yourself. (#319 - thanks @Lucas-Kim-J)
- Send: resolve quoted direct messages across phone-number and LID chat aliases so replies can find migrated history. (#326 - thanks @0xlucuma)

### Chore

- Dependencies: update `whatsmeow`, terminal support, GraphQL parsing, and supporting Go modules.
- Tooling: update the pinned pnpm version from 10.34.4 to 11.18.0.
- Build: migrate `sqlc` code generator to Go 1.24+ `go tool` directive and bump project toolchain requirement to Go 1.26.5. (#313 - thanks @thedavidweng)
- Build: standardize the Makefile's build, check, snapshot, and verified local-release targets across the crawler repositories.
- Release: publish v0.15.0 under a one-time clean-VM Gatekeeper waiver, with retroactive VM proof still required when hardware returns, and verify preserved drafts against their release commit's Go toolchain.

## 0.15.0 - 2026-07-23

### Highlights

- Send files with an explicit WhatsApp media type, so an MP3 can be delivered as a downloadable document while retaining its audio MIME type. (thanks @DiegoDAF)
- Webhooks now include the locally resolved chat name when it is available. (#312 - thanks @g1e2x87)

### Added

- Send: add `send file --as auto|document|audio|image|video` to choose the WhatsApp media type independently of MIME, including downloadable MP3 documents. (thanks @DiegoDAF)

### Fixed

- Sync: include locally resolved chat names in webhook payloads when available. (#312 - thanks @g1e2x87)

## 0.14.0 - 2026-07-19

### Highlights

- Deleted messages now keep their original payload behind timestamped tombstones, with an explicit confirmation-gated purge command for irreversible erasure.
- Message edits now delegate through a running `sync --follow` process instead of failing while the sync process owns the store lock. (#310 - thanks @Umair444)
- Text replies can again quote stored documents and other supported media. (#307 - thanks @suifatt7799-oss)

### Added

- Messages: add an explicit, confirmation-gated `messages purge` command that irreversibly erases one retained payload while keeping a durable suppression tombstone.

### Changed

- Messages: retain original text, interactive, reply, and media metadata behind timestamped deletion tombstones; keep sync/history imports merge-only so missing rows never imply deletion.
- WhatsApp compatibility: update `whatsmeow` for the latest protocol definitions and its required utility module.

### Fixed

- Store: preserve duplicate local media paths across LID-to-phone-number migration so a later payload purge erases every retained copy.
- Send: delegate `messages edit` through a running `sync --follow` process like other send commands, so edits no longer always fail with `store is locked` while continuous sync owns the store. (#310 - thanks @Umair444)
- Send: allow text replies to quote stored documents and other supported media by rebuilding their saved message content. (#307 - thanks @suifatt7799-oss)

## 0.13.0 - 2026-07-17

### Highlights

- Sync can now stay quiet during long-running mirror sessions so the primary phone keeps normal notification behavior. (#298 - thanks @GodsBoy)
- Text replies now carry complete quoted-message context through direct and delegated sends. (#302 - thanks @odilorg)
- Windows auth and store access now handle drive-letter and UNC paths without invalid SQLite URI errors. (#304 - thanks @goutamadwant)
- Official release artifacts now use a signed, notarized, provenance-bound draft-first pipeline with protected verification and Homebrew handoff.

### Added

- Sync: add opt-in `--presence-mode quiet` to suppress available-presence updates during long-running sync sessions while retaining safe unavailable cleanup. (#298 - thanks @GodsBoy)

### Fixed

- Messages: preserve quoted content, stanza IDs, and participants when replying to stored incoming or outgoing text messages, including through sync IPC delegation. (#302 - thanks @odilorg)
- Windows: normalize drive-letter and UNC paths before constructing SQLite file URIs so auth and read-only store opens no longer fail with invalid URI authority. (#304 - thanks @goutamadwant)
- WhatsApp compatibility: update `whatsmeow` for current protobufs, LID direct-message sends, pairing, and user lookup behavior. (#306)

### Security

- Build: require Go 1.25.12 and gate source plus release binaries with `govulncheck` so reachable GO-2026-5856 standard-library paths are excluded.
- Release: sign all official macOS thin and universal binaries with the exact OpenClaw Foundation Developer ID metadata and designated requirement, hardened runtime, timestamp, and Apple notarization before draft upload; require naturally quarantined clean-VM execution as the standalone CLI Gatekeeper proof.
- Release: bind cross-build provenance and publication freshness to the current protected head, reject wrong linker/runtime versions and lookalike signing authorities, revalidate the exact draft and fresh published release by ID, and verify protected Homebrew handoff, formula stanzas, plus the installed binary's hash, architecture, signing identity, runtime, and notarization constraint.
- Release: move official publication to a local draft-first flow with authenticated cross-build provenance, separate protected-main native verification, a signed annotated exact tag, verified public-release and Homebrew manifests, and credential-free CI builds.

### Changed

- Dependencies: update `go-sqlite3`, the Go networking stack, and `whatsmeow` with its required transitive modules. (#305, #306)
- Tooling: require Node.js 24 or newer and enforce a 48-hour minimum release age for pnpm packages. (thanks @vincentkoc)

## 0.12.0 - 2026-07-06

### Added

- Media: add `media backfill` to download media for already-synced messages that have metadata but no local copy. (thanks @njt)
- Media: add `media retry` to recover CDN-expired media from the primary device. (thanks @njt)

### Security

- Store: replace dynamic schema-inspection SQL with fixed allowlisted queries. (thanks @dovocoder)

### Fixed

- Sync: finish queued media downloads before clean one-shot and bootstrap exits instead of canceling them at idle. (thanks @njt)

## 0.11.2 - 2026-07-02

### Added

### Security

- Store: escape SQLite file URI path delimiters so store names cannot alter connection parameters. (thanks @vincentkoc)
- Docs: escape raw HTML in generated-site link labels and give duplicate headings stable unique IDs. (thanks @vincentkoc)

### Fixed

- WhatsApp compatibility: update `whatsmeow` for current protocol metadata, privacy tokens on more request types, and pairing/connect handling.
- Sync: keep linked-device presence accurate while sync is running and send unavailable presence on shutdown so phones resume push notifications. (#283)
- WhatsApp connectivity: update `whatsmeow` for the current WhatsApp protocol and fix `405 (Client Outdated)` failures. (#280)
- Channels: report local cache persistence failures instead of silently returning incomplete success. (thanks @vincentkoc)
- Cleanup: reject non-positive `chats cleanup --days` values before opening the store. (thanks @vincentkoc)

## 0.11.1 - 2026-06-11

### Added

- Groups: add live admin commands for creating groups, setting descriptions, toggling announce-only and admin-only edits, and approving or rejecting join requests. (#265 - thanks @dovocoder)
- Groups: include resolved phone numbers in pending join request output when LID mappings are available. (#273 - thanks @cielecki)
- Presence: delegate typing and paused indicators through the sync daemon send socket when the store lock is held. (#272 - thanks @kidshaker)
- Profile: add commands to remove the profile picture, set About text, set the profile display name, fetch profile picture metadata, fetch a user's About text, and fetch WhatsApp Business profile details. (#267 - thanks @dovocoder)
- Sync: add opt-in keepalive-failure stale detection for `sync --follow` (`1s` to `<2m20s`), including forced reconnect, a `stale` NDJSON event, a private store `HEARTBEAT`, and `doctor --json` `last_activity_at`. (#278 - thanks @thedavidweng)

### Security

- Media: bound direct WhatsApp media downloads with a response-header timeout while preserving the caller's body download budget. (#271 - thanks @jason-allen-oneal)

### Fixed

- Media: download synced WhatsApp GIF playback videos by treating their stored `gif` label as video-encrypted media. (#274 - thanks @larskluge)
- Sync: reconnect after WhatsApp replaces the linked-device stream instead of leaving `sync --follow` offline. (#266 - thanks @ngutman)
- Sync: clear chat unread state from `ReceiptTypeReadSelf` receipts so linked-device reads still update when `regular_high` app-state sync is unhealthy. (#269 - thanks @p-jackson1)

## 0.11.0 - 2026-05-22

### Added

- Chats: store unread marker state and numeric `unread_count` separately; migrate existing stores away from sentinel unread values while preserving public chat JSON fields. (#255 - thanks @drelum and @dovocoder)
- Messages: add explicit `messages revoke` and `messages forward` commands for stored text and media/document messages. (#259 - thanks @dovocoder)
- Messages: persist quoted message ID and quoted sender JID metadata from WhatsApp reply context. (#260)
- Send: add `send select` to choose stored inbound WhatsApp quick-reply buttons and list rows from scripts. (#258 - thanks @morgs)

### Security

### Fixed

- Sync: store messages sent from other linked devices in the destination chat as outgoing messages.
- Calls: import call-log records from full history syncs and the `regular` app-state collection so old call events can be stored even when the live call signaling was missed. (#256)

### Docs

- Docs: update Homebrew install and release-token references to the OpenClaw Homebrew tap. (#254 - thanks @dovocoder)

## 0.10.0 - 2026-05-20

### Added

- Media: allow `media download --read-only` when `--output` is explicit, so synced media can be fetched without opening the WhatsApp session store or recording download state. (#250 - thanks @mbelinky)

### Security

### Fixed

- Release: publish target-specific macOS/Linux/Windows archives with one combined checksum file and update the OpenClaw Homebrew tap.
- Connect: send an `available` presence after authenticated connect so the server records the linked-device pushname; without it, downstream recipients receive `notify=""` and Cloud API verified-business webhooks silently drop the message at the gateway. (#252 - thanks @ceifa)

## 0.9.2 - 2026-05-17

### Added

- Send: add `wacli send status` for WhatsApp status broadcasts, including text statuses with optional background/font and media statuses with captions. (#247 - thanks @dovocoder)
- Store: persist synced and locally sent status broadcasts separately in `status_messages` instead of mixing them into normal chat messages.

### Security

- CI: pin GitHub Actions and Docker base images to immutable refs and pin GoReleaser to an exact version.
- Send: block automatic link previews from fetching localhost, private, link-local, multicast, and other non-public addresses.
- Sync: validate webhook URLs, redact webhook errors, disable private-network webhook targets by default, and add `--webhook-allow-private` for trusted local endpoints.

### Fixed

- Accounts: serialize account config mutations with a config lock and save through unique temporary files.
- CLI: strip terminal control characters from human/table/error output.
- CLI: open the local store through SQLite read-only mode for `--read-only` commands instead of initializing writer state.
- Media: enforce regular-file and size limits for sends, stickers, voice notes, profile pictures, contacts imports, thumbnails, and unknown-length downloads.
- Messages: make `--delete-media --for-me` remove the stored local media file when present.
- Store: count all chats and groups in `store stats` instead of the first 50 entries.
- Sync: warn when bootstrap contact/group/channel refresh fails instead of silently ignoring it.
- Sync: bound each webhook delivery request so shutdown is not stuck behind a slow endpoint.
- History: unwrap edited WhatsApp messages during history sync and backfill so stored/searchable text shows the edited body instead of `(message)`. (#246 - thanks @hiasinho)
- Polls: use WhatsApp's single-select poll creation field for outbound single-select polls and preserve unmatched poll vote hashes in `poll show --json`. (#248 - thanks @dovocoder)
- Sync: canonicalize `@lid` chat JIDs before enqueuing media downloads so `sync --follow --download-media` finds the correct DB row for live one-to-one messages. (#244 - thanks @Daniel1of1)

## 0.9.1 - 2026-05-15

### Added

- Calls: persist WhatsApp call signaling and call-log metadata, and add `wacli calls list`.

### Fixed

- Accounts: reject invalid account configs before saving and ignore relative `XDG_STATE_HOME` for default state paths.
- CLI: honor canceled store-lock waits before acquiring locks and stop reporting non-contention lock failures as ordinary contention.
- Media: fail before downloading when the output directory exists but is not writable.
- Media: sanitize `#`, control-wrapped blanks, and single-dot path components in generated media paths.
- Store: remove starred-message metadata when deleting chat-local data so cleanup cannot leave stale starred state behind.

## 0.9.0 - 2026-05-15

### Added

- Docker: add a local image with `/data` persistence, bundled `ffmpeg`, and Docker CI smoke coverage.
- Polls: add sending, voting, local result inspection, and sync persistence for WhatsApp polls. (#230 - thanks @Ortes)
- Send: add opt-in `send text --ephemeral` wrapping for disappearing-message chats. (#227 - thanks @AndroidPoet)

### Security

- Store: harden private-file writes and use static SQL for message reaction migrations. (#241 - thanks @cy701)

### Fixed

- Messages: preserve WhatsApp Business buttons and list options in JSON output. (#226 - thanks @ignaciovarela)
- Messages: extract WhatsApp NativeFlow interactive buttons from business messages. (#233 - thanks @ignaciovarela and @mturac)
- Send: canonicalize direct phone-number recipients before sending so WhatsApp accepts regional number rewrites. (#212, #240 - thanks @ceifa)
- Send: warm up recipients before send to reduce privacy-token failures. (#234 - thanks @AndroidPoet)

### Docs

- Docs: document named accounts in the quickstart and surface accounts, channels, store, and integrations pages in the docs navigation. (#235 - thanks @mamarchk)

### Chore

- Store: generate typed SQLite query wrappers with sqlc for stable store reads and writes.

## 0.8.1 - 2026-05-08

### Changed

- Module: migrate the canonical Go module/import path to `github.com/openclaw/wacli`. (#217 - thanks @dinakars777)
- Sync: collapse routine interactive TTY progress into a single updating status line while keeping warnings visible as normal stderr lines.

### Chore

- CI: make the Homebrew tap handoff use `openclaw/wacli` and skip gracefully when the tap token is missing. (#216 - thanks @dinakars777)
- Maintainers: remove the stale personal CODEOWNERS rule after the OpenClaw move. (#218 - thanks @dinakars777)
- Release: update GoReleaser archive config to the current v2 schema so release-config checks stay green.

### Fixed

- CLI: truncate table output by rune so emoji and other non-ASCII text stay valid UTF-8. (#222 - thanks @dinakars777)
- History: apply coverage/actionable filters before `LIMIT` so newer blocked chats do not hide ready chats. (#219 - thanks @dinakars777)
- Messages: extract display/search text from shared WhatsApp contact cards, including vCard phone numbers. (#214)
- Send: route whatsmeow diagnostics to stderr and clarify that `sent: true` means WhatsApp accepted the send request. (#215 - thanks @dinakars777)
- Sync: let explicit `--max-messages=0` override `WACLI_SYNC_MAX_MESSAGES`. (#220 - thanks @dinakars777)

## 0.8.0 - 2026-05-07

### Added

- Accounts: add first-class named WhatsApp accounts with isolated stores, `--account NAME`, and `wacli accounts list/add/use/show/remove`.

### Fixed

- Store: fix migration of legacy databases whose `groups` table existed before group hierarchy columns were introduced.

### Docs

- Docs: add a dedicated accounts page covering YAML config, store selection precedence, and multi-account usage.

## 0.7.0 - 2026-05-06

### Added

- CLI: add `--read-only`/`WACLI_READONLY` to reject commands that write WhatsApp or the local store.
- CLI: add `--lock-wait` to wait for transient store locks before failing write commands.
- CLI: add `--events` to emit machine-readable NDJSON lifecycle events for `auth`, `sync`, and `history backfill`. (#204 — thanks @dinakars777 and @0xatrilla)
- CLI: add `wacli docs` and root help text that point to the hosted docs at `https://wacli.sh`.
- CLI: add `--full` to disable table truncation; piped output now keeps full message IDs. (#13 — thanks @rickhallett)
- CLI: add `presence typing` and `presence paused` commands for WhatsApp composing indicators. (#76 — thanks @redemerco)
- Diagnostics: show linked JID and local store counts in `auth status` and `doctor`. (#149 — thanks @draix)
- Messages: add `messages list --sender`, `--from-me`, `--from-them`, and `--asc` filters. (#153 — thanks @draix)
- Messages: track WhatsApp starred state and add `messages starred` plus `--starred` filters for list/search. (#17 — thanks @dan-dr)
- Messages: track WhatsApp delete-for-me app-state events as local tombstones and add `messages delete --for-me`. (#64 — thanks @vlassance)
- Messages: add `messages edit` and `messages delete` for editing or revoking your own sent messages. (#80 — thanks @frapeti)
- Messages: add `messages search --has-media`, `--type text`, case-insensitive media types, and validation for contradictory filters. (#128 — thanks @ImLukeF and @Mansehej)
- Messages: add JSON export with `messages export --after` and `--before` filters.
- Messages: extract searchable/display text from WhatsApp Business templates, buttons, interactive messages, and list replies. (#79 — thanks @terry-li-hm)
- Contacts: add `contacts import-system` to import macOS Contacts display names as local metadata with alias-first precedence. (#33 — thanks @enki and @octaviofroid)
- Auth: add `auth --qr-format text` to print the raw WhatsApp QR payload for external renderers. (#22 — thanks @teren-papercutlabs)
- Auth: add `auth --phone` for WhatsApp's phone-number pairing flow on headless systems. (#148, #184 — thanks @giovanninibarbosa and @KillerSnails)
- Auth: auto-detect a readable linked-device label and default linked-device platform to desktop. (#100 — thanks @pmatheus)
- Chats: add archive/unarchive, pin/unpin, mute/unmute, and mark-read/mark-unread commands, plus list/show state fields. (#46 — thanks @decodiver22)
- Channels: add WhatsApp Channel list/info/join/leave commands, channel chat caching, and text/file sends to `...@newsletter` JIDs. (#72 — thanks @frapeti)
- Groups: persist WhatsApp Community parent/subgroup metadata from group refresh and info. (#207, #39 — thanks @dinakars777 and @TheMazzle)
- History: add `history coverage` and `history fill --dry-run` to inspect local archive anchors before running best-effort backfill. (#111 — thanks @cropsgg)
- Profile: add `profile set-picture` to update the authenticated account profile picture from JPEG or PNG input. (#198 — thanks @gado-ships-it)
- Sync: add signed live-message webhooks with `--webhook` and `--webhook-secret`. (#203 — thanks @dinakars777 and @Melostack)
- Send: add `send react` to add or clear reactions, with group sender validation. (#151 — thanks @draix)
- Send: add opt-in `send text --message-escapes` for `\n`, `\r`, `\t`, `\\`, and `\"` in `--message`. (#206 — thanks @slaveofcode)
- Send: add `send file --reply-to` for quoted media/document replies. (#68 — thanks @vlassance)
- Send: add repeatable `send text --mention` for WhatsApp user mentions in group messages. (#16 — thanks @nicozefrench and @sheepworrier)
- Send: add automatic link previews for text messages with `--no-preview` opt-out. (#94, #95 — thanks @elgatoflaco)
- Send: add `send sticker` for 512x512 WebP stickers, including animated-sticker metadata. (#205, #27 — thanks @dinakars777 and @fm1randa)
- Send: add `send voice` and `send file --ptt` for OGG/Opus WhatsApp voice notes. (#40, #41 — thanks @ricardopolo and @emre6943)
- Send: accept common phone-number formatting in recipient flags while still storing digits-only WhatsApp JIDs. (#130 — thanks @fahmidme and @ImLukeF)
- Send: resolve `send text/file --to` against local contacts, groups, and chats, with `--pick` for non-interactive disambiguation. (#122 — thanks @AndroidPoet)
- Store: add local-only `store stats`, `store cleanup`, `chats cleanup`, and `groups prune` commands with dry-run previews and confirmation gates. (#210, #211 — thanks @thedavidweng)

### Security

- Auth: reject `?` and `#` in whatsmeow session store paths to avoid SQLite URI parameter injection. (#180 — thanks @shaun0927)
- Media: reject send-file uploads and media downloads larger than 100 MiB before reading or writing the payload. (#63 — thanks @alexander-morris)
- Send: warn when send commands are invoked in rapid succession so automation rate-limit/account-risk is visible. (#53 — thanks @alexander-morris)
- Send: validate phone-number recipients before constructing WhatsApp JIDs. (#144 — thanks @draix)
- Sync: add message-count and database-size caps plus uncapped-sync warnings to avoid unbounded local history growth. (#54 — thanks @alexander-morris)
- Store: restrict index and session SQLite database files to owner-only permissions. (#147 — thanks @draix)

### Fixed

- Auth: retry transient websocket drops before QR or phone pairing completes.
- Auth: propagate QR channel setup errors and surface actionable QR pairing failures. (#100 — thanks @pmatheus)
- Build: fail cgo-disabled CLI builds at compile time instead of shipping a go-sqlite3 stub binary. (#194 — thanks @rajgopalv)
- Chats: resolve mapped historical `@lid` chat rows in `chats list/show` output. (#31, #89 — thanks @bhaskoro-muthohar and @alexph-dev)
- Groups: hide groups after `groups leave`, mark missing joined groups as left during refresh, and show them again if a later refresh reports membership. (#125, #129 — thanks @SeifBenayed and @ImLukeF)
- History: cap on-demand backfill at 500 messages per request and 100 requests per run.
- History: skip automatic initial history-sync blob downloads during on-demand backfill to avoid OOM on constrained Linux/ARM devices. (#84 — thanks @jyothepro)
- Messages: normalize device-specific `@s.whatsapp.net` JIDs before storing chats, contacts, and senders.
- Messages: include mapped `@lid` rows when listing, searching, showing, or contextualizing by phone-number chat JID.
- Messages: read stored sender names back from SQLite and resolve blank historical `@lid` senders at display time.
- Store: migrate historical `@lid` chat and message rows to mapped phone-number JIDs during authenticated startup. (#31, #89 — thanks @bhaskoro-muthohar, @alexph-dev, and @dinakars777)
- Messages: make `messages show` prefer stored display text and include stored media/download details.
- Messages: store structured reaction target IDs and emoji in SQLite. (#67 — thanks @vlassance)
- Messages: store forwarded-message metadata and add `--forwarded` filters for list/search. (#24 — thanks @bnvyas)
- Doctor: report lock owner PID and distinguish paired stores locked by another process. (#105 — thanks @artemgetmann)
- Media: recover panics per download job so one bad payload no longer drains the worker pool. (#179 — thanks @shaun0927)
- Media: allow explicit download outputs in shared directories like `/tmp` without trying to chmod the parent directory.
- Messages: attribute history messages from LID-addressed groups to the top-level participant sender. (#19 — thanks @entropyy0)
- Messages: show display text for replies, reactions, and media in `messages context`. (#183 — thanks @fuleinist)
- Send: strip a leading `+` from phone-number recipients before building WhatsApp JIDs. (#74 — thanks @FrederickStempfle)
- Search: keep FTS5 enabled after reopening existing databases with already-applied migrations. (#185 — thanks @iamhitarth)
- Send: delegate send commands through a running `sync --follow` process instead of failing on the store lock. (#6, #48, #92)
- Send: add `send text --reply-to` for quoted replies, with sender inference for synced group messages. (#154 — thanks @draix)
- Send: store outgoing `send react` messages locally so `messages list/show/search` can see the sent reaction immediately.
- Send: validate image uploads and include image dimensions plus a JPEG thumbnail for better client rendering.
- Send: keep the connection alive briefly after successful sends so retry receipts can repair first-send session gaps. (#89 — thanks @alexph-dev)
- Send: bound send attempts and reconnect once for stale-session/time-out failures instead of hanging indefinitely. (#115 — thanks @0xatrilla)
- Send: include the Opus codec parameter when sending OGG audio so WhatsApp delivers it as audio. (#41 — thanks @emre6943)
- Send: persist retry-message plaintext so linked devices can decrypt retried messages. (#186 — thanks @SimDamDev)
- Store: use the XDG state directory on Linux by default, while keeping existing `~/.wacli` stores working. (#172, #164 — thanks @txhno)
- Sync: guard lazy WhatsApp client initialization against concurrent `OpenWA` calls. (#62 — thanks @thakoreh)
- Sync: request a whatsmeow app-state recovery snapshot when LTHash verification fails. (#47 — thanks @elpargo)
- Sync: decrypt encrypted reactions delivered through history sync before storing them. (#192 — thanks @matrixise)
- Sync: resolve live `@lid` chat and sender JIDs to phone-number JIDs before storing messages. (#196 — thanks @mahidconseil)
- Sync: warn when encrypted reaction messages cannot be decrypted instead of dropping the failure silently. (#192 — thanks @matrixise and @dinakars777)
- CLI: emit command errors as NDJSON `error` events when `--events` is enabled.
- Sync: keep `sync --once` idle timing focused on message/history events so connection chatter cannot hang exit. (#119 — thanks @jyothepro)
- Sync: start `sync --once` idle timing after the `Connected` event. (#171 — thanks @fuleinist)
- Sync: include event type, stack trace, and recovery count when logging recovered event-handler panics. (#181 — thanks @shaun0927)
- Sync: apply bounded backpressure to media download enqueueing instead of spawning unbounded overflow goroutines. (#121 — thanks @jyothepro)
- Windows: split store locking by platform so the lock package compiles on Windows. (#188 — thanks @dinakars777)

### Docs

- README: add a documentation index and complete command quick reference.
- Docs: add an overview plus one page for every top-level CLI subcommand.
- Docs: add companion integration guidance for safe read-only SQLite, JSON, events, and webhook usage. (#71 — thanks @jaredtribe)
- Maintainers: add CODEOWNERS and maintainer contact info.
- Agents: add AGENTS.md for AI agent guidance. (#190 — thanks @adhitShet)

### Chore

- CI: compile-test the Windows lock package to catch platform regressions. (#188 — thanks @dinakars777)
- CLI: route `version` output through Cobra's configured output stream for easier command tests. (#78 — thanks @nikolasdehor)
- Dependencies: update Go modules including `whatsmeow`, `go-sqlite3`, `x/*`, and related runtime libs; refresh the pinned pnpm toolchain.
- Refactor: split WhatsApp message parsing into focused text, media, business, and context helpers.
- Refactor: inject clocks in app/store paths for deterministic tests.
- Version: bump CLI version string to `0.7.0`.

## 0.6.0 - 2026-04-14

### Security

- Search: sanitize FTS5 user queries and escape LIKE wildcards to avoid query-syntax injection.
- Store: reject SQLite URI path injection via `?` and `#`, guard empty table names, and strip null/control chars from sanitized paths.
- Sync: recover panics in event handlers and media workers instead of crashing the process.

### Fixed

- Sync: bound reconnect duration so long-running commands do not hold the store lock forever.
- CLI: force exit on a second SIGINT during long-running commands.

### Added

- Store: add `WACLI_STORE_DIR` to configure the default store directory.

### Chore

- Dependencies: bump `filippo.io/edwards25519`.

## 0.5.0 - 2026-04-12

### Fixed

- WhatsApp connectivity: update `whatsmeow` for the current WhatsApp protocol and fix `405 (Client Outdated)` failures.

### Changed

- Internal architecture: split store and groups command logic into focused modules for cleaner maintenance and safer follow-up changes.
- Dependencies: bump core Go modules including `whatsmeow`, `go-sqlite3`, and `x/*` runtime libs.

### Build

- CI: extract a shared setup action and reuse it across CI and release workflows.
- Release: install arm64 libc headers in release workflow to improve ARM build reliability.

### Docs

- README: update usage/docs for the 0.2.0 release baseline.
- Changelog: sync unreleased notes with all commits since `v0.2.0`.

### Chore

- Version: bump CLI version string to `0.5.0`.

## 0.2.0 - 2026-01-23

### Added

- Messages: store display text for reactions, replies, and media; include in search output.
- Send: `wacli send file --filename` to override display name for uploads. (#7 — thanks @plattenschieber)
- Auth: allow `WACLI_DEVICE_LABEL` and `WACLI_DEVICE_PLATFORM` overrides for linked device identity. (#4 — thanks @zats)

### Fixed

- Build: preserve existing `CGO_CFLAGS` when adding GCC 15+ workaround. (#8 — thanks @ramarivera)
- Messages: keep captions in list/search output.

### Build

- Release: multi-OS GoReleaser configs and workflow for macOS, linux, and windows artifacts.

### Docs

- Install: clarify Homebrew vs local build paths.
- Changelog: introduce project changelog and prep `0.2.0` release notes.

## 0.1.1 - 2025-12-12

### Fixed

- Release: fix workflow for CGO builds.

## 0.1.0 - 2025-12-12

### Added

- Auth: `wacli auth` QR login, bootstrap sync, optional follow, idle-exit, background media download, contacts/groups refresh.
- Sync: non-interactive `wacli sync` once/follow, never shows QR, idle-exit, background media download, optional contacts/groups refresh.
- Messages: list/search/show/context with chat/sender/time/media filters; FTS5 search with LIKE fallback and snippets.
- Send: text and file (image/video/audio/document) with caption and MIME override.
- Media: download by chat/id, resolves output paths, and records downloaded media in the DB.
- History: on-demand backfill per chat with request count, wait, and idle-exit.
- Contacts: search/show; import from WhatsApp store; local alias and tag management.
- Chats: list/show with kind and last message timestamp.
- Groups: list/refresh/info/rename; participants add/remove/promote/demote; invite link get/revoke; join/leave.
- Diagnostics: `wacli doctor` for store path, lock status/info, auth/connection check, and FTS status.
- CLI UX: human-readable output by default with `--json`, global `--store`/`--timeout`, plus `wacli version`.
- Storage: default `~/.wacli`, lock file for single-instance safety, SQLite DB with FTS5, WhatsApp session store, and media directory.
