# better-wa-cli

A fork of [openclaw/wacli](https://github.com/openclaw/wacli) for AI agents working on the user's
own WhatsApp. The binary is still `wacli` and the module path is unchanged, so upstream merges
stay cheap; the fork has its own semver (`forkVersion` in `cmd/wacli/fork_version.go`, tags `bwa-vX.Y.Z`;
plain `v` tags are upstream's), and `wacli --version` prints `better-wa-cli 0.3.0 (wacli 0.26.1)`.

## What the fork adds

- **Write gate** (`internal/guard`, hooked in `cmd/wacli/root.go` `PersistentPreRunE`). Every
  command has a class in `internal/guard/classify.go`: `read`, `local` (mirror, own phone) or
  `outbound` (visible to others or changes the account). Outbound commands obey the write mode:
  - `off` (default): refused, exit 4.
  - `ask`: a confirmation window shows the exact action, the recipient's
    local name and the full text; only "Отправить"/"Разрешить" runs it. Cancel, timeout (120 s) or
    no GUI → exit 3. Names and `--pick` are refused as recipients (exit 2); values over 1500
    characters are refused as too long to review.
  - `on`: runs without asking, optionally `--for 2h`. Clicking Save in the browser enables the selected mode.
  `wacli write-access [off|ask|on]` shows or sets it. On macOS the owner-only mode file is `~/.wacli/write-mode`. Older Keychain settings are read until the first save. Older binaries still consult the Keychain.
- `--read-only` / `WACLI_READONLY=1` still refuse every write, whatever the mode.
- An unclassified command is outbound (fail closed); `TestEveryCommandIsClassified` fails until
  a command added upstream gets a class, and a command classed `read` that reaches
  `requireWritable()` is refused at run time.
- **Browser setup** (`internal/onboard`, `cmd/wacli/onboard.go`): `wacli onboard [--json]` serves a
  one-time page on 127.0.0.1 (random secret path, exact Host, same-origin POSTs, nonce CSP,
  no referrer) where the user links the device by QR or phone pairing code, picks how much history the
  phone sends (recent window, or a full sync bounded to 1 or 3 years or unbounded), waits for the first
  history sync (quiet presence) and picks the write mode. The agent gets JSON events only; the QR
  and the pairing code never leave the page. Same pattern as `telegram onboard` in better-tg-cli.
- **Agent output** (`cmd/wacli/errors_contract.go`, `cmd/wacli/agent_output.go`, `cmd/wacli/inbox.go`):
  - with `--json` every failure is one envelope on stdout (upstream: stderr) with `error_code`,
    `hint` and `candidates`; exit 2 usage/recipient, 3 denied, 4 writes off/read-only, 5 not linked.
    Three upstream tests were adjusted for this (`cleanup_errors_test.go`, `output_pipe_test.go`,
    `send_ipc_test.go`).
  - `--compact` (+ `--max-text N`) rewrites every message in a JSON result to a short snake_case
    object with the sender's contact name, through `out.Transform` (one hook in `internal/out`).
  - `wacli inbox`: unread chats with their latest messages in one call.
  - `auth --qr-format png [--qr-file PATH]` (`cmd/wacli/auth_qrfile.go`, a few lines in
    `cmd/wacli/auth.go`): saves each QR as an owner-only PNG and emits `qr_file` with its path, so
    an agent can hand the user the image; the file is removed when auth ends.
- Agent skill in `skills/better-wa-cli/`.
- **Releases** (`.github/workflows/bwa-release.yml`, `install.sh`, `scripts/bwa-*`, `plugin/`,
  `.claude-plugin/`, `.agents/plugins/`, `.cursor-plugin/`): a `bwa-vX.Y.Z` tag that matches
  `forkVersion` builds macOS, Linux and Windows binaries on native runners, publishes them with
  `SHA256SUMS` and `install.sh`, and updates `Formula/better-wa-cli.rb` in TheVilfer/homebrew-tap
  (deploy key in the `BWA_TAP_DEPLOY_KEY` secret). To release: bump `forkVersion` and the three
  `plugin/*/plugin.json` versions (a test checks them), merge, then
  `git tag -a bwa-vX.Y.Z -m "better-wa-cli X.Y.Z" && git push origin bwa-vX.Y.Z`. An existing tag can
  be republished with `gh workflow run bwa-release.yml -f tag=bwa-vX.Y.Z`. Upstream's own
  workflows except CI are disabled in the repository settings.

## Threat model (honest)

The gate stops mistakes and instructions injected through message content when the agent goes
through this CLI. It does not stop a process that deliberately bypasses it: `session.db` is a
plaintext SQLite file, the `sync --follow` socket (`.send.sock`) takes requests from any process
of the same user, and the mode file is writable by its owner. A running `sync --follow`
re-checks the mode for every request on its socket and refuses outbound ones when writes are off,
but in `ask` it trusts that the CLI asked. Anyone controlling the one-time setup page can select the write mode for all accounts. Individual actions in `ask` use a native dialog on macOS or a one-time local browser page on Linux and Windows. Moving the session key to the Keychain and signing approvals for the
socket are planned together.

## Working on the fork

- Remotes: `origin` = TheVilfer/better-wa-cli, `upstream` = openclaw/wacli (push disabled).
- Merge upstream: `git fetch upstream && git merge upstream/main`, then run the gate; new
  commands fail `TestEveryCommandIsClassified` until classified.
- Keep fork changes in new files where possible; edits to upstream files are limited to
  `cmd/wacli/root.go` (builder, hooks, `requireWritable`, error printing, version suffix),
  `cmd/wacli/main.go` (exit code), `cmd/wacli/recipient.go` (typed ambiguity error) and
  `internal/out/out.go` (`Transform`).
- Dev runs use a scratch store: `./dist/wacli --store /tmp/wa-dev …`, never `~/.wacli`.
- Gate: `pnpm format:check && pnpm lint && pnpm lint:deadcode && pnpm test && pnpm build && pnpm docs:site && git diff --check`.
- Upstream-only workflows (clawsweeper, docker, pages, crabbox, release) are disabled in the
  fork's Actions settings, not deleted, to keep merges clean.
