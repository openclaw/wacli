# groups

Read when: listing, refreshing, inspecting, renaming, setting the picture or permissions of, joining, leaving, inviting, pruning stale local group rows, managing group participants, or reviewing who joined, left, or changed admin role.

`wacli groups` combines local group rows with live WhatsApp operations. Commands that mutate WhatsApp require writable mode.

## Commands

```bash
wacli groups list [--query TEXT] [--limit N]
wacli groups refresh
wacli groups create --name NAME [--user PHONE_OR_JID ...] [--announce-only] [--locked] [--join-approval] [--community|--linked-parent GROUP_JID]
wacli groups info --jid GROUP_JID
wacli groups participants list --jid GROUP_JID
wacli groups events --jid GROUP_JID [--since TIME] [--limit N]
wacli groups rename --jid GROUP_JID --name NAME
wacli groups topic --jid GROUP_JID --text TEXT
wacli groups description --jid GROUP_JID --text TEXT
wacli groups announce-only --jid GROUP_JID (--on|--off)
wacli groups locked --jid GROUP_JID (--on|--off)
wacli groups join-approval --jid GROUP_JID (--on|--off)
wacli groups admin-add --jid GROUP_JID (--on|--off)
wacli groups photo set --jid GROUP_JID --file IMAGE
wacli groups photo remove --jid GROUP_JID
wacli groups community groups --community COMMUNITY_JID
wacli groups community link --community COMMUNITY_JID --jid GROUP_JID
wacli groups community unlink --community COMMUNITY_JID --jid GROUP_JID
wacli groups leave --jid GROUP_JID
wacli groups participants add --jid GROUP_JID --user PHONE_OR_JID [--user ...]
wacli groups participants remove --jid GROUP_JID --user PHONE_OR_JID [--user ...]
wacli groups participants promote --jid GROUP_JID --user PHONE_OR_JID [--user ...]
wacli groups participants demote --jid GROUP_JID --user PHONE_OR_JID [--user ...]
wacli groups requests list --jid GROUP_JID
wacli groups requests approve --jid GROUP_JID --user PHONE_OR_JID [--user ...]
wacli groups requests reject --jid GROUP_JID --user PHONE_OR_JID [--user ...]
wacli groups invite link get --jid GROUP_JID
wacli groups invite link revoke --jid GROUP_JID
wacli groups join --code INVITE_CODE
wacli groups prune [--days N] [--left-only=false|--include-active] [--dry-run] [--confirm]
```

## Notes

- Group JIDs use the `...@g.us` server.
- `list` reads local rows and hides groups marked left. Human output includes the group type (`group`, `community`, or `subgroup`) and parent community JID when known.
- `list --json` includes `IsParent` for communities and `LinkedParentJID` for subgroups.
- `list` returns at most 50 matching groups by default; non-positive `--limit` values also use 50. When more matching groups exist, stderr warns that the result is truncated (a warning event with `--events`); increase `--limit` to see more. JSON and table output keep their existing shape.
- `refresh` fetches joined groups live and updates local rows, including WhatsApp Community hierarchy metadata exposed by whatsmeow.
- `participants list` reads the last participant snapshot in `wacli.db` without connecting to WhatsApp. It works in read-only mode.
- A participant result can be empty or stale. Run `wacli sync --once --refresh-groups` or `wacli groups refresh` to fetch joined-group info and replace the stored snapshots. Normal sync also refreshes a group snapshot when it stores a message from that group and the live group-info lookup succeeds. It keeps one answer per group for 10 minutes rather than asking with every message, asks again sooner when WhatsApp reports a change to the group or the sync reconnects, and retries a failed lookup after a minute.
- Participant `updated_at` values record when wacli stored the snapshot. They are not WhatsApp join times or membership-change times.
- `info` fetches one group live and persists it, including whether the chat is a Community parent or linked subgroup. `--jid` must be a group JID such as `120363000000000001@g.us`; group commands reject a target with no identifier before `@g.us` or with more than one `@`. If the live answer cannot be saved, it is still printed and a stderr warning says the local copy was not updated and what to check before running `groups info` again.
- `create` returns the new live group info and persists it locally. Use `--community` to create a community parent, or `--linked-parent` to create a subgroup inside an existing community.
- `topic` and `description` both set the WhatsApp group description. Passing `--text ""` clears it.
- `announce-only --on` makes the group admin-send-only; `--off` restores participant sends.
- `locked --on` makes group info editable only by admins; `--off` allows member edits again.
- `join-approval --on` makes new members ask to join and wait for an admin (in a community, members see the group but must request it); `--off` lets them join directly.
- `admin-add --on` lets only admins add members; `--off` lets every member add people.
- `photo set` sets the picture of a group or community the account administers. The image (JPEG or PNG) is center-cropped to a square, then resized to at most 640px and sent as JPEG. `photo remove` removes it. WhatsApp announces both changes in the group.
- `community groups` lists a community's groups live; `community link` moves an existing group the account administers into a community, and `community unlink` takes it out (the group itself stays).
- `requests` lists, approves, or rejects pending join requests for groups with join approval enabled.
- `leave` marks the group left locally after WhatsApp confirms.
- `prune` only deletes local group/chat/message rows from `wacli.db`. It does not leave WhatsApp groups or delete anything from WhatsApp servers.
- `prune` defaults to groups marked left locally. `--days N` limits left-group pruning to groups left more than `N` days ago.
- `prune --include-active --days N` also targets active groups whose last known local message is older than `N` days. Groups with no known local activity timestamp are skipped.
- Use `prune --dry-run` before deleting and `--confirm` only after reviewing the target list.
- Participant users accept phone numbers with common formatting or JIDs.
- Invite `revoke` resets the invite link.
- While a same-store `sync --follow` process owns the store lock, `create`, `invite link get`, and `invite link revoke` are delegated to its connected session instead of failing on the lock. Output is unchanged, and a delegated `create` persists the new group in the follow process's store. They run in the follow process's serialized delegate queue with `--send-spacing` pacing, and the caller's `--timeout` bounds the wait; a request still queued at that deadline is refused and never runs later. If the reply times out after dispatch, check whether the group was created or the link reset before retrying.
- `info` is delegated the same way. It is a lookup, so like `profile picture-info` it skips the send queue and `--send-spacing` pacing but keeps the caller's `--timeout`. The follow process saves the live result in its store, replacing the stored participant list, and the output is unchanged. The save is ordered with the group-change notifications that `sync` already uses for message storage: if the group changes while the lookup is in flight, the live answer is still printed, the newer stored copy is kept, and stderr suggests running `groups info` again. A failed lookup prints nothing and leaves the stored copy untouched; it never falls back to stale local data.
- `--read-only` and `WACLI_READONLY=1` still reject these commands before anything is delegated. Restart an older `sync --follow` process after upgrading; older daemons return an unsupported `group_create`, `group_invite_link`, or `group_info` kind error. Other group commands still require the direct store lock.

