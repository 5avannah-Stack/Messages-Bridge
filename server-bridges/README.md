# Server bridges

Our changes to two Matrix bridges by mautrix, for running them on a server:

| Folder | Upstream | What it is |
|---|---|---|
| `whatsapp` | [mautrix/whatsapp](https://github.com/mautrix/whatsapp) | mautrix-whatsapp with three patches |
| `instagram` | [mautrix/meta](https://github.com/mautrix/meta) | mautrix-instagram with one patch |

Each folder has the patches against one exact upstream release, the files that are ours, tests, a `Dockerfile` that
builds it all, and `CHANGES.md`, which says what each version changed. The release and its commit are at the top of the
`Dockerfile`. This is not an official build of mautrix, WhatsApp or Instagram.

## Getting the source of a version

A version is the upstream release and our number after it, such as `v0.2612.0-p3`. Each has two tags here:

- `whatsapp-v0.2612.0-p3`: this folder as it was, with the patches.
- `whatsapp-v0.2612.0-p3-source`: the whole changed source, ready to build as upstream's README says.

## Building

```sh
docker build -t my-whatsapp-bridge server-bridges/whatsapp
```

The build fetches the release from upstream, stops if its tag moved, applies the patches, runs the tests and builds as
upstream does. Set the bridge up as [its documentation](https://docs.mau.fi/bridges/) says: nothing of its
configuration changes.

## What changes

**WhatsApp**

- `redundant-media-copies.patch`: WhatsApp sends one video several times. The second copy no longer shows as "Unknown
  message type" under a video that already plays.
- `pins.patch` and `pins.go`: pinned messages both ways, and when a pin ends.
- `view-once.patch`: a photo or video to be seen once carries `com.beeper.view_limited`.

**Instagram**

- `pins-and-view-once.patch` and `pins.go`: pinned messages both ways, and `com.beeper.view_limited` on a photo or
  video to be seen once or twice.

### Pinned messages

A pin from the network comes into the room as the bridge's line "Pinned a message", a reply to the message, with
`"cz.teous.pin": { "on": true, "until": <milliseconds> }` in its content. An unpin has `"on": false`, and Instagram's
pins have no `until`. To pin from Matrix, a client sends the room event `cz.teous.pin` with
`{ "message": "$event_id", "on": true, "seconds": 604800 }`. WhatsApp takes 86400, 604800 or 2592000 seconds. The line comes
once the network has taken the pin. A room that takes pins has `cz.teous.pins` in the ID of its `com.beeper.room_features`.

## A new version

1. Change the patches or the release in the `Dockerfile`.
2. Add the version at the top of the bridge's `CHANGES.md`, with a line on what changed.
3. Merge. `release.sh` then builds it, runs the tests and makes both tags. It fails when a folder changed without a new
   version, so what a version names never changes.

Build a server's image from the tag, not from a copy, and a change that isn't public can't run there:

```yaml
build: https://github.com/5avannah-Stack/Messages-Bridge.git#whatsapp-v0.2612.0-p3:server-bridges/whatsapp
```

## Licence

GNU Affero General Public License, version 3 or (at your option) any later version, as the bridges themselves
(`LICENSE`). mautrix-whatsapp and mautrix-meta are by Tulir Asokan and contributors. If people use your copy of a
bridge over a network, section 13 asks you to offer them its source, your own changes included.
