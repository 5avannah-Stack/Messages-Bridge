# Decisions

## Settled by T

1. **A separate, open-source app** (Messages DECISIONS 39). WhatsApp, Signal and Instagram run on the person's phone in Messages Bridge, published under AGPL-3.0 at `github.com/5avannah-Stack/Messages-Bridge`, because their libraries are GPL-3.0 or AGPL-3.0 and bundling them would open Messages' source. Messages stays closed, keeps every screen and talks to this app on the phone. Telegram stays inside Messages on TDLib. Somebody with bridges on a server of their own has their chats there; this app is for everyone else, and is their standby when that server is down.
2. **Installed with Messages.** TStore lists it in the same folder as Messages; people install both.
3. **The contract** (`CONTRACT.md`). Messages binds one AIDL service, network-agnostic and modelled on bridgev2's provisioning, with stored events that survive either app being killed. Messages is trusted by its signing certificate: a `knownSigner` permission on API 31 and up, and a check in code on every call on all versions.
4. **One sentence.** The app's page is one true sentence about whether the chats reach Messages, and it changes when something
   is wrong (`OVERVIEW.md`, The page). It has no dock, since there is nothing to switch between.

## Open

- Whether the bridge hides WhatsApp's (and later Signal's and Instagram's) own notifications once Messages shows the same message. It doesn't now: the notification listener only reads which app posted.
- An opt-in "always connected" mode (a `remoteMessaging` foreground service) for people without the network's app on the phone. Not built.
- Encrypting each network's store at rest (SQLCipher or a Keystore-wrapped key). Android's file-based encryption covers a locked phone; a store copied off an unlocked, rooted phone would let someone read and send as the person.

## Defaults until told otherwise

- `android/contract` is MIT, not AGPL, so Messages can copy it without its source opening; it holds only interfaces and constants.
- Package `cz.teous.messages.bridge`, `minSdk` 29, with its own signing key.
- One branch, `main`, and full releases, since Messages' betas don't need a bridge beta yet.
- Next's phone look, as Messages. Next is a private kit without an open licence, so it isn't in this repo: the page draws the
  few pieces it needs itself (`ui/Look.kt`: the movement, sizes, colours and the light on a surface's edge), under the
  AGPL like the rest of the app.
- **Every store uses SQLite's own C code** (mattn/go-sqlite3), on phones and computers, so the tests run what people have. It's smaller than a Go translation of SQLite (about 2.4 MB a phone ABI), and that one is killed by Android's filter of system calls on x86_64 when the networks run as a program of their own. Stores the Go translation wrote open as they are.
- Media from history is fetched when it's opened, on every network; only live media downloads by itself. A linked device
  gets up to thousands of old messages at once, and fetching all their files would take the person's data and, on
  Instagram, look like a scraper. The networks' pointers to the files are kept with the messages instead (`later.go`).
- **History ahead of time** (`phone-apps`, Content is there when a screen opens). Each network's history is fetched in
  the background while it's connected, so Messages never waits on a network while the person scrolls. Instagram reads
  pages as its web client does, for the 20 most recent chats and back to 100 messages in the 10 most recent, 2 to 5
  seconds apart; WhatsApp asks the person's phone with whatsmeow's history sync request, up to 5 requests of 50
  messages a connection for the 10 most recent chats, back to 100 messages, since each request wakes the phone. Signal
  stays with the linking transfer: its servers keep no messages and it has no request for more (`OVERVIEW.md`).
- **Signal on signalmeow**, mautrix-signal's Go client, without its Matrix layer, rather than libsignal's Java bindings
  with a Signal service client. signalmeow is a whole client (linking, Signal's two sockets, sealed sender, groups,
  attachments, contact and storage sync, the history transfer) kept current with Signal's servers by whatsmeow's
  maintainer, so the connector is the same thin Go wrapper as WhatsApp's, in the same gomobile AAR and Go runtime.
  The Java route has libsignal's Android library but no maintained service client to go with it: Signal-Android's
  isn't published, and signal-cli's fork is unofficial and built for desktops, so the bridge would own the key stores,
  the receive loop and every protocol change. The cost: libsignal's Rust is cross-compiled for each ABI
  (`networks/libsignal.sh`, needing rustup, protoc, CMake and libclang), at the version mautrix-signal pins, and the
  release APK grows from 8.4 to 16.3 MB.
- **Instagram on instameow**, the Instagram client in mautrix-meta (`pkg/instameow`, with messagix's cookies, sockets
  and HTTP client), without its Matrix layer. mautrix-meta dropped messagix's Instagram mode in mid-2026 for this new
  client, so it is the maintained one. It still imports a few of mautrix-go's types (MPL-2.0), which get linked but
  aren't used here. The login takes the cookies of Instagram's own page, as Messages' server bridge does, rather than
  a password flow, so Instagram handles two-factor codes and checks itself. That page's "logged in" URL pattern needed
  a contract field (`LoginStep.waitForUrl`, contract version 2). The release APK grows from 16.3 to 20.8 MB.
- Signal links only by a QR code scanned with Signal on another phone (`OVERVIEW.md`, Signal), so the bridge's Signal
  serves accounts whose main phone isn't the one running Messages.
- **The desktop helper** (Messages DECISIONS 57; `DESKTOP.md`). `messages-standby` lets ConTacts desktop stand in for
  a person's own server of bridges on a computer: WhatsApp and Signal only (Instagram stays on the phone, since each extra session
  raises the chance Meta challenges the account), logging in by QR code, and a line protocol over standard input and
  output, so ConTacts stays closed source and the helper is its own AGPL program from this repo. On Windows it is built
  with llvm-mingw against libsignal's `x86_64-pc-windows-gnullvm` build, since Go's cgo can't link MSVC libraries.
