<div align="center">
  <picture>
    <source srcset="assets/banner-dark.png" media="(prefers-color-scheme: dark)"/>
    <source srcset="assets/banner-light.png" media="(prefers-color-scheme: light)"/>
    <img src="assets/banner-light.png" alt="Better-WA-CLI"/>
  </picture>

[![version](https://img.shields.io/badge/version-0.3.0-000000?style=flat&colorA=000000&colorB=000000)](FORK.md)
[![based on wacli](https://img.shields.io/badge/based%20on-openclaw%2Fwacli-000000?style=flat&colorA=000000&colorB=000000)](https://github.com/openclaw/wacli)
[![agent skill](https://img.shields.io/badge/agent-skill-000000?style=flat&colorA=000000&colorB=000000)](skills/better-wa-cli/SKILL.md)
[![platform](https://img.shields.io/badge/macOS-000000?style=flat&colorA=000000&colorB=000000&logo=apple)](#install)
[![license](https://img.shields.io/badge/license-MIT-000000?style=flat&colorA=000000&colorB=000000)](LICENSE)

  <p>
    <a href="#install">Install</a> · <a href="skills/better-wa-cli/SKILL.md">Skill</a> · <a href="FORK.md">What the fork changes</a> · <a href="https://github.com/TheVilfer/better-wa-cli/issues">Issues</a> · <a href="README.ru.md">Русский</a> · <a href="README.fr.md">Français</a> · <a href="README.es.md">Español</a>
  </p>
</div>

**Better-WA-CLI is a WhatsApp CLI and agent skill for AI agents** (Claude Code, Codex and any agent
with a shell) that works on your own WhatsApp account: agents read, search and send messages, and
you approve every send.

It is a fork of [`openclaw/wacli`](https://github.com/openclaw/wacli): a linked device on the
WhatsApp Web protocol (through [`whatsmeow`](https://github.com/tulir/whatsmeow)) that mirrors
your chats into a local SQLite store with full-text search. The command is still `wacli`. The
fork adds what an agent needs on top: a write gate with your approval, a browser login the agent
never sees, one JSON contract for results and errors, compact output and `inbox`. Sibling of
[better-tg-cli](https://github.com/TheVilfer/better-tg-cli) for Telegram.

```console
$ wacli inbox --limit 2 --per-chat 1
== Alice (2 unread) 15551234567@s.whatsapp.net
  11-30 18:02  Alice: see you at 7?
== Book club (5 unread) 120363012345678901@g.us
  11-30 17:40  Bob: chapter 3 by friday
$ wacli --read-only --json --compact inbox --limit 1 --per-chat 1 | jq -c '.data.chats[0].messages[0]'
{"chat":"15551234567@s.whatsapp.net","chat_name":"Alice","from":"15551234567@s.whatsapp.net","from_name":"Alice","id":"3EB0A1B2C3D4E5F6","text":"see you at 7?","ts":"2026-11-30T15:02:11Z"}
```

> [!WARNING]
> **Your account, your risk.** This is an unofficial client that logs in as a linked device of your
> phone. WhatsApp's terms do not allow unofficial or automated clients, and it bans numbers that
> look like bots: bulk or repeated sends, messages to strangers, new numbers doing a lot at once.
> Use it the way you would use WhatsApp yourself, keep writes off or on `ask` unless you need
> more, and read [FORK.md](FORK.md#threat-model-honest) before letting an agent write. The authors are not
> responsible for banned numbers.

**Contents:** [Why Better-WA-CLI](#why-better-wa-cli) · [Install](#install) · [Log in](#log-in) · [Usage](#usage) · [Writes](#writes) · [FAQ](#faq) · [Development](#development) · [Privacy](#privacy) · [License](#license)

## Why Better-WA-CLI

Made for agents:

- **You approve every send.** Every command has a class: read, local or outbound. Outbound actions
  (send, react, edit, delete, forward, mark read, group admin, profile, logout, `sync --webhook`)
  follow your saved write mode: `off` refuses them, `ask` shows the exact action,
  recipient and full text in a confirmation window and runs it only on your yes, `on` runs them. Choose the mode on the local setup page and click Save.
- **No guessing who gets the message.** Recipients must be a JID or a phone number in every mode;
  a contact name is refused (with the matching candidates, when it resolves), so "Mom" never goes to the wrong chat.
- **A login the agent never sees.** `wacli onboard` opens a one-time page on 127.0.0.1 where you
  scan the QR code (rendered locally) or type a pairing code, choose how much history to load
  (about 3 months, up to a year, up to 3 years, or all of it), wait for the history sync and pick the write mode. The agent only gets JSON events: never the QR, the code or your messages.
- **One JSON contract.** With `--json` every outcome is one envelope on stdout, success or
  failure, with a stable `error_code`, a `hint` for the next step and `candidates` when a name is
  ambiguous. Exit codes tell usage (2), denied (3), writes off (4) and not linked (5) apart.
- **Token-efficient output.** `--compact` turns every message into a short snake_case object
  (`id`, `chat`, `from`, `from_name`, `ts`, `text`) with sender names from your contacts and empty
  fields left out; `--max-text` trims long texts. `inbox` returns unread chats with their latest
  messages in one call: about 17 KB for 20 chats instead of 46 KB.
- **Reads that change nothing.** Reads come from the local mirror and never mark anything read.
  `--read-only` refuses every write, local or outbound.

### Compared with upstream wacli

|                         | Better-WA-CLI                                    | [openclaw/wacli](https://github.com/openclaw/wacli) |
| ----------------------- | ------------------------------------------------ | --------------------------------------------------- |
| Sending by an agent     | off / ask (confirmation per action) / on         | always allowed unless `--read-only`                 |
| Recipient               | JID or phone number only                         | number, JID or a fuzzy contact/chat name            |
| Login                   | browser page on 127.0.0.1, or `wacli auth`       | QR in the terminal (`wacli auth`)                   |
| JSON errors             | one envelope on stdout, `error_code`, exit codes | JSON on stderr, exit 1                              |
| Message JSON            | full, or `--compact` (~3× smaller)               | full PascalCase records                             |
| Unread overview         | `wacli inbox`                                    | `chats list --unread` + one `messages list` per chat |
| Agent skill             | [`skills/better-wa-cli`](skills/better-wa-cli/SKILL.md) | none                                         |

Everything else (sync, history backfill, search, media, groups, channels, polls, accounts) is
upstream wacli unchanged. The fork follows upstream; see [FORK.md](FORK.md) for how it merges.

## Install

macOS and Linux, arm64 and x64:

```bash
brew install thevilfer/tap/better-wa-cli
```

No Homebrew or sudo: `curl -fsSL https://github.com/TheVilfer/better-wa-cli/releases/latest/download/install.sh | sh` puts `wacli` into `~/.local/bin` after checking its SHA-256
(`BWA_VERSION=0.3.0` pins a version, `BWA_INSTALL_DIR` picks another folder). Then run
`wacli --version`: it should print `better-wa-cli 0.3.0 (wacli 0.26.1)`.

If you had upstream wacli from Homebrew, remove it first (`brew uninstall wacli`): it has no write
gate, and the skill checks that `wacli --version` says `better-wa-cli`. Your existing store in
`~/.wacli` keeps working.

| Where | What you get | Install |
| --- | --- | --- |
| [Homebrew](https://github.com/TheVilfer/homebrew-tap) | the CLI | `brew install thevilfer/tap/better-wa-cli` |
| `install.sh` | the CLI in `~/.local/bin` | `curl -fsSL https://github.com/TheVilfer/better-wa-cli/releases/latest/download/install.sh | sh` |
| [GitHub Releases](https://github.com/TheVilfer/better-wa-cli/releases) | archives and `SHA256SUMS` | download by hand |
| Claude Code plugin | the skill | `/plugin install better-wa-cli --marketplace TheVilfer/better-wa-cli` |
| Codex plugin | the skill | `codex plugin marketplace add TheVilfer/better-wa-cli`, then `codex plugin add better-wa-cli@better-wa-cli` |
| [skills CLI](https://skills.sh) | the skill for Cursor, Gemini CLI, OpenCode and others | `npx skills add TheVilfer/better-wa-cli --skill better-wa-cli` |
| From source | the CLI | see [Development](#development) |

### As an agent skill

The skill ([`skills/better-wa-cli`](skills/better-wa-cli/SKILL.md)) teaches any agent with a shell
to use the CLI safely: check the mirror is fresh, read with `--compact`, never change the write mode
on its own, write only to JIDs, never answer the approval dialog, and avoid ban-prone patterns. The
plugins above carry only the skill: install the CLI too. Working from a checkout, link the skill
instead so it follows `git pull`:

```bash
ln -sfn "$PWD/skills/better-wa-cli" ~/.claude/skills/better-wa-cli   # Claude Code
ln -sfn "$PWD/skills/better-wa-cli" ~/.codex/skills/better-wa-cli    # Codex
```

## Log in

**Through your agent** (easiest): ask it to set up WhatsApp, or run `wacli onboard` yourself. It
opens a page on 127.0.0.1 where you:

1. pick a QR code or a pairing code for your number;
2. on the phone, open WhatsApp → Settings → Linked devices → Link a device, and scan the code or
   enter it;
3. wait for the first history sync;
4. choose the write mode: off, ask each time, or write freely (for an hour, a day, a week or until
   you change it).

The agent only starts the command and waits for `done`. The page answers only on a random secret
path, checks Host and Origin, loads nothing from the internet, and closes when you're done. It
speaks English, Russian, French or Spanish, following the browser's language.

**Through your agent, without a browser:** the agent runs `wacli --events auth --phone <your number>`
and sends you the 8-character pairing code in the chat, or runs `wacli --events auth --qr-format png`
and gives you the path to the QR image. Either one links only this computer, so it is safe to pass
through the chat. **In your own terminal:** `wacli auth` draws the QR code there. After these, set
the mode on the same setup page. An already linked account opens directly at the mode picker.

The session lives in `~/.wacli/session.db` (owner-only file); on macOS your write mode is stored in `~/.wacli/write-mode`. Your phone has to come online at least every ~14 days, or
WhatsApp unlinks the device.

## Usage

```bash
wacli sync --once --presence-mode quiet       # refresh the mirror (~30 s); quiet keeps phone notifications
wacli sync --follow --presence-mode quiet     # or keep it fresh all the time, in a visible terminal tab

wacli inbox --limit 20 --per-chat 5           # unread chats with their latest messages
wacli chats list --query "Nora"               # find a chat and its JID
wacli contacts search "Nora"
wacli messages list --chat 15551234567@s.whatsapp.net --limit 15 --after 2026-11-30
wacli messages search "invoice" --has-media --type document
wacli messages context --chat <jid> --id <msg-id> --before 3 --after 3
wacli media download --chat <jid> --id <msg-id>
wacli history backfill --chat <jid>           # ask the phone for older messages

wacli write-access                            # current mode
wacli send text --to 15551234567@s.whatsapp.net --message 'on my way'
wacli send text --to <jid> --message 'got it' --reply-to <msg-id>
wacli send react --to <jid> --id <msg-id> --reaction '👍'
wacli send file --to <jid> --file ./invoice.pdf
```

For agents, add `--read-only --json --compact --max-text 500` to every read. A failure looks like:

```console
$ wacli --json send text --to Mom --message 'hi'
{"success":false,"data":null,"error":"--to \"Mom\" is a name: pass a JID or a +E164 phone number (find it with `wacli chats list --query` or `wacli contacts search`)","error_code":"ambiguous_recipient","hint":"find the JID with `wacli --read-only --json chats list --query <name>` or `contacts search <name>` and pass it"}
$ echo $?
2
```

| Exit | Meaning | `error_code` |
| ---- | ------- | ------------ |
| 0 | ok | |
| 1 | other error | `not_found`, `store_locked`, `timeout`, `error` |
| 2 | bad command, or the recipient is not a JID | `usage`, `ambiguous_recipient`, `too_long_to_review` |
| 3 | you said no, or there was no dialog to ask | `denied`, `no_human_channel` |
| 4 | writes off, or `--read-only` | `writes_off`, `read_only` |
| 5 | not linked | `not_logged_in`, `logged_out` |

`wacli help <group> <command>` prints every flag. The skill's reference files cover what the flag
list can't explain: [reading](skills/better-wa-cli/reading.md) (JSON shapes, search rules, paging)
and [setup and troubleshooting](skills/better-wa-cli/setup.md). The upstream manual for every
command is in [docs/](docs/overview.md).

## Writes

```bash
wacli write-access          # off | ask | on
wacli write-access ask      # each action waits for your yes in a dialog
wacli write-access on --for 1h
wacli write-access off
```

- **off** (the default): every outbound action exits with code 4. Reads, sync and local cleanup
  still work.
- **ask**: the agent's command opens a confirmation window with the action, the recipient (name and JID)
  and the full text; it runs only when you press the button, and gives up after 90 seconds. Texts
  over 1500 characters are refused, since nobody reads those in a dialog. The dialogs are in
  Russian for now.
- **on**: actions run without asking, for as long as you set with `--for`.

Saving in the browser applies the selected mode. Changing it with the CLI still asks for confirmation when enabling writes. The gate stops a well-behaved agent
from acting without you; it does not stop a process that attacks it on purpose (the session file
is plaintext, another local process can rewrite the mode file). Details and the plan to close that are in
[FORK.md](FORK.md#threat-model-honest).

## FAQ

**Will WhatsApp ban my number?**
It can. WhatsApp's terms don't allow unofficial clients, and it watches for bot-like behaviour:
bulk or repeated sends, messages to people who never wrote to you, many actions in a short time,
and new numbers. Reading and the occasional message the way you'd write it yourself are the safest.
The skill tells agents never to bulk-send, loop over recipients or auto-retry.

**Is this a bot or the WhatsApp Business API?**
Neither. It is a linked device of your own phone, like WhatsApp Web, and sees what you see.

**Can an agent send messages on its own?**
Not with writes `off` or `ask`: in `ask`, every action waits for your click in a confirmation window that
the agent can't answer from its shell, and the skill forbids it from clicking it with GUI tools.
The person controlling the setup page can enable `on`. With `on`, the agent sends without asking
until the time you set runs out.

**Does reading mark messages as read?**
No. Reads come from the local mirror. Only `wacli chats mark-read` sends read receipts, and it is an
outbound action behind the gate.

**Why did my phone stop showing notifications?**
A plain `wacli sync` shows you as online, and WhatsApp then mutes the phone. Always pass
`--presence-mode quiet`.

**Can I use several accounts?**
Run `wacli --account work onboard` to link the work number in your browser.
Use `wacli --account work inbox` to read its unread chats.

**Does it work on Linux or Windows?**
Linux x64/arm64 and Windows x64 support browser pairing, separate account inboxes, and all three write modes. In `ask`, each action opens a private approval page in the desktop browser on the machine running wacli. Without approval the action expires. Windows users can download the ZIP from [Releases](https://github.com/TheVilfer/better-wa-cli/releases/latest) and extract `wacli.exe`.

**How do I update?**
`brew upgrade better-wa-cli`, or run the `install.sh` line again. Update the plugin from your agent's
plugin menu. From a checkout: `git pull && pnpm build`.

## Development

Building from source needs Go 1.27+, a C compiler, Node.js 24+ and pnpm:

```bash
git clone https://github.com/TheVilfer/better-wa-cli && cd better-wa-cli
pnpm install --frozen-lockfile
pnpm build                                    # → dist/wacli, with FTS5 search
ln -sfn "$PWD/dist/wacli" ~/.local/bin/wacli
```

The gate every change passes:

```bash
GOWORK=off pnpm format:check && GOWORK=off pnpm lint && GOWORK=off pnpm lint:deadcode \
  && GOWORK=off pnpm test && GOWORK=off pnpm build && pnpm docs:site && git diff --check
```

That is the upstream gate; every change passes it. [AGENTS.md](AGENTS.md) describes the codebase,
[FORK.md](FORK.md) lists every file the fork touches and how to merge upstream.

## Uninstall

1. On the phone: WhatsApp → Settings → Linked devices → tap the device → Log out.
2. Delete the store: `rm -rf ~/.wacli` (and any named-account stores you added).
3. If upgrading from a Keychain-based version, remove the old setting: `security delete-generic-password -s better-wa-cli -a write-mode`.
4. Remove the CLI: `brew uninstall better-wa-cli`, or `rm ~/.local/bin/wacli` for `install.sh`.
5. Remove the skill: uninstall the plugin in your agent, or `rm ~/.claude/skills/better-wa-cli ~/.codex/skills/better-wa-cli`
   for linked skills.

## Privacy

No analytics. The CLI talks only to WhatsApp's servers. Your messages stay in the local SQLite
mirror on your machine; the onboarding page is served from 127.0.0.1 and loads nothing from the
internet.

## License

MIT, see [LICENSE](LICENSE). Based on [openclaw/wacli](https://github.com/openclaw/wacli), created
by [@steipete](https://github.com/steipete) and maintained by
[@dinakars777](https://github.com/dinakars777), itself inspired by
[`whatsapp-cli`](https://github.com/vicentereig/whatsapp-cli) by Vicente Reig. Not affiliated with
or endorsed by WhatsApp or Meta; "WhatsApp" is a trademark of its owner.
