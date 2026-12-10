# Passkey linking

Some WhatsApp accounts now require a passkey to link a new device. On stock
wacli that ends the attempt:

```
WhatsApp requires passkey verification, which wacli cannot safely complete yet
```

This fork can complete that step, but only in one case. Read the limitation
first, because it decides whether any of this helps you.

## The limitation

WhatsApp's challenge is a WebAuthn assertion request. Answering it means
signing with the private key of a credential already registered to the
account. WebAuthn private keys never leave the authenticator that created
them. That is the point of the design, not a gap in it.

So the passkey has to live somewhere this machine can reach:

| Where the passkey was created | Route |
| --- | --- |
| A FIDO2 security key plugged into this machine | `--passkey=fido2` |
| `--passkey=soft`, this fork's software authenticator | `--passkey=soft` |
| Google Password Manager, iCloud Keychain, a browser | `--passkey=browser` — the browser signs, wacli relays |
| The WhatsApp app on your phone, phone keystore only | **No route** — the key cannot leave the phone |

A key in a password manager is not exportable, so wacli cannot read it. But the
browser can use it, and an assertion is just bytes: `--passkey=browser` has the
browser do the signing and relays the result. See "Browser bridge" below.

whatsmeow exposes assertion only; there is no registration call. So wacli
cannot create a passkey on the account either. Creation happens in the
WhatsApp phone app, and that app chooses the authenticator.

**If your phone offers only "create passkey" with no way to pick a security
key, `--passkey=fido2` cannot link that account** — the key would have to be
created on the security key, and the phone decides that.

That is the common case, and it is what the browser bridge is for. Create the
passkey wherever the phone offers (Google Password Manager, iCloud Keychain),
then link with `--passkey=browser`: the browser signs with that passkey and
wacli relays the assertion. Hardware mode is the exception, not the route most
people need.

## Usage

Off by default, so behaviour is unchanged unless asked for.

### FIDO2 security key

```sh
wacli auth --passkey=fido2
```

Needs the libfido2 tools (`fido2-token`, `fido2-assert`) on PATH. wacli finds
the only attached key by itself; with several, name one:

```sh
fido2-token -L                       # list keys
wacli auth --passkey=fido2 --passkey-device /dev/hidraw3
```

Touch the key when it blinks. `--passkey-pin` forces a PIN prompt even when
the challenge only asks for user presence. The prompt comes from
`fido2-assert` on your terminal; wacli never sees the PIN.

### Browser bridge

For a passkey in Google Password Manager or iCloud Keychain. This is the route
for most accounts.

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

### Software authenticator

```sh
wacli auth --passkey=soft
```

The ES256 key is written to `passkey.json` in the **selected account's** store
directory, mode 0600. A file that already exists with looser permissions is
narrowed before it is used. Move it with `--passkey-file`.

**That file is as sensitive as a linked device.** Anyone holding it can answer
the account's passkey challenges. It is useful for testing the flow and for a
credential registered against it; it does not unlock a phone-created passkey.

### Origin

wacli claims `https://web.whatsapp.com`, the origin that registers
linked-device passkeys. WhatsApp checks this server-side. Override with
`--passkey-origin` if a future client uses another.

## What happens during linking

1. You scan the QR code.
2. WhatsApp sends a passkey challenge; whatsmeow emits `PairPasskeyRequest`.
3. wacli builds the client data, has the authenticator sign it, and returns
   the assertion (`SendPasskeyResponse`).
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
- a full assertion through the software authenticator, verified with
  `ecdsa.VerifyASN1` the way a relying party verifies it
- authenticator data layout: rpIdHash, user-present and user-verified flags,
  an advancing signature counter
- refusal when the server asks for a credential we do not hold
- stripping libfido2's CBOR byte-string wrapper from authenticator data
- parsing `fido2-assert` output
- the browser bridge: a simulated Chrome response verifies end to end, its
  client data is forwarded untouched, a replayed challenge is refused, and the
  snippet carries the challenge, credentials and rpId
- the confirmation gate: no asker, a rejected code, a failed prompt and a
  cancelled run all stop before anything is sent, and only an explicit yes
  goes through
- `--events`: the handoff and code are emitted as single-line JSON with no
  prose on the stream
- a discoverable-credential challenge is refused by the FIDO2 backend rather
  than signed with no credential ID
- a key file left readable by other users is narrowed before it signs

Verified against WhatsApp's servers: `--passkey=browser` completed a real
passkey-gated link on 6 December 2026, with the passkey held in Google
Password Manager. The linked device appears in the phone's Linked Devices
list and syncs normally. `navigator.credentials.get` ran in the console
without needing a user gesture.

Still unconfirmed:

- `--passkey=fido2`: the code path is tested, but no one has linked an account
  with a security key, because creating the passkey on one depends on what the
  phone's credential manager offers
- `--passkey=soft`: same, and it needs a credential registered against it,
  which WhatsApp provides no way to do
- iCloud Keychain through the browser bridge; only Google Password Manager has
  been tried
