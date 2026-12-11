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
wacli labels edit --id 7 --name "Active owners" --color 4
wacli labels delete --id 7
```

They change only a List this installation has observed, and they do not depend
on the cache being complete:

- `chats label` and `chats unlabel` set one chat's membership in one List. The
  write names both, so other chats and other Lists are untouched, whatever the
  cache holds.
- `labels edit` and `labels delete` send the List's last observed definition
  back with only the name, the color or the deleted flag changed, because an
  app-state set replaces every field. Fields wacli does not show, such as the
  mute time, the predefined ID, or ones a newer WhatsApp adds, are sent back as
  observed.

`--label` takes an exact ID, or a name matched without regard to case; a name
shared by several Lists is refused, so pass the ID. Only Lists the user fills by
hand (types `NONE`, `PREDEFINED` and `CUSTOM`) can be changed. Lists WhatsApp
computes, such as Unread or Groups, and immutable Lists are refused. Colors are
the 0-19 indexes the WhatsApp apps use.

A List cached by an earlier version lacks its full definition, so writes to it
are refused until WhatsApp sends it again. Every `sync` start replays the
`regular` collection in full, so `wacli sync --once`, or restarting a running
`sync --follow` after upgrading, is enough.

Creating a List is not supported. A new List needs an ID no other List on the
account uses, and an observed cache cannot prove that an ID is free: a List
created on the phone, or deleted before this installation synced, may hold it.
Create Lists on the phone; they appear here after sync.
