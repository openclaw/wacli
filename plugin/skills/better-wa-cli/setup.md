# Setup and troubleshooting

## Install

This skill expects the better-wa-cli fork (`wacli --version` starts with `better-wa-cli`), not upstream
`wacli`: upstream has no write gate. Ask the user before installing; then, on macOS or Linux:

```bash
brew install thevilfer/tap/better-wa-cli          # if Homebrew is there
curl -fsSL https://github.com/TheVilfer/better-wa-cli/releases/latest/download/install.sh | sh
                                                   # otherwise: ~/.local/bin, SHA-256 checked, no sudo
wacli --version                                    # better-wa-cli X.Y.Z (wacli …)
```

If `wacli --version` shows a plain version, upstream wacli comes first in PATH: tell the user
(`brew uninstall wacli` removes Homebrew's). Existing stores in `~/.wacli` keep working.

On Windows x64, download the matching `windows_amd64.zip` and `SHA256SUMS` from the same [release](https://github.com/TheVilfer/better-wa-cli/releases/latest). Verify the ZIP with `Get-FileHash -Algorithm SHA256`, extract it to a per-user folder, and run `wacli.exe --version` by its full path. Use that executable for onboarding and later commands.

Then link the account (below).

## Link the account

`not authenticated` / `authenticated:false` / `logged_out` mean the user has to link the device.
Offer the user the three ways and let them pick. A QR code or pairing code links only this
computer, so passing it through the chat is fine; it does not give anyone else access.

**A. Browser page** (default when the user is at this computer): run `wacli onboard --json` (it waits up
to 15 min: run it in the background if your tool times out sooner). It opens a page on 127.0.0.1
where the user picks QR or a pairing code and how much history to load (about 3 months, up to a
year, up to 3 years, or all the phone sends), links the device, waits for the first history sync and chooses the write
mode. If the user needs old messages (a year or more back), pass `--history 1y`, `3y` or `all` to
preselect it; the page still lets them change it. The choice only works while linking: on an
already linked device onboard emits `history_ignored`, and getting more history means `wacli auth
logout` and onboarding again, or `history backfill` per chat. A deep sync arrives in chunks and the
phone may pause it: `done` does not mean all of it came. Keep `wacli sync --follow` running afterwards
(or run `wacli sync --once` later) and the rest arrives without linking again. Without a browser,
routes B and C take `--full-history --history-days 1095 --history-size-mb 10240` and a longer
`--idle-exit` (e.g. `3m`). Relay the `url` event if no browser opened. JSON lines on stdout: `url`,
`waiting_method`, `waiting_scan` / `waiting_code`, `linked` (`account`, `history`), `waiting_mode`, `mode`,
`synced` (`messages`), then `done` (exit 0); `timeout` (exit 1). `error` while the process runs means
that attempt failed and the page offers a retry: keep waiting. `already_logged_in` skips pairing and opens the mode picker.
Let the user click Save themselves. Keep waiting for `done`; a `mode_error` leaves the page
open for another attempt. Never open or operate the setup page yourself.

**B. Pairing code in the chat** (no browser, SSH, or the user prefers it): ask the user for their
WhatsApp number, then run in the background
`wacli --json --events auth --phone +<number> --idle-exit 60s`. Read stderr: the
`{"event":"pair_code","data":{"code":"ABCD-EFGH",…}}` line carries the code. Send it to the user
with: "WhatsApp → Settings → Linked devices → Link a device → Link with phone number instead, then
enter this code". Keep the command running; it ends after linking and the first history sync with
`{"success":true,"data":{"authenticated":true,…}}` on stdout. The code expires in a few minutes:
if the user is too late, stop the command and start it again for a new code.

**C. QR code as a file:** run in the background `wacli --json --events auth --qr-format png
--idle-exit 60s`. Each `{"event":"qr_file","data":{"path":"…/link-qr.png","seq":N}}` line on stderr
means a fresh QR at that path: give the user the path, or on their Mac run `open <path>` once. The
first QR lasts about a minute and later ones about 20 seconds; on a new `seq`, tell the user to
reopen the file. The file is removed when the command ends.

After B or C the write mode is still what it was (`off` on a new install). Open the browser setup again if they want to choose a mode.
An already linked account goes straight to the mode picker. Leave the choice to the user.

The phone must come online at least every ~14 days or WhatsApp unlinks the device.

## Keeping the mirror fresh

- For a named account, carry its `--account NAME` flag into each sync command.
- One-off: `wacli sync --once --presence-mode quiet` before reading.
- Always-on: run `wacli sync --follow --presence-mode quiet --send-spacing 2s-6s` in a visible,
  long-lived terminal tab (Rex/tmux), not as a hidden background job. While it runs, reads work
  normally and sends are delegated to it.
- `quiet` matters: with the default presence the account looks "online" from the linked device and
  the phone stops showing push notifications.

## JSON envelope

For single-result commands, `--json` returns one line on stdout: `{"success":true,"data":…,"error":null}` or
`{"success":false,"data":null,"error":"…","error_code":"…","hint":"…","candidates":[…]}`.
`error_code` is stable: `usage`, `ambiguous_recipient`, `writes_off`, `read_only`, `denied`,
`no_human_channel`, `not_logged_in`, `logged_out`, `store_locked`, `not_found`, `timeout`, `error`.
`onboard --json` prints JSON lines (events) instead.

## Troubleshooting

| Symptom | Cause / fix |
|---|---|
| `authenticated:false` in `doctor`, or `not authenticated; run wacli auth` | Not linked: see [Link the account](#link-the-account) (browser page, pairing code or QR file). |
| `session_revoked` / `logged_out` | Device was unlinked on the phone: `wacli onboard --json` again. |
| store lock error on a write | Another `wacli` (usually `sync --follow`) holds it; sends delegate once it finished startup, else `--lock-wait 30s`. |
| Old messages missing | `history coverage --chat <JID>`; `history backfill --chat <JID> --count 50` asks the phone (a write; the phone must be online). |
| `fts_enabled:false` | Search falls back to LIKE: works, just slower and without ranking. |
| Sent but recipient didn't get it | `sent:true` is acceptance, not delivery; check `messages list --chat <JID> --from-me`. |

## Several accounts

Start `wacli --account work --json onboard` to link a work number. Use a short name such as
`personal` or `work` to identify each account. The same command resumes an interrupted setup
or opens an already linked account. Give the user the URL and wait while they link their phone.
Each named account has its own WhatsApp session, mirror and media. The write mode is shared.

Use `wacli --read-only --json accounts list` to find the stored names. When adding the first
named account to an existing single-account installation, the original base store is listed as
`primary` (or `primary-2` if the new account is named `primary`) and stays the default.
For the work inbox, run `wacli --account work --read-only --json --compact inbox`.
