# accounts

`wacli accounts` manages named accounts. Each account is an isolated store directory with its own WhatsApp linked-device session, local mirror database, media files, and lock.

## Commands

```bash
wacli accounts list
wacli accounts add NAME [--no-auth]
wacli accounts use NAME
wacli accounts show NAME
wacli accounts remove NAME
```

Use a named account with any command:

```bash
wacli --account work chats list
wacli --account personal send text --to 1234567890 --message "hi"
```

## Config

The default config file is `config.yaml` in the platform state directory.

- On Linux, an absolute `XDG_STATE_HOME` selects `$XDG_STATE_HOME/wacli`. Otherwise the default is `~/.local/state/wacli`. An existing `~/.wacli` is reused only when the default directory is absent.
- Other platforms use `~/.wacli`.

Set `WACLI_CONFIG` to select a different account config file for every command, including `accounts add`, `list`, and `use`. For example:

```bash
export WACLI_CONFIG="$HOME/.config/wacli/config.yaml"
wacli accounts add personal --no-auth
wacli accounts list
```

An unset or empty `WACLI_CONFIG` keeps the default path. This override is independent of `--store` and `WACLI_STORE_DIR`; it does not move an existing config or store.

```yaml
default_account: personal

accounts:
  personal:
    store: accounts/personal
  work:
    store: accounts/work
```

Relative `store` paths resolve from the config directory. Absolute paths are allowed for custom layouts.

## Store access

Choose a dedicated store directory. On Windows, use a volume with persistent access lists, such as NTFS. The directory must belong to the current account, Administrators or LocalSystem. Choose a subdirectory below the volume root or user profile. A writable open sets access for the current Windows account on the directory, databases, SQLite sidecars and lock. New files inherit the directory settings. Read-only commands leave existing permissions unchanged. Check permissions separately for older media and backups.

`session.db` contains linked-device credentials. `wacli.db` contains messages and contacts. Both are ordinary SQLite files. Use full-disk encryption such as BitLocker, FileVault or LUKS, and encrypt backup copies separately.

## Selection Rules

1. `--store DIR` uses that exact store and cannot be combined with `--account`.
2. `--account NAME` resolves `NAME` from `config.yaml`.
3. `WACLI_STORE_DIR` overrides the configured default account.
4. If `default_account` is set, commands use that account.
5. Otherwise commands use the platform state directory.

Account names may contain letters, digits, `.`, `_`, and `-`, and must start with a letter or digit.

## Notes

- `accounts add NAME` creates the isolated store and then runs the normal auth/bootstrap flow for that account. Use `--no-auth` to only write config and create the store.
- Locks are per account store, so `wacli --account personal sync --follow` and `wacli --account work chats list` do not block each other unless they share the same store path.
- `accounts remove NAME` removes the registry entry and leaves the store on disk. Removing the default account clears the default.
- Use `--store DIR` for one-off migration/debugging against an old manual store.
