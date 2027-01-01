# Messages Standby, the bridge as a program

`messages-standby` is the bridge's desktop form: a small command-line program that ConTacts desktop (closed source)
starts next to itself on Windows and macOS, so a computer can stand in for a person's own server of bridges when that can't be
reached (Messages DECISIONS 46 and 57). It carries WhatsApp and Signal only; Instagram stays on the phone, since every extra Instagram session raises the chance Meta challenges the account.

It is this repo's Go code (`networks/whatsapp`, `networks/signalbridge`) with a store and a line protocol around it,
built as its own executable and published under AGPL-3.0 here. ConTacts ships it beside its own binary and talks to it
only over the helper's standard input and output, so ConTacts' code stays closed: the two are separate programs.

The same program is built for Android too, with Instagram in it, for an app that carries it on a phone (On a phone,
below). Everything here holds there as well, except where that section says otherwise.

Each computer links as its own linked device, like the phone's standby: never a copy of the server's session, since the
server's bridge can keep running while nobody reaches it. WhatsApp allows four linked devices, and a server, a phone
and two computers use all four.

## Running

```
messages-standby --data <folder> [--phone]
```

`<folder>` is ConTacts' app data folder plus `standby` (`%APPDATA%\cz.teous.contacts\standby`,
`~/Library/Application Support/cz.teous.contacts/standby`). Each network keeps its store in a subfolder
(`whatsapp/`, `signal/`) and the helper keeps its chats, messages and settings in `standby.db`. The folder holds the
devices' keys: whoever copies it can read and send as the person, so it lives only in the user's own app data, never in a
synced or backed-up folder.

One helper runs per computer user. A second start on the same folder exits at once with code 3 (a lock file,
`standby.lock`). The helper exits with code 0 when its standard input closes, after giving requests still running up
to 3 seconds to answer, so it never outlives ConTacts. Bad arguments exit with 2, anything else that stops it starting
with 1. `--version` prints the version. It never logs message text, numbers or names; its log goes to standard error,
which ConTacts writes to its own log.

## The protocol

One JSON object per line, UTF-8, in both directions.

ConTacts sends requests: `{"id": 1, "method": "accounts", "params": {...}}`. The helper answers each with
`{"id": 1, "result": ...}` or `{"id": 1, "error": {"code": "not_logged_in", "message": "..."}}`, in any order, and
pushes events with no `id`: `{"event": "chat", "data": {...}}`.

Error codes: `bad_request`, `unknown_network`, `not_logged_in`, `unsupported`, `offline`, `gone`, `internal`. A line that
isn't JSON is answered with `"id": null` and `bad_request`; an unknown method with `unsupported`.

### Methods

