# Changes from the latest release

Latest release: 0.1.0 (beta).

- Chats open with their history already there. Instagram now brings each recent chat's messages, read in the
  background after the login and at every wake, back to 100 messages in the most recent chats, a page every few
  seconds. WhatsApp asks the person's phone for older messages of the most recent chats, a few requests a connection,
  until each has 100. Signal is unchanged: its linking transfer is all the history it offers.
- Standby for Messages: when Messages uses the same account through the person's own server, it can put the phone's
  network on standby. It then connects only when Messages asks, for a send or a read receipt and once a day, and the
  status page says it's standing by. Contract version 3 (`setStandby`).
- The home-screen icon is the Bridge's TStore icon (`art/icon.svg`): the bubble at its TStore size on the dark tile, also as the themed icon, instead of the larger bubble drawn for the launcher.
- Replies and reactions work in Messages on all three networks: reacting, replacing and taking back a reaction, other
  people's reactions, and replies that show what they answer, on WhatsApp too. Contract version 4 (`react`,
  `message`, `Message.reactions`). Needs Messages 0.6.7.
- Messages arrive on time and complete (0.1.4). The second message of a burst no longer waits up to 45 seconds; the phone
  stays awake while the bridge collects messages, and a slow connection is waited for and tried again; Instagram messages
  that came during a long sleep ring like any other, also more than 20 in one chat; and Messages is woken when it left a
  push unread.
- An Instagram group stays a group when a message arrives in it, so its senders keep their names.
- Messages can see whether the bridge may read notifications, and open Android's page for it. Contract version 5
  (`BridgeInfo.notificationAccess`).
- Version 0.1.4.
- A new page (0.1.5): one sentence that says whether the chats reach Messages, with one button for what is missing: Messages
  from TStore, a login, or the notification access. A name in the sentence opens that network's card.
- When Android blocks the notification access, the page leads through "Allow restricted settings" and back to the switch.
- The page shows a network going on standby, or off it, right away.
- The page says when the phone is offline, also while the networks sleep, instead of "at once" (0.1.6).
- Somebody whose networks already run on a server of their own is guided (0.1.6): the page says that they arrive through the
  server and what connecting them on this phone too is good for, instead of saying they're missing. Its button, and the one on
  a network's card, opens that network's own page in Messages, not the list of accounts. Contract version 6
  (`setServerNetworks`, `connectIntent`). Needs the Messages release that has that page; with an older one the page is as before.
- Edits, deletes, who has read and who is typing, on all three networks (after 0.1.6), for the phone and the computer's
  helper. A message changed or deleted on the other side used to stay as it was, and one's own couldn't be changed here at
  all. WhatsApp doesn't say who is typing. Contract version 8, helper 0.4.0 with protocol 3. Needs the Messages and ConTacts
  releases that show them; older ones go on as before. Tested with made-up messages, not with a real account.
- Older photos, videos and files open, on all three networks (after 0.1.6). They used to show only a label. They're fetched when
  they're opened, and a live photo that failed to download can be opened again too. An Instagram album brings all its photos
  and videos, not only the first, and albums in Signal's history are whole. Contract version 7 (`MEDIA_AWAY`,
  `Chat.serverId`). Needs the Messages release that asks for them; with an older one the label stays.
- Who is in a group, with its admins, and the pictures of chats and people, on all three networks. A group's page couldn't
  say who is in it, and a chat only the phone has showed initials. Contract version 10 (`people`, `openPicture`) and
  Messages Standby 0.7.0 with protocol 5. Tested with made-up people, not with a real account.
- A link in a WhatsApp or Signal message comes with the card the sender's app made for it: the page's name, its description
  and, from WhatsApp, a small picture. No website is asked, so nobody learns who reads the message. Contract version 9
  (`Message.link`) and Messages Standby 0.6.0. Cards come with messages that arrive from now on.
- Messages Standby 0.5.0 is one program for computers and Android phones. On a phone it has Instagram, signs in to WhatsApp
  by a code and to Instagram with its own login page, connects only when the app that carries it asks, and keeps every event
  until that app confirms it. Protocol 4. Nothing changes for a computer, and no app on phones uses it yet.
- Messages Standby for computers 0.3.0: reactions, replies, and photos, videos, voice notes and files both ways, older ones
  included. Protocol 2 (`react`, `media`, `send` with `replyTo` and `file`, the event `messageChanged`). What a computer
  already has stays, and nobody signs in again.
- New: Messages Standby for computers (0.2.0, beta). A small helper program that ConTacts desktop runs, so a Windows
  or Mac computer can stand in for WhatsApp and Signal when the person's own server can't be reached. It links as its own device by
  QR code, keeps chats and history on the computer and connects only when needed while on standby.
- The changes to the WhatsApp and Instagram bridges by mautrix that run on a server are here too (`server-bridges/`): patches
  against one exact release, tests, and a build. Each version's patches and whole source are published as tags on merge.
