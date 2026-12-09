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
This feature neither edits Lists nor sends changes to WhatsApp. Local contact
tags are a separate feature.
