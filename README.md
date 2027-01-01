# Messages Bridge

An Android app that runs WhatsApp, Signal and Instagram on your own phone and hands the chats to
[Messages](https://github.com/5avannah-Stack/Messages), so they sit in one inbox with your texts. Nothing goes through
anyone's server: the bridge talks to each network straight from the phone, the way a linked device or a web client does.

Messages shows everything; this app has only a page that says whether they arrive. Install both from TStore.

## Why a separate app

The network libraries it needs are copyleft: WhatsApp's whatsmeow needs `go.mau.fi/libsignal` (GPL-3.0), Signal's
libsignal and mautrix-signal, and mautrix-meta's Instagram code are AGPL-3.0. They live here, in the open, and Messages talks to this app
through a small bound service (`docs/CONTRACT.md`). Only interface definitions cross between the two.

## Layout

| Path | What |
|---|---|
| `android/contract` | The contract: AIDL interfaces, parcelables and constants. Messages copies this module. |
| `android/app` | The bridge app: the service, per-network storage, the wake strategy and the page. |
| `networks` | The Go module bound into the app with gomobile: `whatsapp` on whatsmeow, `signalbridge` on mautrix-signal's signalmeow, `instagram` on mautrix-meta's instameow, and `libsignal.sh`, which builds Signal's Rust library. `standby` and `cmd/messages-standby` are Messages Standby, the bridge as a program for computers and phones (`docs/DESKTOP.md`). |
| `server-bridges` | Our changes to the WhatsApp and Instagram bridges by mautrix for running them on a server, as patches against one exact release. `release.sh` publishes each version's patches and whole source as tags. |
| `docs` | `CONTRACT.md`, `OVERVIEW.md`, `DECISIONS.md`, `CFLS.md`, `DESKTOP.md`. |

## Building

You need JDK 21, the Android SDK with NDK 27 and CMake, Go 1.27, rustup, protoc and libclang (for libsignal's BoringSSL bindings). The Gradle build compiles libsignal
and the Go module itself.

```sh
cd networks && ./libsignal.sh host && go test ./...
cd android && ./gradlew testDebugUnitTest assembleDebug
```

The desktop helper, `messages-standby`, builds from `networks` with `go build ./cmd/messages-standby` after
`./libsignal.sh host`; Windows needs llvm-mingw and a static link (`docs/DESKTOP.md`, Building). `networks/program.sh` builds it for Android.

## Licence

GNU Affero General Public License v3.0 only (`LICENSE`), except `android/contract`, which is MIT
(`android/contract/LICENSE`) so that Messages can copy it, and `server-bridges`, which keeps the bridges' own
"version 3 or any later version". Each Go dependency keeps its own licence; see
`docs/OVERVIEW.md`, Licences.
