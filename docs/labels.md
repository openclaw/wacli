# WhatsApp Lists

`wacli labels list` reads Lists (protocol labels) observed by this installation.
`wacli labels show --id ID` reads their explicit chat and message associations.
Both commands are offline and support `--read-only` and `--json`.

```sh
wacli --read-only --json labels list
wacli --read-only --json labels show --id 3
```

## Coverage contract

This is a partial, observed cache, not a complete snapshot of the phone UI.
JSON always reports `coverage: "observed_partial"`, including an empty cache.
Sync persists label edits and association events emitted by WhatsApp, including
full-sync replay. Upgrading cannot reconstruct events that a previous version
already consumed; ordinary sync may not resend them. No destructive app-state
reset is performed to manufacture coverage.

Built-in filters such as Unread and Groups may compute membership dynamically.
Only explicit associations are returned; dynamic membership, reordering/sublist
protocol actions and a guarantee of personal-account coverage are outside this
first view. Use the exact ID, not the possibly duplicated display name.

Newer event timestamps win. Unlabel and delete events remain as local tombstones
so older replay cannot restore them. Deleted Lists are hidden; associations carry
identifiers only and may refer to chats/messages not present in the local archive.
Local message-content purges do not remove these identifier-only associations.
Local contact tags are a separate feature.

## Changing Lists

These commands write to the WhatsApp account, so they reach the phone and every
linked device. Like the other `chats` state commands they sync the `regular`
app-state collection first, and a running `sync --follow` process performs them
on the caller's behalf. `--read-only` rejects them.

```sh
wacli chats label --chat "+1 555 123 4567" --label Customers
wacli chats unlabel --chat 1234567890@s.whatsapp.net --label 3
wacli labels create --name Owners --color 4
wacli labels edit --id 7 --name "Active owners"
wacli labels delete --id 7
```

`--label` takes an exact ID, or a name matched without regard to case; a name
shared by several Lists is refused, so pass the ID. Only Lists the user fills by
hand (types `NONE`, `PREDEFINED` and `CUSTOM`) accept chats. Lists WhatsApp
computes or owns, such as Unread or Groups, and immutable Lists are refused.

An edit sends the whole List back (name, color, order, active state, type and
predefined ID) because an app-state set replaces every field; unchanged fields
keep the observed values. Lists observed before this version lack the
predefined ID until WhatsApp sends them again. Colors are the 0-19 indexes the
WhatsApp apps use.

`labels create` takes the next ID after the highest one observed, deleted Lists
included, and a `CUSTOM` type placed last. With an empty cache it refuses: run
sync until `labels list` shows the account's Lists. A List the phone created
that this installation never observed could still share the new ID, so check
`labels list` first on an installation that synced only recently.