- Staying connected (from the WhatsApp spike): wake on the network's own notification, a half-hourly catch-up, and connected while Messages is on screen; no permanent foreground service.
- **Notification access stays the person's tap, asked for as part of connecting a network.** Android gives it to an app
  without a tap only when the app is part of the system or the phone is managed by a company. A companion device
  (`CompanionDeviceManager`) would swap the settings page for two dialogs and needs a device that doesn't exist.
  The way without it is the networks' own push for linked clients, through Google's FCM: whatsmeow, signalmeow and
  instameow can each register a push address. It isn't built: whether a push arrives can only be proven with real accounts,
  and one more registration is one more thing Instagram may challenge.
- **Reactions** are one per person, as WhatsApp, Signal and Instagram have them (contract version 4). `react` waits for
  the network, unlike `send`: Messages shows the reaction at once and only needs to know when to take it back. A
  reaction taken back is kept as an empty one, so an older copy from a history sync can't return it.
- **Our changes to the server bridges are published by the merge, not by hand** (`server-bridges/release.sh`). A server
  builds its image from the public tag, so a change that isn't public can't run there. The whole changed source has a
  tag of its own, because patches alone aren't the source in the form one works on.
- **An edit or a delete is checked before it counts** (contract version 8). Signal's names its message by its sender, and
  Instagram's server decides, but WhatsApp hands every client whatever somebody sent. So an edit needs the message's own
  sender, and a delete them or, in a group, an admin, which WhatsApp checks. Without that anyone in a chat could rewrite
  what the person wrote. One that comes before its message, as history brings them, waits for it.
- **Who has read is kept per chat, not per message**: how far each person got. It is all three networks can say, and a
  group of a hundred doesn't store a hundred rows for each message.
- **Pictures wait for a connection, and are asked for once a day.** A list of chats wants dozens at once. Connecting a
  sleeping network for them, or asking for them again each time, would look like no app a person uses.
- **The bridge never shows the person online.** WhatsApp would then also say who is typing, but everyone would see the
  person online whenever the phone connects, and WhatsApp on their phone would stop notifying.
- **One program for every system** (`DESKTOP.md`, On a phone). The phone's bridge and the computer's helper did the same
  work twice, so each lacked what the other had. `messages-standby` now does all the phone's bridge does, and Android gets
  it as a program of its own inside the app that uses it: that app talks to it in the same lines as on a computer, and
  stays a separate work. Until such an app has proven itself on real phones, the Bridge's Android app stays as it is.
