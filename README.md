# OpenTether

[krnelpan1c.github.io/OpenTether](https://krnelpan1c.github.io/OpenTether/)**

A free, open-source alternative to PdaNet+. OpenTether shares your Android phone's mobile data with a computer over **USB** or **Wi-Fi Direct**. The computer's traffic leaves the phone through the OpenTether app's own sockets, so it doesn't go through Android's tethering/hotspot stack.

Unlike proxy-based tools, the desktop client creates a **virtual network adapter** and carries **all** IP traffic, including **TCP, UDP, DNS, IPv6 and QUIC**. That should fix apps such as Steam, game launchers and voice chat, which fail when only TCP gets through a proxy.

> **Status:** early development (Phase 1). It works end-to-end in tests, but hasn't been tested on real phones and carriers yet.
>
> You are responsible for following your carrier's terms of service.

## How it works

```
 Desktop                                                     Android phone
 ┌──────────────────────────────────────┐                   ┌──────────────────────────────┐
 │ apps → OS → virtual adapter (Wintun) │                   │ OpenTether app (foreground   │
 │        → userspace TCP/IP (gVisor)   │  QUIC over USB    │ service) → Go relay core     │
 │        → QUIC session ───────────────┼── or Wi-Fi Direct ┼→ opens real sockets bound to │
 │                                      │                   │   the mobile-data network    │
 └──────────────────────────────────────┘                   └──────────────────────────────┘
```

- **TCP**: the desktop ends each connection in gVisor's netstack. The phone opens a matching socket, and the data flows over a QUIC stream.
- **UDP**: each local socket becomes one *flow*. The phone sends from one UDP socket per flow and accepts replies from any address, which gives games endpoint-independent NAT behaviour on our side. Large datagrams use a reliable overflow stream.
- **DNS**: queries to the virtual resolver (`172.19.0.2`) go to Android's `DnsResolver` on the upstream network, so Private DNS is respected.
- **Security**: TLS 1.3 inside QUIC. The phone's certificate is pinned by fingerprint. Wi-Fi Direct sessions also need a pairing token from the QR code. USB (adb) sessions are trusted because USB debugging authorization already authenticates the link.

## Repository layout

| Path | What it is |
|---|---|
| `core/proto` | Wire protocol: stream types, address and datagram encoding |
| `core/session` | QUIC configuration, TLS identities, framed packet link (QUIC over a byte stream) |
| `core/relay` | Phone side: turns sessions into sockets |
| `core/client` | Desktop side of a session |
| `core/netstack` | Desktop userspace network stack (TUN ↔ client) |
| `core/pairing` | `opentether://pair` links shown as QR codes |
| `mobile` | gomobile API the Android app calls |
| `desktop/` | adb transport, OS network configuration (Windows/Linux/macOS), config store, runner, elevated worker IPC, native tray, local web UI |
| `cmd/opentether` | Desktop CLI (and elevated tunnel worker) |
| `cmd/opentether-ui` | Lightweight desktop UI & system tray (Windows/Linux/macOS) |
| `cmd/opentether-relay` | Phone relay running on a PC, for development |
| `android/` | Kotlin + Jetpack Compose app (Material 3 Expressive) |

## Building

Requirements: Go 1.26+, a JDK 17+, the Android SDK (API 36) and NDK. Android Studio provides the SDK, NDK and JDK.

```sh
# Go tests
go test ./...

# Android: build the Go core into an AAR, then the app
scripts/build-android-core.sh          # or scripts\build-android-core.ps1 on Windows
cd android && ./gradlew :app:assembleDebug

# Desktop client for Windows, Linux and macOS (amd64 + arm64) into dist/<os>-<arch>/
scripts/build-desktop.sh               # or scripts\build-desktop.ps1
scripts/build-desktop.sh linux arm64   # one target (PowerShell: -Targets linux/arm64)
```

## Using it

**Desktop UI (recommended)**

Launch `opentether-ui` (`opentether-ui.exe` on Windows, or `opentether ui` from a terminal). It runs unprivileged in your system tray (with **Manage Connection** and **Quit OpenTether**) and opens a compact desktop window; it only prompts for administrator access when you click **Connect**.

**USB**

USB uses adb, so **USB debugging must be on**.

1. On the phone, turn on USB debugging (Settings → Developer options), open OpenTether and turn on **USB**.
2. Connect the phone with a cable.
3. In **OpenTether Desktop UI**, choose **USB** and click **Connect** — or from an Administrator terminal (`sudo` on Linux/macOS), run `opentether usb`. Accept the USB debugging prompt on the phone if it appears.

`opentether devices` lists the phones adb can see.

*Experimental:* `opentether usb --experimental-aoa` uses Android Open Accessory mode instead, which doesn't need developer options. It's hidden from `--help` because it isn't reliable on Windows yet. It needs [UsbDk](https://github.com/daynix/UsbDk/releases) and USB debugging off, and in testing it could leave the phone's USB connection stuck until a replug or reboot. Linux needs the `libusb-1.0-0` package and macOS needs `brew install libusb`.

**Wi-Fi Direct**

1. On the computer, open **OpenTether Desktop UI** and switch to **Wi-Fi Direct** (or run `opentether wifi --qr` in a terminal). A pairing QR code appears on the computer.
2. On the phone, open OpenTether and tap **Scan computer QR** to scan the desktop's QR code.
3. Click **Wait for phone & connect** (or start waiting before scanning). The computer joins the phone's Wi-Fi Direct network, verifies and pins the phone's certificate via mutual HMAC proof, and switches back to your previous Wi-Fi when you stop. After the first time, clicking **Connect** (or running `opentether wifi`) reconnects automatically.

Manual/CLI fallback: `opentether wifi --pair "opentether://pair?..."` still works with the link in the Android app's *Manual / CLI pairing* section. Pass `--no-join` to join manually. Add `--stats` to see live throughput. `opentether forget` clears paired phones.

**Devices without the client (proxy mode)**: phones, tablets, consoles and TVs can't run the desktop client.

1. On the host phone, turn on **Wi-Fi Direct** and the **Devices without the app** switch.
2. On the other device, join the `DIRECT-OT-…` network.
3. Edit that network, open **Advanced options → Proxy → Manual**, and enter `192.168.49.1` port `8080`. You can use **Proxy Auto-Config** with `http://192.168.49.1:8080/proxy.pac` instead.

The proxy speaks HTTP (including CONNECT) and SOCKS5 with UDP ASSOCIATE. Like PdaNet's Wi-Fi mode, it only helps apps that use proxy settings.

**Developing without a phone**: run `opentether-relay` on any machine and point the client at it with `opentether usb --endpoint 127.0.0.1:47101`.

## License

OpenTether is free software, licensed under the [GNU General Public License v3.0](LICENSE). You can use, study, share and modify it. If you distribute modified versions, they must also be released under the GPL-3.0 with their source code.

The Windows build bundles two third-party libraries under their own licenses: `wintun.dll` ([Wintun prebuilt binaries license](https://www.wintun.net/)) and `libusb-1.0.dll` ([LGPL-2.1](https://github.com/libusb/libusb/blob/master/COPYING)).
