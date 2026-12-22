---
title: Quickstart
description: "Link a WhatsApp account, search the local archive and send a message."
---

# Quickstart

## Install and pair

This example creates a [named account](accounts.md) called `personal` and selects it explicitly in each command. If you already have a paired account, skip creation and replace `personal` with its name throughout. Check `wacli accounts list` for configured names and paths.

```bash
brew install openclaw/tap/wacli
wacli --version
wacli accounts add personal
```

On your phone, open WhatsApp → **Linked devices** → **Link a device** and scan the QR code. Keep the terminal open while the initial sync runs. It exits after an idle period.

If the QR code is hard to scan, use [phone-number pairing](auth.md). Keep QR payloads and pairing codes private. Unlinking the device or running `wacli --account personal auth logout` ends the session.

For a release archive or a source build, see [Install](install.md).

## Keep the archive current

```bash
wacli --account personal auth status
wacli --account personal sync --follow
```

Leave this process running and use a second terminal for the commands below. If you set `WACLI_CONFIG`, use the same config path in both terminals.

For a single catch-up, use `wacli --account personal sync --once`. Standalone sends also save queued messages they receive, so a separate catch-up before sending is optional. See [Sync](sync.md) for download options and storage limits.

## Search and read

```bash
wacli --account personal messages search "meeting"
wacli --account personal messages search "meeting" --has-media
wacli --account personal --full messages list --chat 15550101010@s.whatsapp.net
wacli --account personal messages show --chat 15550101010@s.whatsapp.net --id MESSAGE_ID
```

Replace the chat identifier with one from `wacli --account personal chats list` and `MESSAGE_ID` with an ID from the list. Use `--json` for scripts. [Messages](messages.md) covers filters, context and pagination.

## Send a message

Check the sender in the second terminal. Verify that the linked identity belongs to the account you intend to send from.

```bash
wacli --account personal --read-only auth status
```

Replace the example number with the recipient's international number. These commands send immediately.

```bash
wacli --account personal send text --to 15550101010 --message "hello"
wacli --account personal send file --to 15550101010 --file ./pic.jpg --caption "hi"
```

See [Send](send.md) for names, quoted replies, voice notes, stickers and reactions.

## Check the connection and history

```bash
wacli --account personal --read-only doctor
wacli --account personal --read-only --json sync health
wacli --account personal history coverage --include-blocked
wacli --account personal history fill --dry-run --limit 20
```

[Doctor](doctor.md) reports local state. `sync health` asks the running follow process to confirm a round trip to WhatsApp. A successful probe says nothing about missing history. [History](history.md) explains how to request older messages from the phone and when to stop the follow process first.
