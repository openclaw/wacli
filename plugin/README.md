# Better-WA-CLI plugin

The [better-wa-cli](https://github.com/TheVilfer/better-wa-cli) agent skill, packaged for Claude Code,
Codex and Cursor. It teaches the agent to read, search and send WhatsApp messages on your own account
with the `wacli` CLI: reads go through `--read-only --json --compact`, every send goes to a JID and,
in mode `ask`, waits for your yes in a desktop confirmation window.

Install it:

```text
/plugin install better-wa-cli --marketplace TheVilfer/better-wa-cli     # Claude Code
codex plugin marketplace add TheVilfer/better-wa-cli && codex plugin add better-wa-cli@better-wa-cli   # Codex
```

The plugin carries only the skill. Install the CLI first:

```bash
brew install thevilfer/tap/better-wa-cli
# or: curl -fsSL https://github.com/TheVilfer/better-wa-cli/releases/latest/download/install.sh | sh
wacli onboard
```

`skills/better-wa-cli` here is a copy of the repository's `skills/better-wa-cli`; a test keeps them
identical.
