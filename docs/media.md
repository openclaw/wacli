# media

Read when: downloading media from a synced message.

`wacli media` downloads media referenced by messages already stored in `wacli.db`.

## Commands

```bash
wacli media download --chat JID --id MSG_ID [--output PATH] [--retry-on-phone] [--max-size-mb N]
wacli media backfill [--chat JID] [--type LIST] [--limit N] [--workers N]
wacli media retry [--chat JID] [--type TYPE] [--before YYYY-MM-DD] [--limit N] [--batch N] [--wait DUR]
```

## download

Downloads media for a single message.

Downloads first reuse a recorded local copy whose plaintext SHA-256 and declared
length match the message. Missing or invalid copies fall back to the server;
failed verification never replaces a good output. Cache hits work without a
writable session or store lock. JSON adds `source`: `cache`, `server` or `phone`.

Add `--retry-on-phone` to recover this exact chat/message after a server download
returns HTTP 403, 404 or 410. A running sync process handles recovery over its
existing local endpoint without pausing sync or blocking the chat-send queue.
Otherwise the command uses its normal locked connection. Old daemons that do
not support media delegation fail explicitly; they are never stopped as fallback.
One phone request waits at most 30 seconds within the command timeout. A phone
that does not respond is `no_response`, not proof of deletion. Recovery still
requires the phone to retain and supply the recording.

Phone recovery is writable and cannot be combined with `--read-only`. Read-only
downloads may reuse a verified cache or fetch directly, but do not request phone
recovery, record output paths or mark conversations read. After an uncertain
recovery response, check the exact local file before requesting recovery again.

### Notes

- The target message must already be synced.
- Media downloads are capped at 100 MiB by default. `media download --max-size-mb N` raises the cap for one download, up to 2048 MiB (WhatsApp's document limit). The cap is checked against the length the message announces before downloading and against the bytes received while downloading: `media too large (N bytes); maximum download size is M bytes`. A cached copy past the cap is treated as a miss. When a running `sync` handles the download, the requested cap travels with the request and is validated again; restart an older `sync` after upgrading, because older versions ignore the new cap and keep 100 MiB. `sync --download-media`, `media backfill` and `media retry` keep the 100 MiB default.
- Downloads stream to disk with constant memory, whatever the file size. The command `--timeout` (default 5m) still bounds the whole download, so raise it for large files on slow links.
- `--output` may be a file path or directory.
- If `--output` is omitted, media is written under the store media directory.
- `--read-only` is supported only with explicit `--output`; it writes the file without opening the WhatsApp session store or recording `local_path` / `downloaded_at`.
- `--read-only` takes **no store lock**, so direct/cache retrieval works during `sync --follow`. Writable cache misses delegate to a compatible running sync process; without a compatible endpoint, the held store lock is reported explicitly. `--lock-wait` does not release a follow session's lock.

### Examples

```bash
wacli media download --chat 1234567890@s.whatsapp.net --id ABC123
wacli media download --chat 1234567890@s.whatsapp.net --id ABC123 --output ./downloads
wacli media download --chat 1234567890@s.whatsapp.net --id ABC123 --output ./photo.jpg
wacli --read-only media download --chat 1234567890@s.whatsapp.net --id ABC123 --output /tmp/photo.jpg
wacli media download --chat 1234567890@s.whatsapp.net --id ABC123 --output /tmp/photo.jpg --retry-on-phone
wacli --timeout 30m media download --chat 1234567890@s.whatsapp.net --id ABC123 --output ./report.pdf --max-size-mb 2048
```

A cache miss closes its read-only database connection before opening the writable
store, including when WAL sidecars remain from a previous connection.

## backfill

Downloads media for every already-synced message that has downloadable metadata
but no local copy yet, over a single connection.

`sync --download-media` only downloads media for messages that *arrive during*
the sync session. Media for messages synced earlier is never fetched by sync;
`media backfill` closes that gap by scanning existing rows.

### Notes

- Files are written under the store media directory (same layout as `download`).
- `--chat` scopes the backfill to a single chat JID.
- `--type` scopes the backfill to a comma-separated list of media kinds:
  `image`, `video`, `gif`, `audio`, `document` or `sticker`. Voice notes are
  stored as `audio`, so `--type audio` fetches them without every photo and
  video. Any other value is rejected. `sync --download-media-types` applies the
  same filter while syncing.
- `--limit` caps how many files to download (0 = all); newest messages first.
  With `--type`, it and the pending total count only the matching media.
- `--workers` sets the number of concurrent downloads (default 4).
- Runs until completion or interruption by default; explicitly set global `--timeout` to cap a run.
- Requires a writable store; not available in `--read-only` mode.
- Reports counts: pending (total matching), attempted, downloaded, skipped, failed.

### Examples

```bash
wacli media backfill                                   # download all pending media
wacli media backfill --limit 50                        # download the 50 newest pending
wacli media backfill --chat 1234567890@s.whatsapp.net  # one chat only
wacli media backfill --type audio                      # voice notes and other audio only
wacli media backfill --json                            # machine-readable counts
```

## retry

Recovers media that expired off WhatsApp's CDN. `media download` and `media
backfill` fetch directly from WhatsApp's servers, which only keep media for a
limited time — older media returns HTTP 403. `media retry` instead asks the
primary device (your phone) to re-upload the media via WhatsApp's media-retry
protocol (the same mechanism WhatsApp Web uses), then downloads it.

Recovery only works while the phone is online and still holds the media. Media
the phone no longer has is marked unavailable only after the stored CDN path is
also confirmed expired, so later runs can skip genuinely unavailable rows.

### Notes

- Requires a writable store and an online phone; not available in `--read-only` mode.
- Run `media backfill` first; retry is intended for media whose direct CDN download failed.
- Successful retry responses download the re-upload without reusing the original ciphertext hash. The original media-key HMAC, plaintext SHA-256, size limit, and declared file length still apply; failed verification leaves the media pending and does not replace a local file.
- Retry receipts are sent in batches (`--batch`, default 32) with a second
  attempt for non-responders; `--wait` (default 30s) bounds each attempt.
- `--chat` scopes to one chat; `--before YYYY-MM-DD` scopes to media older than a date.
- `--type` scopes to one kind of media: `image`, `video`, `gif`, `audio`,
  `document` or `sticker`. Voice notes are stored as `audio`, so
  `--type audio` recovers them without also re-uploading every expired photo
  and video, which usually make up most of the bytes. Any other value is
  rejected.
- `--limit` caps how many messages to retry (0 = all pending); newest first.
  It counts only the messages that match the other filters.
- Runs until completion or interruption by default; explicitly set global `--timeout` to cap a run.
- Reports counts: requested, recovered, not_on_phone (gone), no_response, failed.
- `no_response` means the phone did not answer in time (often transient) — those
  stay pending and can be retried later; only `not_on_phone` is marked gone.

### Examples

```bash
wacli media retry                                    # try to recover all pending media
wacli media retry --chat 1234567890@s.whatsapp.net   # one chat only
wacli media retry --before 2026-01-01                # only media older than a date
wacli media retry --type audio                       # only audio, voice notes included
wacli media retry --limit 50 --wait 45s --json       # bounded run, machine-readable
```
