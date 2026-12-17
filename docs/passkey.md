# Passkey linking

Some WhatsApp accounts now require a passkey to link a new device. By default
that ends the attempt:

```
WhatsApp requires passkey verification, which wacli cannot safely complete yet
```

With `--passkey`, `wacli auth` can complete that step, but only in one case. Read
the limitation first, because it decides whether any of this helps you.

## The limitation

WhatsApp's challenge is a WebAuthn assertion request. Answering it means
signing with the private key of a credential already registered to the
account. WebAuthn private keys never leave the authenticator that created
them. That is the point of the design, not a gap in it.

So the passkey has to live somewhere this machine can reach:

| Where the passkey was created | Route |
| --- | --- |
| Google Password Manager, iCloud Keychain, a browser | `--passkey=browser` — the browser signs, wacli relays |
| The WhatsApp app on your phone, phone keystore only | **No route** — the key cannot leave the phone |

A key in a password manager is not exportable, so wacli cannot read it. But the
browser can use it, and an assertion is just bytes: `--passkey=browser` has the
browser do the signing and relays the result. See "Browser bridge" below.

whatsmeow exposes assertion only; there is no registration call. So wacli
cannot create a passkey on the account either. Create it in the WhatsApp phone
app, in Google Password Manager or iCloud Keychain, then link with
`--passkey=browser`.

Hardware security keys are not supported.

## Usage

Off by default, so behaviour is unchanged unless asked for.

### Browser bridge

For a passkey in Google Password Manager or iCloud Keychain.

```sh
wacli auth --passkey=browser
```

When WhatsApp asks for the passkey, wacli prints a snippet. Run it in the
DevTools console of a **web.whatsapp.com** tab, approve the browser's prompt,
and paste the one line it prints back into wacli.

The origin matters: WebAuthn binds an assertion to the page that asked for it,
so the snippet only produces a usable assertion on web.whatsapp.com. Run it on
any other page and WhatsApp will reject the result.

wacli checks the pasted client data really answers the current challenge
before forwarding it, so a stale paste fails here with a clear message rather
than server-side.

## What happens during linking

1. You scan the QR code.
2. WhatsApp sends a passkey challenge; whatsmeow emits `PairPasskeyRequest`.
3. The browser signs the challenge and wacli returns its assertion, with the
   browser's own client data (`SendPasskeyResponse`).
4. WhatsApp replies with its ephemeral identity. whatsmeow derives a
   confirmation code.
5. If the code must be shown, wacli prints it and asks whether it matches the
   phone. Only an explicit `y` sends the confirmation
   (`SendPasskeyConfirmation`); anything else stops linking before the
   pairing material goes out. whatsmeow confirms the skippable handoff
   itself, so a prompt here means the check genuinely cannot be skipped.

With `--events`, the handoff and the code go out as NDJSON (`passkey_handoff`,
`passkey_code`) instead of prose, and the answer is still read from stdin.

## Tested and untested

Covered by `go test ./internal/passkey/`:

- client data: `webauthn.get`, unpadded base64url challenge, origin, and a
  hash taken over exactly the bytes sent to the server
- a full assertion through a test-only software authenticator, verified
  with `ecdsa.VerifyASN1` the way a relying party verifies it
- authenticator data layout: rpIdHash, user-present and user-verified flags,
  an advancing signature counter
- refusal when the server asks for a credential we do not hold
- the browser bridge: a simulated Chrome response verifies end to end, its
  client data is forwarded untouched, a replayed challenge is refused, and the
  snippet carries the challenge, credentials and rpId
- the confirmation gate: no asker, a rejected code, a failed prompt and a
  cancelled run all stop before anything is sent, and only an explicit yes
  goes through
- `--events`: the handoff and code are emitted as single-line JSON with no
  prose on the stream, and a reply sent as soon as either appears is accepted

Verified against WhatsApp's servers: `--passkey=browser` completed a real
passkey-gated link on 6 December 2026, with the passkey held in Google
Password Manager. The linked device appears in the phone's Linked Devices
list and syncs normally. `navigator.credentials.get` ran in the console
without needing a user gesture.

Still unconfirmed: iCloud Keychain through the browser bridge. Only Google
Password Manager has been tried.
