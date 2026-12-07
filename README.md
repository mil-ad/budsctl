# budsctl

A small CLI tool and watcher daemon for Linux that lets you deliberately connect and disconnect Bluetooth earbuds, preventing unwanted auto-reconnection.

## The problem

Bluetooth earbuds that pair with multiple devices (e.g. Apple AirPods) will try to auto-connect to your Linux machine whenever they're in range — even when you want them connected to your phone. In theory, setting `Trusted = false` in BlueZ should prevent auto-connect, but in practice this isn't reliable. budsctl takes a more heavy-handed approach — **blocking** the device after every disconnect — which reliably prevents reconnection. See [my post](https://mil.ad/blog/2024/airpods-on-arch.html) for a longer explanation of the problem and the approach budsctl takes.

The key idea is to **block** the device in BlueZ immediately after every disconnect. This prevents unwanted auto-reconnection. When you actually want to connect, budsctl unblocks the device and initiates the connection. This gives you deliberate, explicit control over when your earbuds connect to your computer.

## How it works

BlueZ already knows everything that matters (which devices are connected, blocked, powered), so budsctl keeps no state of its own. There are two independent pieces:

- `budsctl toggle` and `budsctl status` talk to BlueZ directly over the system D-Bus.
- `budsctl daemon` is a small watcher that blocks a managed device the moment it disconnects, however that happened (you put the earbuds in their case, your phone took them over, ...).

## Install

```
go build -o ~/.local/bin/budsctl .
```

List the devices budsctl should manage in `~/.config/budsctl/devices.json` (or under `$XDG_CONFIG_HOME`; pair the devices first):

```json
[
  { "name": "AirPods Pro", "address": "AA:BB:CC:DD:EE:FF" },
  { "name": "Bose QC35", "address": "11:22:33:44:55:66" }
]
```

The file is re-read on every use, so edits apply immediately.

Run the daemon in your session, either with the provided systemd user unit:

```
cp budsctl.service ~/.config/systemd/user/
systemctl --user enable --now budsctl
```

or from your compositor config (e.g. `exec budsctl daemon` in sway).

## Usage

**`budsctl toggle [DEVICE]`** — Connect or disconnect a managed device, given by MAC address or name. Any other managed device is disconnected and blocked first, so only one is ever in use. Without an argument it disconnects the device in use, or connects the only one listed.

**`budsctl status [--follow]`** — Print the state of the device in use as JSON, e.g. `{"state":"connected","device":"AA:BB:CC:DD:EE:FF","name":"AirPods Pro"}`. If none is in use, it reports the first listed device that could be connected (i.e. one that is blocked rather than unpaired). With `--follow` it keeps running and prints a new line whenever the state changes, which suits status bars:

```jsonc
// waybar
"custom/buds": {
    "exec": "budsctl status --follow | jq --unbuffered -c '{text: .state, class: .state, alt: .state, tooltip: .name}'",
    "return-type": "json",
    "on-click": "budsctl toggle"
}
```

**`budsctl daemon`** — Block managed devices whenever they disconnect. `toggle` and `status` work without it, but nothing then stops a device from reconnecting on its own.

| State | Meaning | Toggle does |
|---|---|---|
| connected | In use | Disconnect and block |
| connecting | Unblocked but not connected; will connect as soon as the device shows up | Block |
| blocked | Cannot connect | Unblock and connect |
| disabled | Adapter is off, or the device isn't paired | Power on adapter, unblock, and connect |

If connecting fails (e.g. the earbuds are out of range), `toggle` reports the error and the device is left in the `connecting` state. Toggle again to block it; that also cancels a connection attempt still in progress.

## Audio switching

While the daemon is running, a managed device that connects becomes the default PipeWire sink (and source, if the device exposes one), and the previous defaults are restored when it disconnects. This needs `pw-metadata` and `pw-dump` (both part of PipeWire) and is skipped if they aren't installed.

## Requirements

- Linux with BlueZ (`bluetooth.service` must be running)
- Go 1.26+ to build
- Optional: PipeWire with WirePlumber for audio switching

## License

MIT
