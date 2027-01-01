# The contract between Messages and the bridge

Messages binds to the bridge's service and does everything through one AIDL interface, `IBridge`, and one callback,
`IBridgeListener`. Both live in `android/contract`, with the parcelables they pass and `BridgeContract.kt`'s names and
keys. That module is MIT-licensed and holds only interface definitions and constants, so Messages copies it unchanged
and stays free of the bridge's GPL code. Contract version: **7**.

It is network-agnostic and modelled loosely on mautrix bridgev2's provisioning API: networks offer login flows, a login
walks through steps, and each network's account has a bridge state. WhatsApp, Signal and Instagram all fit it; a network
differs only in its flows, its capabilities and the ids it uses.

## Binding and trust

Both apps have one maker and are signed with different keys, so neither can rely on a plain `signature` permission.

| | API 31 and up | API 29 and 30 |
|---|---|---|
| Service | `BridgeService`, guarded by `PERMISSION_BIND` | `LegacyBridgeService`, open to bind |
| Permission | `signature\|knownSigner`, `knownCerts` = Messages' release certificate | (knownSigner doesn't exist) |
| In code, every call | calling uid is `cz.teous.messages` and signed with `MESSAGES_CERT_SHA256` | the same |

Exactly one of the two services is enabled, by an API-level resource, and both answer `ACTION_BIND`. The code check runs on
every call either way, with `PackageManager.hasSigningCertificate`, which also accepts a key Messages rotates to. A
caller that fails it gets `SecurityException`.

Messages, before binding:

1. Requests `PERMISSION_BIND` in its manifest (`<uses-permission>`), and adds `<queries><package android:name="cz.teous.messages.bridge"/></queries>`.
2. Checks `BridgeContract.isGenuineBridge(packageManager)`, so another app can't take the package name while the bridge
   isn't installed.
3. Binds `BridgeContract.bindIntent()` with `BIND_AUTO_CREATE`.
4. Calls `info()` and stops if `contractVersion` is older than the methods it needs, or its own version is under
   `minClientVersion`.

In callbacks Messages may check that `Binder.getCallingUid()` is the bridge's uid.

## Calls