| Method | Params | Result |
|---|---|---|
| `info` | | `{"version": "0.6.0", "protocol": 4, "networks": ["whatsapp", "signal"]}`, on a phone with `"instagram"` |
| `accounts` | | `[Account]`, one per network, linked or not |
| `startLogin` | `{network, phone, cookies}` | `LoginStep`. With neither `phone` nor `cookies` it is a QR code, or for Instagram the page to log in on. `phone`, the account's own number as international digits, asks WhatsApp for a code to type into WhatsApp on that phone. `cookies`, an object of names and values from Instagram's page, signs in to Instagram and answers once that is done. `unsupported` for a network without that way |
| `cancelLogin` | `{network}` | `null` |
| `logout` | `{network}` | `null`; logs out on the network and wipes that network's data. `offline` means it was wiped here but the network wasn't told: remove the linked device on the phone |
| `setStandby` | `{network, standby}` | `null`; kept across restarts until logout. Off by default |
| `connect` | `{network}` | `null`; connects now and stays connected while not on standby |
| `chats` | `{network, offset, limit}` | `[Chat]`, newest activity first |
| `message` | `{network, chat, messageId}` | `Message`, or `null` for one that isn't here |
| `history` | `{network, chat, beforeMs, beforeId, limit}` | `{"messages": [Message], "more": bool}`, newest first, older than the anchor; `beforeMs` and `beforeId` omitted (or 0 and empty) for the newest page |
| `send` | `{network, chat, text, localId, replyTo, file}` | `null` at once; the outcome comes as a `send` event. `localId` is required and unique per network. `replyTo` is the id of the message it answers, if any. `file` is `{path, kind, mime, name, seconds}`, with kind `image`, `video`, `audio`, `voice` or `file` and `text` as its caption; the file at `path` has to stay until the `send` event, and the helper keeps a copy of its own |
| `react` | `{network, chat, messageId, emoji}` | `null` once the network has it, in place of the person's reaction before it; an empty `emoji` takes that one back. `offline` when the network can't be reached within 30 seconds |
| `edit` | `{network, chat, messageId, text}` | `null` once the network has it. Only the person's own text messages; a caption answers `unsupported`. An error when the network doesn't take it, such as once the time it allows is over |
| `delete` | `{network, chat, messageId}` | `null` once the network has it: one of the person's messages is deleted for everyone, with the rest of its album on Signal |
| `media` | `{network, chat, messageId}` | `{path, mime}`: the message's file in the helper's folder, to read and never to change. One that isn't here is fetched first, which takes as long as the network does. `gone` when nobody has it any more, or the message came before the helper kept where its file is |
| `people` | `{network, chat}` | `[Person]`, who is in a group now. It asks the network, connecting it first; `offline` when that takes over 30 seconds, `bad_request` for a chat that isn't a group |
| `picture` | `{network, id}` | `{path}`: the picture of a chat, or of somebody by their `sender`, in the helper's folder, to read and never to change; `""` without one. It never connects a network that sleeps, and then gives the one from before. The network is asked for each at most once a day, one at a time |
| `markRead` | `{network, chat, messageId}` | `null` |
| `listen` | `{on}` | `null`. Only with `--phone`: while it's on, every network that isn't on standby stays connected. Off at each start |
| `wake` | `{network, seconds}` | `null`; stays connected that long from now, 300 at most, as when the network's own app on the phone got something. One on standby skips it, unless it hasn't been connected for 24 hours |
| `catchUp` | | `true` once every network has connected and nothing came for 15 seconds, after 90 seconds at most; `false` at once when there is none to connect. Skips standby as `wake` does |
| `events` | `{seq, limit}` | `[{seq, event, data}]`: the events after `seq` that wait to be confirmed, oldest first, each with what it names as it is now. Empty means no more. Only with `--phone` |
| `ack` | `{seq}` | `null`; every event up to `seq` is confirmed and forgotten |

Logging in on a computer is by QR code only: WhatsApp's QR is scanned with WhatsApp on the person's phone (Linked devices →
Link a device), Signal's with Signal on their phone. Both renew themselves while waiting. `startLogin` on a linked
network answers `bad_request`. A new link stays connected for 5 minutes at least, for the history that follows.

`limit` is 50 when omitted, at most 500. `connect`, `send` and `markRead` answer `not_logged_in` for a network that
isn't linked; `markRead` answers `bad_request` for a message the helper doesn't have.

### Types

```
Account   {network, linked, accountId, name, phone, state, error, standby, connected}
          state: "logged_out" | "connecting" | "connected" | "sleeping" | "bad_credentials" | "transient_disconnect"
LoginStep {network, type: "qr" | "code" | "cookies" | "complete" | "failed", qr, code, page, error}
          page: {url, done, cookies: [{name, domain, required}]}, or null
Chat      {network, id, name, group, phone, handle, serverId, lastMs, unread, endToEnd, preview, previewFromMe,
           previewKind, seenMs, seenBy}
Message   {network, chat, id, sender, senderName, senderPhone, fromMe, timestamp, kind, text, replyTo, history,
           localId, mime, fileName, size, seconds, media, reactions, edited, deleted, link}
          kind: "text" | "image" | "video" | "audio" | "voice" | "file" | "sticker" | "other"
          media: "" | "ready" | "away" | "gone"
Reaction  {sender, senderName, fromMe, emoji, timestamp}
Link      {url, title, text, image}, or null
Person    {id, name, phone, admin, me}
```

