# Overview

Messages Bridge runs WhatsApp, Signal and Instagram on the person's own phone and serves their chats to Messages. It has
no inbox of its own: Messages binds to its service, logs in through it, reads chats and history from it and sends
through it (`CONTRACT.md`). The bridge's one page says in a sentence whether the chats reach Messages.

## How it fits together

- **`BridgeService`** (`LegacyBridgeService` on API 29 and 30) is what Messages binds. Every call passes `CallerCheck`
  (Messages' package and certificate), then goes to the hub.
- **`Hub`** is the core, the same for every network. It owns each network's store and connector, turns what connectors
  report into stored events, pushes them to Messages' listener or wakes Messages with a broadcast, queues sends, and
  decides when a network stays connected.
- **A connector** (`Connector`) speaks one network's protocol and nothing else: login steps, connect, send, read
  receipts, logout. It reports chats, messages, media and state to the hub through `ConnectorSink`. A network registers
  its connector in `Networks`.
- **Storage per network:** everything a network has lives in `noBackupFilesDir/networks/<id>/`: the connector's own
  state (keys, sessions), `bridge.db` with chats, history and sends, `media/` and `outbox/`. Logging out deletes the
  folder. `events.db` beside it holds the unacked events of all networks. Nothing is backed up or moved to a new phone
  (`data_extraction_rules.xml`): the folder holds keys that would let anyone read and send as the person.
- **The page** (`StatusActivity`, below) says whether the chats reach Messages, and leads to the one thing that's missing
  when they don't. Logging in happens in Messages.

## The page

One sentence that is always true, such as "WhatsApp, Signal and Instagram reach Messages at once", with one button at the
foot and the source code beside it (`ui/`). `answer()` works it out from the hub's accounts and standby networks, what Messages said of the person's own server, whether
Messages is installed and the real one, the notification access and the phone's internet; nothing else decides what the page says.

- **"At once"** is said only of a network that is logged in and in no trouble, with Messages here and the access on. Without
  the access it's "only every half hour". Networks on standby, without a connection, failing or logged out by the network
  each get a sentence of their own beside it.
- **Offline:** a sleeping network doesn't notice that the phone lost its internet, so the page watches that itself while it's open
  (`InternetWatch`) and says the phone is offline instead.
- **A network on the person's own server** (`Hub.server`, from Messages) is never said to be missing: it arrives through the
  server, and the page says that connecting it here too keeps it coming when the server is down. While the server doesn't
  deliver it, the page says that, and that this phone can.
- **One step at a time,** by what blocks first: Messages itself (from TStore, also when the copy here isn't the real one), a login the
  network ended, a network the server doesn't deliver, the notification access. Only for these is the button white. After them
  come the steps that only make a backup, with a dark button: a network that is only on the server, then the access for those on
  standby. Signal is the last to be offered, since its code has to be scanned from another screen.
- **A login's button** opens Messages on the page that connects that one network, and Messages comes back when it's done. A
  Messages without that page (from before contract version 6) opens as it is, and the page says to log in there.
- **The access** opens Android's page with the bridge's switch and comes back by itself once it's on. Whoever comes back with it
  still off, on Android 13 and up, is offered the bridge's app page, whose menu has "Allow restricted settings" when Android
  has refused the switch, and from there the switch again (`AccessVisit`). Where Android tells the app whether it refused,
  that decides.
- **A name in the sentence** opens that network's card: who is logged in and how the network stands. Networks nobody has logged
  in to stand under the sentence.

## Staying connected

No permanent foreground service. A network connects:

- while Messages holds a listener (Messages on screen);
- for 45 seconds from each notification the network's own app on the phone posts (`NetworkNotifications`, a notification
  listener the person allows from Messages or on the page), and once when Android binds the listener, for
  notifications that are up already. The bridge reads only which app posted, never the text;
- for up to 90 seconds every half hour, when the phone is online (`CatchUp`, WorkManager), until every network is up and
  nothing came for 15 seconds, to catch what no notification announced;
- for a minute after `connect()`, a send or a read receipt, and five minutes after a login (history sync).

Otherwise it disconnects and shows as asleep. Muted chats wait for the catch-up.

The phone stays awake for each of these windows (a wake lock that ends by itself). Without it a phone in a pocket suspends
seconds after the notification, hears nothing, and resumes later with a dead socket that still counts as connected. A
network's connects and disconnects run one after the other, and a first connection that fails is tried again for as long as
the window lasts. A message on its way when a window ends isn't lost: WhatsApp and Signal keep it until it's
acknowledged, and Instagram replays from the saved position, so it comes with the next window.

Messages is told of new events by its listener or by a broadcast (docs/CONTRACT.md, Events), at most every 2 seconds, and
what falls in between is announced right after.

A network Messages put on standby (`setStandby`, docs/CONTRACT.md) stands in for the same account's bridge on the
person's own server: it ignores Messages' listener, the network app's notifications and the catch-up, and connects only
for `connect()`, a send or a read receipt, and once 24 hours after it last connected (`Hub.KEEPALIVE_MS`), so WhatsApp
or Signal never unlinks it and an ended Instagram session shows before it's needed. The flag and the last connection
time live in the network's folder, so they survive a restart and logout clears them. The page says it stands by.

History is fetched ahead of time, while a network is connected, never when the person scrolls (`phone-apps`, Content
is there when a screen opens): each connection runs one short pass per network, paced, that stops when the bridge
disconnects and carries on at the next connection. Messages reads it from the bridge's store with `history()`.

**Older photos, videos and files** come when they're opened, not with the history, which can name thousands of them. Each
message keeps what its network takes to fetch its file later (`source` in the Go networks' events, each package's
`later.go`; it never leaves the bridge), its `mediaState` is `AWAY`, and `openMedia` fetches it, keeps it and answers. A live
file that failed to download is asked for the same way. Fetches run on the asking call's own thread, so a slow one holds up
no send. Where each network's file is:

- WhatsApp's servers keep a file for some weeks. After that the bridge asks the person's phone to put it there again, as
  WhatsApp's own linked devices do, and waits up to 45 seconds for it.
- Signal's servers keep a file for 45 days, and no device can be asked for it again.
- Instagram's addresses run out after some days. The bridge reads the chat again for new ones, once for everything on those
  pages, back to the 100 messages it keeps.

## WhatsApp

A linked device on [whatsmeow](https://github.com/tulir/whatsmeow), as in Messages' spike
(`docs/spikes/wa-phone-bridge.md` there). The package `networks/whatsapp` wraps it, and `WhatsAppConnector` speaks to
it. Events cross as JSON (`events.go`, `WhatsAppEvents.kt` and `GoEvents.kt`, which reads the chats and messages of
every Go network).

- **Login:** `phone` asks for the number, then shows the 8-character code the person types into WhatsApp under Linked
  devices; `qr` shows a QR code that renews until scanned. The device shows in WhatsApp as "Chrome (Linux)" from
  "Messages".
- **Receiving:** text, images, video, audio, voice notes, files and stickers, with replies' targets. Live media
  downloads to `media/` after its message. Reactions come live and with
  history, and so do edits and deletes. WhatsApp leaves it to the receiver whether an edit or a delete is from someone who
  may make it, so the hub checks that (`Change.fits`, and `change.fits` in the helper). Who is typing isn't shown:
  WhatsApp says it only to a device that shows itself online, which would also show the person online to everyone.
  A person's chat takes their contact or push name.
- **History:** WhatsApp sends a linked device its history once, right after pairing: chats with their unread counts and
  recent messages. For more, the bridge asks the person's phone, the way WhatsApp Web does (`backfill.go`, whatsmeow's
  history sync request): on each connection, once history syncs have been quiet for 10 seconds, up to 5 of the 10 most
  recent chats that hold fewer than 100 messages each get one request for the 50 before their oldest, 4 to 8 seconds
  apart. Each request wakes the phone with a push. The phone answers when it's online, often at a later connection;
  an unanswered request is repeated after 6 hours, at most 3 times, and an answer with nothing older ends that chat's
  history.
- **Sending:** text, replies (which carry the text they answer, as WhatsApp wants), reactions, and images, video,
  audio, voice notes and files up to 100 MB. WhatsApp doesn't echo what this device
  sends, so the connector adds the sent message to history itself.
- **Read:** read receipts go out for others' messages; reads on the person's other devices clear the chat here.
- **Store:** whatsmeow's keys and sessions in `wa.db` (SQLite), in the network's folder, with the
  bridge's `bridge_history`: each chat's oldest message, message count and pending requests.

## Signal

A linked device on signalmeow, the Signal client inside [mautrix-signal](https://github.com/mautrix/signal), used
without its Matrix layer (`DECISIONS.md`, Signal). The package `networks/signalbridge` wraps it, and `SignalConnector`
speaks to it, the same way as WhatsApp. signalmeow does Signal's cryptography through libsignal, Signal's Rust library,
which `networks/libsignal.sh` builds for each ABI at the version mautrix-signal needs
(`signalbridge/libsignal.version`).

- **Login:** `qr` only, as Signal allows. Messages shows the code and the person scans it with Signal on their phone,
  under Settings › Linked devices › Link a new device. The code renews every 45 seconds, up to 20 times. The device
  shows in Signal as "Messages".
  **Limitation:** the code has to be scanned by Signal on another phone. Signal on the phone that shows the code can't
  scan its own screen, and its `sgnl://linkdevice` link drops the code it carries. So a person whose Signal account
  lives on this same phone can't link it here; the bridge's Signal is for an account whose main phone is a different
  one.
- **History:** while linking, Signal asks the person whether to transfer their message history. If they agree, the
  phone uploads an archive, and the bridge waits for it (up to an hour, while connected) and adds each chat's newest
  1,000 messages as history. If they don't, chats start with what arrives live. That
  archive is the only history a linked device ever gets: Signal's servers keep no messages once delivered, and Signal
  has no request to the phone for more, so there is nothing to fetch later.
- **Receiving:** text, long texts (over 2 KiB, which Signal sends as an attachment), images, video, audio, voice notes,
  files and stickers, with replies' targets. A message with several attachments arrives as one message per attachment,
  the text on the first. Contacts, polls and payments show as a line saying what they are. Reactions come live and with the
  history archive, edits, deletes and who is typing live. Signal gives an edited message a new time and names it by
  that from then on, so `versions.go` keeps which message each edit is of, and a message keeps one id here. Calls and
  view-once opens are skipped for now. A person's chat takes their name from the person's contacts or their
  Signal profile; a group its title.
- **Sending:** text, replies, reactions, and images, video, audio, voice notes and files up to 100 MB. Signal plays voice notes only
  as AAC, so a voice note in another format arrives as audio. Signal doesn't echo what this device sends, so the
  connector adds the sent message to history itself.
- **Read:** reading up to a message sends read receipts to each sender for every unread message before it; the bridge
  keeps the others' unread messages in `bridge_unread` for that. Reads on the person's other devices clear the chat
  here.
- **Store:** signalmeow's keys, sessions and contacts in `signal.db`, in the network's folder.

## Instagram

The person's own Instagram web session on instameow, the Instagram client inside
[mautrix-meta](https://github.com/mautrix/meta), used without its Matrix layer (`DECISIONS.md`, Instagram). The
package `networks/instagram` wraps it, and `InstagramConnector` speaks to it. Instagram's DMs aren't end-to-end
encrypted: Meta removed the opt-in encryption on 8 May 2026, so the chats show as not encrypted.

- **Login:** `cookies`. Messages opens Instagram's login page (`https://www.instagram.com/accounts/login/`) in its
  WebView, where Instagram itself handles two-factor codes and checks, and once the page reaches the inbox or feed
  (`waitForUrl`) sends its cookies: `sessionid`, `csrftoken` and `ds_user_id`, and `rur`, `shbid`, `shbts`, `mid` and
  `ig_did` when set, the same as Messages' server bridge. The bridge checks them by loading the inbox once.
- **Chats:** the inbox's first page arrives at login, with each person's name and handle or each group's title. A chat
  first heard of later is looked up when its first message comes.
- **History:** Instagram gives a web session no messages, so the bridge reads them as Instagram's web client does, a
  page of 20 at a time (`backfill.go`). Each connection reads the inbox's first page (skipped when it was read in the
  last two minutes, as right after a login); each of the 20 most recent chats that's new or has activity newer than the
  newest message here gets its newest page, then the 10 most recent get older pages until each holds 100 messages, as
  Messages' server bridge keeps. Requests go one at a time, 2 to 5 seconds apart at random.
- **News in those pages:** the socket replays what came during a sleep, except when Instagram asks for a resnapshot or the
  saved position is over a day old; it then starts from now, and the missed messages are only in the chats' pages. So a
  message in a chat's newest page that is newer than what the bridge has, and than what the person has read elsewhere, is
  reported live, with its media, and pages are read back until they meet what the bridge has, at most 100 messages. In a
  chat never read before, that is what is newer than the inbox was at the login. WhatsApp and Signal need nothing like it:
  their servers keep each message for a linked device until it's delivered, and history sync brings only older ones.
- **Receiving:** text, photos, videos, voice notes, GIFs and stickers, and replies' targets. An album arrives as one
  message per photo and video, as on Signal; a reaction or reply to any of them goes to the whole album, which is one message
  for Instagram. View-once photos and videos stay in Instagram; shared posts, reels
  and links show as a line with their title and link. Reactions come live and with
  history; edits, unsends and who is typing come live. Group changes are skipped.
- **Sending:** text, replies, reactions, photos, videos and voice notes up to 100 MB; audio goes as a voice note, files can't go
  (Instagram doesn't take them), and a caption follows the media as its own text. Instagram echoes what this device
  sends; the hub keeps the connector's own copy.
- **Read:** reading up to a message tells Instagram (and so the other side); reads on the person's other devices clear
  the chat here.
- **Logout** forgets the session on the phone. Instagram keeps it until it expires or the person ends it under
  Accounts Center › Password and security › Where you're logged in, as with mautrix-meta.
- **Store:** the session's cookies, the client's position in Instagram's event stream, each thread's three ids
  (Instagram's calls each want a different one) and how far its history has been read (`bridge_backfill`) in
  `instagram.db`, in the network's folder.

## Desktop

`messages-standby` (`networks/cmd/messages-standby`) is the bridge on a computer: WhatsApp and Signal as linked
devices that ConTacts desktop starts beside itself and speaks to over standard input and output, one JSON object per
line (`DESKTOP.md`). Instagram stays on the phone. It is the same Go networks with a thin Go port of the hub around
them (`networks/standby`):

- **Store:** `standby.db` (SQLite) holds every network's chats, messages and sends and each network's
  standby flag and last connection, filled from the networks' events the way `Hub` and `NetworkStore` fill
  `bridge.db`. Each network keeps its keys in its own subfolder (`whatsapp/`, `signal/`), and a logout wipes the
  subfolder and the network's rows.
- **Logging in:** by QR code, scanned with WhatsApp or Signal on the phone. WhatsApp can also give a code to type in there,
  and Instagram takes the session of its own login page; an app that carries the program on a phone needs both.
- **On a phone** (`--phone`, `standby/phone.go`): nothing connects by itself, and events wait in `standby.db` until the
  app confirms them. That build has Instagram (`cmd/messages-standby/instagram.go`). No app uses it yet; the Bridge's own
  Android app still runs the networks itself.
- **Staying connected:** a network off standby stays connected while the helper runs; on standby it connects only for
  `connect`, a send or a read receipt, and once 24 hours after it last connected, and lets go 2 minutes after the last
  request.
- **Build:** natively on each computer, since libsignal links through cgo. On Windows that is libsignal for
  `x86_64-pc-windows-gnullvm` and a static link with llvm-mingw (`DESKTOP.md`, Building). For Android it is
  `networks/program.sh`.

## Server bridges

`server-bridges/` isn't part of the app. It holds our changes to two bridges by mautrix that run on a server, each built
from an exact upstream release. The newest heading in a bridge's `CHANGES.md` is its version. On a merge
`.github/workflows/server-bridges.yml` runs `release.sh`, which builds and tests each version that has no tags yet and
pushes two: its patches, and the whole changed source. It fails when a folder changed without a new version.

## Licences

The app is AGPL-3.0-only; `android/contract` is MIT so Messages can copy it. Every Go module linked into the app:

| Module | Licence |
|---|---|
| go.mau.fi/whatsmeow, go.mau.fi/util | MPL-2.0 |
| go.mau.fi/libsignal | GPL-3.0 |
| go.mau.fi/mautrix-signal, go.mau.fi/mautrix-meta | AGPL-3.0 |
| maunium.net/go/mautrix, go.mau.fi/zeroconfig | MPL-2.0 (mautrix-meta's Instagram client imports a few of mautrix-go's types) |
| github.com/beeper/argo-go, beeper/req (a fork of imroc/req), andybalholm/brotli, elliotchance/orderedmap, icholy/digest, mattn/go-colorable, mattn/go-isatty, mattn/go-sqlite3 (SQLite itself is in the public domain), quic-go/quic-go, quic-go/qpack, rs/xid, rs/zerolog, tidwall/gjson, tidwall/match, tidwall/pretty, tidwall/sjson, vektah/gqlparser, yuin/goldmark, gopkg.in/natefinch/lumberjack.v2, gopkg.in/yaml.v3 | MIT |
| github.com/coder/websocket | ISC |
| github.com/google/uuid, google/go-querystring, beeper/poly1305, klauspost/compress, refraction-networking/utls, filippo.io/edwards25519, golang.org/x/*, google.golang.org/protobuf | BSD-3 |
| github.com/petermattis/goid, apache/thrift, google/flatbuffers, coreos/go-systemd, google.golang.org/grpc, google.golang.org/genproto | Apache-2.0 |

libsignal (`signalapp/libsignal`, AGPL-3.0) is linked as a static library, with its Rust crates and BoringSSL; their
licences are listed in its `acknowledgments` folder. GPL-3.0 and AGPL-3.0 code may be combined (section 13 of each).
Android libraries: AndroidX (Apache-2.0).