Calls block and may wait on the network, so Messages makes them off the main thread. Errors arrive as exceptions:
`SecurityException` (not Messages), `IllegalArgumentException` (unknown network, bad input such as a malformed number),
`IllegalStateException` (not logged in, no such login), `UnsupportedOperationException` (the network can't do it).

| Call | What it does |
|---|---|
| `info()` | Contract version, oldest supported client, app version, and from version 5 whether the bridge may see notifications (Notification access). |
| `networks()` | The networks this build offers: id, name, login flows, capabilities, largest media. |
| `accounts()` | One `AccountState` per network, logged in or not. |
| `startLogin(network, flowId)` | Starts a login and returns its first step. |
| `submitLogin(loginId, stepId, values)` | Answers a USER_INPUT or COOKIES step, one `String` per field id. Returns the next step. |
| `cancelLogin(loginId)` | Gives up a login. |
| `connect(network)` | Connects now, such as when Messages comes on screen. |
| `logout(network)` | Logs out on the network and wipes that account's data on the phone. |
| `chats(network, offset, limit)` | Chats, newest activity first. |
| `history(network, chatId, beforeTimeMs, beforeId, limit)` | One page of messages older than the anchor, newest first, and whether more exist. |
| `send(request)` | Queues a message, returns its `localId` at once; the outcome comes as a `TYPE_SEND` event. |
| `markRead(network, chatId, messageId)` | Read up to there, here and for the other side when the network allows. |
| `openMedia(network, chatId, messageId)` | A read-only `ParcelFileDescriptor` of the message's media once it's `MEDIA_READY`. While it's `MEDIA_AWAY` (version 7), as in messages from history, the call fetches it first and blocks for that, a minute or more on a slow network; `IllegalStateException` when it can't, and then `MEDIA_FAILED` says that nobody has the file any more. Each call waiting holds one of the bridge's binder threads, so ask for a few at a time. Messages copies it into its own storage. |
| `setListener(listener)` | The one listener; `null` clears it. A listener whose process dies is cleared. |
| `events(afterSeq, limit)` | Stored events after `afterSeq`, oldest first. |
| `ack(seq)` | Drops events up to and including `seq`. |
| `setStandby(network, standby)` | Version 3. Puts a network on standby for Messages' server bridge, or takes it off (Staying connected). |
| `react(network, chatId, messageId, emoji)` | Version 4. Gives a message the person's reaction, replacing the one before; `null` takes it back. Returns once the network has it, and throws `IllegalStateException` when it doesn't. |
| `message(network, chatId, messageId)` | Version 4. One message, such as the one a reply answers, or `null`. |
| `edit(network, chatId, messageId, text)` | Version 8, with `CAP_EDIT`. Changes the text of one of the person's text messages; a caption can't be changed. Returns once the network has it, and throws `IllegalStateException` when it doesn't take it. The time a network allows is the network's: WhatsApp 15 minutes, Signal a day, Instagram 15 minutes. |
| `deleteForEveryone(network, chatId, messageId)` | Version 8, with `CAP_DELETE`. Deletes one of the person's messages for everyone. Photos of one album are one message on Signal and Instagram, so they go together. WhatsApp allows it for about 2 days, Signal for a day, Instagram any time. |
| `people(network, chatId)` | Version 10. Who is in a group now, with its admins and the person themselves. It asks the network, which connects for it, and throws `IllegalStateException` when it can't. |
| `openPicture(network, id)` | Version 10. The picture of a chat, or of somebody by their `senderId`, as a read-only `ParcelFileDescriptor`, or `null` without one. It never connects a network that sleeps, since a list of chats asks for many at once: what was fetched before is there. The network is asked for each at most once a day, one at a time. |
| `setServerNetworks(networks)` | Version 6. The networks the person has on their own server, and whether it delivers each now (The person's own server). |

### Login

A login is a series of `LoginStep`s, as bridgev2's:

- `TYPE_USER_INPUT`: draw `fields` and `submitLogin` the values.
- `TYPE_COOKIES`: open `url` in a WebView with `userAgent`, let the person log in on the network's page, and once the
  page's URL matches `waitForUrl` (a regular expression; null means at once) and every required `CookieField` is there
  (a cookie on `domain`, a local-storage key or a request header), run `extractJs` if set and `submitLogin` them. Watch
  the URL on every navigation, including ones that don't load a page, since Instagram moves within the page. Clear the
  WebView's cookies and storage before and after.
- `TYPE_DISPLAY`: show `displayData` as a QR code (`DISPLAY_QR`) or a code to type on the other device (`DISPLAY_CODE`),
  or only the instructions (`DISPLAY_NOTHING`), and wait. The step changes by itself: a renewed QR code, success or
  failure arrive as `TYPE_LOGIN` events with the same `loginId`.
- `TYPE_COMPLETE`: logged in as `accountId`. `TYPE_FAILED`: `error` says why; start again.

Field names, descriptions and instructions are English fallbacks; Messages labels a step by its network, flow, step id and
field types, in the person's language.

WhatsApp offers `phone` (USER_INPUT for the number, then DISPLAY_CODE with the 8-character pairing code the person
types into WhatsApp under Linked devices) and `qr` (DISPLAY_QR, renewed every 20 seconds or so). Signal offers only
`qr` (DISPLAY_QR, an `sgnl://linkdevice` link renewed every 45 seconds), which Signal on another phone has to scan
(`OVERVIEW.md`, Signal). Instagram offers `cookies` (TYPE_COOKIES on Instagram's login page, with `waitForUrl`), then
TYPE_COMPLETE, or TYPE_FAILED with Instagram's reason, such as a check to pass in Instagram first.

### Sending

`send` copies the media out of the `ParcelFileDescriptor` before it returns, so Messages can close its end. Messages
shows the message as sending at once, then marks it sent or failed when the
`TYPE_SEND` event with its `localId` arrives. The sent message also comes back as a `TYPE_MESSAGE` event carrying that
`localId`. A send interrupted by the bridge being killed ends as `FAILED` when the bridge next starts.

## Events

Everything the bridge hears becomes an `Event` with a `seq` that grows across all networks and survives restarts. The
bridge stores each one until `ack` passes it, so nothing is lost while Messages isn't running. A stored event names what
changed; its chat, message or send is read when Messages reads the event, so it shows the latest state, and an event
whose data is gone (after a logout) is skipped. `seq` can therefore jump.

| Type | Set field | Meaning |
|---|---|---|
| `TYPE_ACCOUNT` | `account` | An account's state changed. |
| `TYPE_CHAT` | `chat` | A chat is new or changed (name, unread, last activity, and from version 8 how far the others have read: `seenMs`, `seenBy`). |
| `TYPE_MESSAGE` | `message` | A message arrived, live, from another device of the person's, or from history sync (`history`). |
| `TYPE_MEDIA` | `message` | A message's `mediaState` changed. |
| `TYPE_SEND` | `send` | A `send` ended. |
| `TYPE_READ` | `chatId`, `messageId` | The chat was read up to there on another device. |
| `TYPE_REACTION` | `message` | Version 4. The message's `reactions` changed: given, replaced or taken back, by anyone. |
| `TYPE_CHANGED` | `message` | Version 8. The message's text was edited (`editedMs`), or it was deleted for everyone (`deleted`), by anyone. A deleted one keeps only its sender and time. |
| `TYPE_TYPING` | `typing` | Version 8. Someone is writing, or stopped. Pushed to the listener only, with `seq` 0, and never stored. Nothing says when they just leave, so Messages ends it after a while by itself. WhatsApp never brings it: it tells only devices that show themselves online. |
| `TYPE_LOGIN` | `login` | A login's next step. Pushed to the listener only, with `seq` 0, and never stored, since a stale login step means nothing. |

Delivery:

- **Messages on screen:** it binds, sets a listener and gets events pushed as they happen. It acks what it has stored.
- **Messages not running:** the bridge sends `ACTION_EVENTS` to `cz.teous.messages` by package, with no extras. Messages'
  receiver binds (through its application context, or from a short job), reads `events(lastSeq, …)`, notifies, acks and
  unbinds. The broadcast carries nothing, so a spoofed one only makes Messages look. It comes at most every 2 seconds;
  what arrives in between is announced right after.
- **Messages has a listener but doesn't read:** Android freezes an app in the background, and pushes to it wait unread. When
  a push isn't acked within 5 seconds, or Messages dies with its listener set, `ACTION_EVENTS` follows.
- Messages keeps the last `seq` it stored and starts every read from it, so a repeat is harmless.

## Staying connected

The bridge holds a network's connection while Messages is bound with a listener, and for a short window after a wake:
the network's own app posting a notification (the bridge's notification listener), the periodic catch-up, or
`connect()`. Then it disconnects, and the account shows `SLEEPING`. There is no permanent foreground service.
Messages should unbind when it leaves the screen and its work is done, or the bridge stays connected.

### Notification access

The bridge's notification listener is what makes messages come at once, and Android lets only the person switch it on. No
permission, no install source and no companion device replaces that tap, so connecting a network isn't finished until
it's done. From version 5 `info().notificationAccess` says how it stands; read `contractVersion` first, since an older
bridge leaves it false.

1. After a login, and once for people already logged in, Messages opens `BridgeContract.notificationAccessIntent()`:
   Android's page with the bridge's switch (Android 10 has only the list of all apps).
2. While that page is up Messages asks `info()` again every second or so, and goes on by itself once it's true.
3. Some phones refuse the switch first ("Restricted setting", on Android 16 "App was denied access"). TStore marks its
   installs as coming from a store, which is enough where the phone lists no trusted installers
   (`/system/etc/sysconfig/enhanced-confirmation.xml`); a phone from Android 15 up that lists some refuses apps from any
   other. An APK opened from a browser or a file manager is refused from Android 13 up. Messages can't read which it is.
   When the person comes back with the access still off, Messages opens `BridgeContract.bridgeSettingsIntent()`, where the
   menu at the top right now has Allow restricted settings, and then the page from step 1 again. The menu item exists only
   after Android has refused once.

A network on standby (`setStandby`, kept across restarts until logout) stands in for the person's bridge on their own
server, which Messages uses while it works. It ignores the listener, the network app's notifications and the catch-up,
and connects only for `connect()`, a send, a reaction or a read receipt, and once 24 hours after it last connected, so a linked
device isn't unlinked and an ended session shows before Messages needs it. The status page says it's standing by.

## The person's own server

Some people already have a network on a server of their own, and the bridge would ask them to log in to something that works.
From version 6 Messages tells it which ones: `setServerNetworks` with every such network and whether the server delivers it
now. It says no account, name or number. Messages calls it each time it binds and whenever the answer changes, always with
the whole set, and with an empty one when the person has no server or signed out. While it doesn't know yet it doesn't call.
The bridge keeps the last answer across restarts. With an older Messages it knows of none, and its page is as without a server.

The bridge's page opens Messages with `BridgeContract.connectIntent(network)`: the page that connects that one network on
this phone. Messages goes back to the bridge's own page (its launcher activity) once the login is complete. The bridge asks
Android first whether the installed Messages answers the intent, and opens Messages' front page when it doesn't.

## Changing the contract

- **Adding** a method (at the end of `IBridge`), a field (at the end of a parcelable), a constant or an event type:
  raise `IBridge.VERSION`. Structured parcelables carry their size, so either app reads a newer or older parcelable,
  skipping fields it doesn't know and leaving missing ones at their defaults. A method the bridge doesn't have fails
  silently, which is why Messages checks `info().contractVersion` first.
- **Never** reorder, remove or retype a method or a field, or reuse a constant's value.
- **Breaking** changes get a new interface (`IBridge2`) and bind action beside the old ones, kept until every Messages in
  TStore uses the new one. `minClientVersion` lets the bridge send an old Messages to update.
- Version 2 added `LoginStep.waitForUrl`. Version 3 added `setStandby`. Version 4 added
  reactions (`Message.reactions`, `react`, `TYPE_REACTION`, `CAP_REACTIONS`), `message` and `CAP_REPLIES`, which says a
  network's sends take `replyToId`; before it, WhatsApp ignored one. Version 5 added `BridgeInfo.notificationAccess`,
  `BridgeContract.NOTIFICATION_LISTENER`, `notificationAccessIntent()` and `bridgeSettingsIntent()`. Version 6 added
  `setServerNetworks` with `ServerNetwork`, and `connectIntent()` with `ACTION_CONNECT` and `EXTRA_NETWORK`. Version 7
  added `Message.MEDIA_AWAY`, which an older Messages shows as a photo that isn't there, as it did before, and
  `Chat.serverId`. Version 8 added `edit`, `deleteForEveryone`, `CAP_EDIT`, `CAP_DELETE`, `TYPE_CHANGED` with
  `Message.editedMs` and `Message.deleted`, `TYPE_TYPING` with `Typing`, `Chat.seenMs` and `Chat.seenBy`, and what the
  newest message is, for the list: `Chat.lastKind`, `lastFromMe`, `lastDeleted`. Version 9 added `Message.link` with
  `LinkPreview`, the card the sender's app made for an address in the text. Version 10 added `people` with `Person`, and `openPicture`.
- A change lands in this repo and in Messages' copy (`android/app/src/main/aidl` and the Kotlin file) on the same day.