Phone numbers (`Account.phone`, `Chat.phone`, `Message.senderPhone`) are international digits without `+`, as the
networks give them. `Account.accountId` is WhatsApp's JID, Signal's ACI or Instagram's id; `Account.name` is Instagram's
`@name` and empty for the other two, which don't tell a linked device its own name. `Chat.preview` is the newest message's text, or its kind (such as
`image`) when it has none, `"deleted"` for one deleted for everyone, `""` before any message, and `previewFromMe` says who sent it.
`Chat.previewKind` is that message's kind or `"deleted"`, which tells a photo from a text that says "image"; it is `""` for a
preview kept before 0.5.0. `Chat.handle` is the other person's name on Instagram, and `Chat.serverId` what a bridge on a server
calls the chat where that isn't `id` (Instagram only). Empty strings stand for missing values throughout. WhatsApp's "replaced" (another client took the session) and Signal's fatal errors show
as `transient_disconnect` with the reason in `error`; a network that ends the link shows as `bad_credentials` until
`logout`.

`Message.media` says where its file is: none at all (`""`, also a message a helper before 0.3.0 kept), saved here
(`ready`), to be fetched by `media` (`away`), or lost (`gone`). A live file downloads by itself, and a `messageChanged`
event says when it's here. Several photos sent together are a message each, as on the phone (`OVERVIEW.md`).

With `cookies`, the person logs in on `page.url` in the app's own web view. Once the page's address matches `page.done`, a
regular expression, the app reads the cookies named there and passes them to `startLogin`.

`Message.edited` is when its text was last changed, in ms, or 0. A `deleted` one keeps only its sender and time.

`Message.link` is the card the sender's app made for an address in the text, so showing it asks no website. `image` is a small
JPEG in base64, from WhatsApp alone: Signal's is a file of its own, which isn't fetched. An edit takes the card away.

`Chat.seenMs` is how far someone else has read the person's messages, as a message's time, and 0 while nobody has.
`Chat.seenBy` names who has read the newest of those, where a name is known.

`Message.reactions` lists one per person, oldest first. `senderName` is the name its sender last wrote under in that chat,
and `sender` is empty for the person's own.

### Events

| Event | Data | Meaning |
|---|---|---|
| `account` | `Account` | An account's state or standby flag changed. |
| `login` | `LoginStep` | A login's next step: a renewed QR code, `complete` or `failed`. |
| `chat` | `Chat` | A chat is new or changed. |
| `message` | `Message` | A message arrived, live, from another of the person's devices, or from history (`history: true`). A live one is followed by its chat's `chat` event. |
| `messageChanged` | `Message` | Something about a message it already has changed: `changed` in it says what, `"reactions"`, `"media"`, `"text"` or `"deleted"`. |
| `typing` | `{network, chat, sender, senderName, typing}` | Someone is writing, or stopped. Nothing says when they just leave, so the client ends it after a while by itself. Only Signal tells; WhatsApp does only for a device that shows itself online. |
| `send` | `{localId, network, chat, id, ok, error}` | A `send` ended. A sent text first comes back as a `message` with `fromMe: true` and its `localId`, then its chat's `chat` event with the new `lastMs` and preview, as on the phone (`CONTRACT.md`, Sending). A send that can't connect within 30 seconds ends with `error: "offline"`; one the helper was stopped in the middle of ends with `"interrupted"` when it next starts. |
| `read` | `{network, chat, messageId}` | Read up to there on another device. |

The helper keeps everything it hears in `standby.db`, so ConTacts reads `chats` and `history` after a restart; events
are not replayed there.