## Examples

```bash
wacli groups list --query family
wacli groups refresh
wacli groups create --name "Project launch" --user "+1 (234) 567-8900" --announce-only
wacli groups info --jid 123456789@g.us
wacli groups rename --jid 123456789@g.us --name "New name"
wacli groups topic --jid 123456789@g.us --text "Launch planning"
wacli groups announce-only --jid 123456789@g.us --on
wacli groups join-approval --jid 123456789@g.us --on
wacli groups photo set --jid 123456789@g.us --file ./logo.png
wacli --read-only groups participants list --jid 123456789@g.us --json
wacli groups participants add --jid 123456789@g.us --user "+1 (234) 567-8900"
wacli groups requests approve --jid 123456789@g.us --user "+1 (234) 567-8900"
wacli groups invite link get --jid 123456789@g.us
wacli groups join --code AbCdEfGhIjK
wacli groups prune --dry-run
wacli --read-only groups events --jid 123456789@g.us --since 2026-12-01 --json
```

## Member labels

`groups participants list --json` includes `label` and `label_updated_at` from
the latest observed per-group member label. Both are null when unknown; an
explicit empty label is `""`. `label_updated_at` preserves WhatsApp's numeric
label timestamp. A newer timestamp wins; equal or older observations and missing
fields do not overwrite a known label.

Sync and backfill collect labels from history participants, message context and
group member label changes. A label change alone creates no message row.
`groups refresh` does not supply labels, so participant snapshot replacement
preserves the separate label cache. A label never creates a participant in the
list. Departed members' cached labels remain hidden and can reappear if they
rejoin; deleting the local group/chat removes its cache. LID-to-phone identity
reconciliation retains the newest label. Reads stay offline, and older stores
report unknown labels until synced by a version that records them. This does not
change labels remotely or add them to message text.

## Participant events

`groups events` lists the participant changes that wacli observed for one
group, newest first: `join`, `leave`, `promote` (to admin) and `demote`. It
reads `wacli.db` only, never connects to WhatsApp, and works with
`--read-only`. `--since` filters on the event time and accepts RFC3339 or
`YYYY-MM-DD`; `--limit` defaults to 100 and `0` lists everything.

Each event has:

- `participant_jid` and, when WhatsApp names one, `actor_jid`: the admin who
  added, removed, promoted or demoted the participant. A `leave` whose actor
  differs from the participant is a removal. Identities use the participant
  list's phone-number form; hidden-user (`@lid`) identities are rewritten when
  they are reconciled to a phone number.
- `reason`: WhatsApp's join reason, `invite` for invite-link joins.
- `event_at`: WhatsApp's time for the change, from the group notification.
- `observed_at`: when this store first recorded the change. A change replayed
  after a reconnect has an `event_at` from while wacli was offline and a later
  `observed_at`. WhatsApp does not mark which notifications were replayed.

The journal is history only. Recording or replaying an event never adds,
removes or changes a row in `groups participants list`; that list still comes
from the last `groups refresh`, `groups info` or sync group-info lookup.

### Coverage

Events come from WhatsApp group notifications received by a connected wacli
process: `sync`, or a one-shot command such as `send` or `groups info` while
`sync` is not running. A change made while connected arrives live. A change
made while wacli was disconnected arrives in the offline backlog that WhatsApp
sends on the next connection. wacli acknowledges a notification only after its
changes are stored, so a failed write, or a notification that arrives while
sync or another command is stopping, is left for WhatsApp to send again. A
notification delivered twice is stored once: the key is the group,
participant, action and event time.

wacli does not record:

- changes made before this version first connected, before the device was
  linked, or after the account left the group;
- changes whose notification WhatsApp no longer delivers after a long
  disconnect. WhatsApp does not document how long it keeps the offline backlog;
- older changes in history sync, which arrive only as system messages that
  wacli does not store;
- the account itself being added to a group, pending join requests (see
  `groups requests`), and participant phone-number changes;
- a second identical change for the same participant within the same second.

### Retention

The journal has no age or size limit. It survives snapshot refreshes, group
renames, leaving the group, and `@lid` reconciliation. Deleting the group's
local rows deletes its events: `groups prune`, `chats cleanup` (including
`--days`), and `store cleanup` when it removes the group's chat. wacli can
record events for a group before it stores a group or chat row. Bulk cleanup
does not select such a group; `chats cleanup --jid GROUP_JID` deletes its events.
