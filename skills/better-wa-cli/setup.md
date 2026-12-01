# Setup and troubleshooting

## Install

This skill expects the better-wa-cli fork (`wacli --version` ends in `+bwa.N`), not upstream
`wacli` from Homebrew: upstream has no write gate. Build it from source (Go 1.27+, a C compiler):

```bash
git clone https://github.com/TheVilfer/better-wa-cli && cd better-wa-cli
pnpm build                                   # → dist/wacli (FTS5 search on)
ln -sfn "$PWD/dist/wacli" ~/.local/bin/wacli # and remove any brew wacli: brew uninstall wacli
wacli --version
```

Then link the account with `wacli onboard` (below).

## Link the account and pick the write mode (browser flow)

`not authenticated` / `authenticated:false` / `logged_out` mean the user has to link the device.

- **Shell:** run `wacli onboard --json` (it waits up to 15 min for the user: run it in the
  background if your tool times out sooner). It opens a page on 127.0.0.1 where the user picks QR
  or a phone pairing code, links the device, waits for the first history sync and chooses the
  write mode. Relay the `url` event if no browser opened. JSON lines on stdout: `url`,
  `waiting_method`, `waiting_scan` / `waiting_code`, `linked` (`account`), `waiting_mode`, `mode`,
  `synced` (`messages`), then `done` (exit 0); `timeout` (exit 1). `error` while the process runs
  means that attempt failed and the page offers a retry: keep waiting. `already_logged_in` exits 0:
  check `wacli --read-only --json auth status`.
- Never open, fill in or click the page yourself, and never ask for the QR or the pairing code in
  chat: they are the user's. Choosing "write freely" on the page is confirmed in a macOS dialog.
- **SSH or no browser:** ask the user to run `wacli auth` (QR in the terminal) or
  `wacli auth --phone +7…` in their own terminal, then `wacli write-access ask`.

The phone must come online at least every ~14 days or WhatsApp unlinks the device.

## Keeping the mirror fresh

- One-off: `wacli sync --once --presence-mode quiet` before reading.
- Always-on: run `wacli sync --follow --presence-mode quiet --send-spacing 2s-6s` in a visible,
  long-lived terminal tab (Rex/tmux), not as a hidden background job. While it runs, reads work
  normally and sends are delegated to it.
- `quiet` matters: with the default presence the account looks "online" from the linked device and
  the phone stops showing push notifications.

## JSON envelope

With `--json` every outcome is one line on stdout: `{"success":true,"data":…,"error":null}` or
`{"success":false,"data":null,"error":"…","error_code":"…","hint":"…","candidates":[…]}`.
`error_code` is stable: `usage`, `ambiguous_recipient`, `writes_off`, `read_only`, `denied`,
`no_human_channel`, `not_logged_in`, `logged_out`, `store_locked`, `not_found`, `timeout`, `error`.
`onboard --json` prints JSON lines (events) instead.

## Troubleshooting

| Symptom | Cause / fix |
|---|---|
| `authenticated:false` in `doctor`, or `not authenticated; run wacli auth` | Not linked: run `wacli onboard --json` (the user finishes on the page); `wacli auth` only for the user in their own terminal over SSH. |
| `session_revoked` / `logged_out` | Device was unlinked on the phone: `wacli onboard --json` again. |
| store lock error on a write | Another `wacli` (usually `sync --follow`) holds it; sends delegate once it finished startup, else `--lock-wait 30s`. |
| Old messages missing | `history coverage --chat <JID>`; `history backfill --chat <JID> --count 50` asks the phone (a write; the phone must be online). |
| `fts_enabled:false` | Search falls back to LIKE: works, just slower and without ranking. |
| Sent but recipient didn't get it | `sent:true` is acceptance, not delivery; check `messages list --chat <JID> --from-me`. |

## Several accounts

`wacli accounts add work` links a second number (QR in the terminal): the user runs it in their
own terminal, never the agent. Then pass `--account work` on every call. Stores are isolated
under `~/.wacli/accounts/<name>`, but the write mode is one for all accounts.