## Staying connected

As on the phone (`CONTRACT.md`, Staying connected): a network on standby connects only for `connect`, a send or a read
receipt, and once every 24 hours after it last connected, so a linked device isn't unlinked and an ended session shows
before it's needed; then it disconnects again 2 minutes after the last of them. A network off standby stays connected
while the helper runs, and a connect that fails is retried every 30 seconds. A keepalive that can't connect, such as
while the computer is offline, is tried again an hour later. ConTacts decides which, by the same rules as Messages
(`Standby.kt`, `Route.kt` in Messages).

## On a phone

With `--phone` the program is made for an app that Android may stop at any moment, and for a battery:

- **Nothing connects by itself.** A network connects while the app listens (`listen`), for a while after a `wake`, for a
  `catchUp`, and for what the app asks for, a minute from the last request. Only what stands under Staying connected
  about standby and the 24 hours holds here too.
- **Events wait until the app confirms them.** Each pushed event has a `seq`, except `login` and `typing`, which mean
  nothing later. At its start the app reads `events` from the last `seq` it has dealt with, and sends `ack` once it has
  dealt with them, so a message that came just before the app was stopped still rings. An event names what happened and
  not how it was: one about a message changed since arrives with the message as it is now. A logout takes the
  network's waiting events with it.
- **Instagram is in it,** since the phone is where its one session lives. A computer's build has no Instagram.

The app starts the program from its own native libraries, where Android allows programs to run (`useLegacyPackaging`, so
they are unpacked), under the name `libmbridge.so`. It ends with the app, as it does on a computer when its input closes.

## Building

`networks/cmd/messages-standby`. Windows x64 and macOS, each built natively on its own system, since Signal's
package links libsignal's Rust library through cgo (`networks/libsignal.sh`, the host target). The output is named for
Tauri's sidecar convention, `messages-standby-<target-triple>[.exe]`, by the triple ConTacts is built for, and
attached to this repo's release as well as copied into ConTacts' `desktop/src-tauri/binaries/` for its installer.

**Windows.** Go's cgo links with a MinGW compiler, so libsignal is built for `x86_64-pc-windows-gnullvm` with
[llvm-mingw](https://github.com/mstorsjo/llvm-mingw)'s clang, and the helper is linked statically: it needs only
Windows' own DLLs. It is still named `messages-standby-x86_64-pc-windows-msvc.exe`, the triple of ConTacts' Windows
build, which is what Tauri looks for. In Git Bash, with Go, rustup, llvm-mingw, CMake, Ninja and protoc on `PATH`,
`PROTOC` set, and `LIBCLANG_PATH` and `BINDGEN_EXTRA_CLANG_ARGS="-resource-dir <llvm-mingw>/lib/clang/<version>"` for
bindgen:

```sh
cd networks && ./libsignal.sh host
CC=x86_64-w64-mingw32-clang go build -trimpath -ldflags "-s -w -extldflags=-static" \
    -o messages-standby-x86_64-pc-windows-msvc.exe ./cmd/messages-standby
```

**macOS.** ConTacts' Mac app is universal, so the helper should be too: `messages-standby-universal-apple-darwin`,
arm64 and x86_64 joined with `lipo`, or arm64 only if libsignal won't build for x86_64 there.

**Android.** `networks/program.sh` builds it for a phone's processors and writes `SHA256SUMS` beside them. It needs
libsignal for each target first:

```sh
cd networks && ./libsignal.sh aarch64-linux-android x86_64-linux-android
./program.sh <out> arm64-v8a x86_64
```

A release holds them as `messages-standby-<version>-android-<abi>.so` with their `SHA256SUMS`, next to the computers'
programs of the same version. An app takes its files from there by their checksum, renames them to `libmbridge.so` and
never builds them. Only SQLite's own C code starts inside an app on Android 10 and later: the Go port of it asks the
system for things apps aren't allowed there, and the program is stopped.
