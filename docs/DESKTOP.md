# Desktop standby helper

`messages-standby` is the bridge's desktop form: a small command-line program that ConTacts desktop (closed source)
starts next to itself on Windows and macOS, so a computer can stand in for T's server bridges when the server can't be
reached (Messages DECISIONS 46 and 57). It carries WhatsApp and Signal only; Instagram stays on the phone (T,
2026-12-04), since every extra Instagram session raises the chance Meta challenges the account.

It is this repo's Go code (`networks/whatsapp`, `networks/signalbridge`) with a store and a line protocol around it,
built as its own executable and published under AGPL-3.0 here. ConTacts ships it beside its own binary and talks to it
only over the helper's standard input and output, so ConTacts' code stays closed: the two are separate programs.

Each computer links as its own linked device, like the phone's standby: never a copy of the server's session, since the
server's bridge keeps running when only its tunnel is down. WhatsApp allows four linked devices; T's server, phone, PC
and Mac use all four.

## Running

```
messages-standby --data <folder>
```

`<folder>` is ConTacts' app data folder plus `standby` (`%APPDATA%\cz.teous.contacts\standby`,
`~/Library/Application Support/cz.teous.contacts/standby`). Each network keeps its store in a subfolder
(`whatsapp/`, `signal/`) and the helper keeps its chats, messages and settings in `standby.db`. The folder holds the
devices' keys: whoever copies it can read and send as T, so it lives only in the user's own app data, never in a
synced or backed-up folder.

One helper runs per computer user. A second start on the same folder exits at once with code 3 (a lock file,
`standby.lock`). The helper exits when its standard input closes, so it never outlives ConTacts. It never logs message
text, numbers or names; its log goes to standard error, which ConTacts writes to its own log.

## The protocol

One JSON object per line, UTF-8, in both directions.

ConTacts sends requests: `{"id": 1, "method": "accounts", "params": {...}}`. The helper answers each with
`{"id": 1, "result": ...}` or `{"id": 1, "error": {"code": "not_logged_in", "message": "..."}}`, in any order, and
pushes events with no `id`: `{"event": "chat", "data": {...}}`.

Error codes: `bad_request`, `unknown_network`, `not_logged_in`, `unsupported`, `offline`, `internal`.

### Methods

| Method | Params | Result |
|---|---|---|
| `info` | | `{"version": "0.2.0", "protocol": 1, "networks": ["whatsapp", "signal"]}` |
| `accounts` | | `[Account]`, one per network, linked or not |
| `startLogin` | `{network}` | `LoginStep` |
| `cancelLogin` | `{network}` | `null` |
| `logout` | `{network}` | `null`; logs out on the network and wipes that network's data |
| `setStandby` | `{network, standby}` | `null`; kept across restarts until logout |
| `connect` | `{network}` | `null`; connects now and stays connected while not on standby |
| `chats` | `{network, offset, limit}` | `[Chat]`, newest activity first |
| `history` | `{network, chat, beforeMs, beforeId, limit}` | `{"messages": [Message], "more": bool}`, newest first |
| `send` | `{network, chat, text, localId}` | `null` at once; the outcome comes as a `send` event |
| `markRead` | `{network, chat, messageId}` | `null` |

Logging in on a computer is by QR code only: WhatsApp's QR is scanned with WhatsApp on T's phone (Linked devices →
Link a device), Signal's with Signal on his phone. Both renew themselves while waiting.

### Types

```
Account   {network, linked, accountId, name, phone, state, error, standby, connected}
          state: "logged_out" | "connecting" | "connected" | "sleeping" | "bad_credentials" | "transient_disconnect"
LoginStep {network, type: "qr" | "complete" | "failed", qr, error}
Chat      {network, id, name, group, phone, lastMs, unread, endToEnd}
Message   {network, chat, id, sender, senderName, senderPhone, fromMe, timestamp, kind, text, replyTo, history,
           localId}
          kind: "text" | "image" | "video" | "audio" | "voice" | "file" | "sticker" | "other"
```

Media is not shown yet: a message with media arrives with its kind and caption, and ConTacts shows the kind's label.

### Events

| Event | Data | Meaning |
|---|---|---|
| `account` | `Account` | An account's state changed. |
| `login` | `LoginStep` | A login's next step: a renewed QR code, `complete` or `failed`. |
| `chat` | `Chat` | A chat is new or changed. |
| `message` | `Message` | A message arrived, live, from another of T's devices, or from history (`history: true`). |
| `send` | `{localId, network, chat, id, ok, error}` | A `send` ended. |
| `read` | `{network, chat, messageId}` | Read up to there on another device. |

The helper keeps everything it hears in `standby.db`, so ConTacts reads `chats` and `history` after a restart; events
are not replayed.

## Staying connected

As on the phone (`CONTRACT.md`, Staying connected): a network on standby connects only for `connect`, a send or a read
receipt, and once every 24 hours after it last connected, so a linked device isn't unlinked and an ended session shows
before it's needed; then it disconnects again after 2 minutes. A network off standby stays connected while the helper
runs. ConTacts decides which, by the same rules as Messages (`Standby.kt`, `Route.kt` in Messages).

## Building

`networks/cmd/messages-standby`. Windows x64 on Teodor-PC and macOS arm64 on T's MacBook, each natively, since
Signal's package links libsignal's Rust library through cgo (`networks/libsignal.sh`, the host target). The output is
named for Tauri's sidecar convention, `messages-standby-<target-triple>[.exe]`, and attached to this repo's release
as well as copied into ConTacts' `desktop/src-tauri/binaries/` for its installer.
