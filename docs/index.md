---
title: Overview
permalink: /
description: "Pair wacli as a linked device, keep a searchable copy of your messages on your own machine, and send from the command line or a script."
---

`wacli` links to WhatsApp through [whatsmeow](https://github.com/tulir/whatsmeow). Run `wacli auth` to pair, then `wacli sync --follow` to keep a local SQLite archive up to date. You can [search messages](messages.md) offline, [send files](send.md) and [manage chats](chats.md) from the terminal.

## Find a guide

- **Trying it.** Read [Install](install.md), then [Quickstart](quickstart.md).
- **Using multiple WhatsApp accounts.** Read [Accounts](accounts.md) for named account stores and `--account`.
- **Searching old chats.** Read [Sync](sync.md) for the sync model and [History](history.md) for coverage planning and on-demand backfill.
- **Managing chat state.** Read [Chats](chats.md) for archive, pin, mute, delete, and read/unread commands.
- **Managing local storage.** Read [Store](store.md) for stats, dry-run cleanup, and local-only pruning.
- **Sending from scripts.** Read [Send](send.md) for recipient resolution, channels, status broadcasts, replies, mentions, files, and reactions.
- **Saving contacts.** [Contacts](contacts.md) covers local aliases, account-wide saves and optional phonebook writes.
- **Mirroring address-book names.** Read [Contacts import-system](contacts-import-system.md) to import macOS Contacts display names into local wacli metadata.
- **Wiring up an agent.** Pair `--read-only`, `--json`, and `--events` from [Overview](overview.md); read [Doctor](doctor.md) for self-checks.
- **Building companion tools.** Read [Companion integrations](integrations.md) for safe read-only SQLite and JSON integration patterns.
- **Looking up a flag.** Open the per-command pages from [Overview](overview.md).

See the [changelog](https://github.com/openclaw/wacli/blob/main/CHANGELOG.md) for changes between releases.

## Out of scope

- Guaranteed full-history export (WhatsApp Web history is best-effort).
- A daemon, MCP server, web UI, or GUI.

## Disclaimer

`wacli` is a third-party tool that uses the WhatsApp Web protocol via `whatsmeow`. It is **not affiliated with WhatsApp or Meta**. Use at your own risk; pairing as a linked device is subject to WhatsApp's terms.

Released under the [MIT license](https://github.com/openclaw/wacli/blob/main/LICENSE).
