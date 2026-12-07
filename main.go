package main

import (
	"fmt"
	"os"
)

const helpText = `budsctl - connect Bluetooth earbuds only when you ask

Usage:
  budsctl daemon              Block managed devices whenever they disconnect
  budsctl status [--follow]   Show the state of the device in use, as JSON
  budsctl toggle [DEVICE]     Connect or disconnect a managed device

DEVICE is a MAC address or name from the device list. It can be left out
to disconnect the device in use, or when only one device is listed.

Managed devices are listed in $XDG_CONFIG_HOME/budsctl/devices.json:
  [{"name": "My Buds", "address": "AA:BB:CC:DD:EE:FF"}]

status and toggle work without the daemon, but only the daemon stops a
device from reconnecting on its own after it disconnects. While running,
it also makes the connected device the default PipeWire sink/source
(needs pw-metadata and pw-dump).`

func usage() {
	fmt.Fprintln(os.Stderr, helpText)
	os.Exit(2)
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		usage()
	}

	var err error
	switch cmd, rest := args[0], args[1:]; {
	case cmd == "-h" || cmd == "--help" || cmd == "help":
		fmt.Println(helpText)
		return
	case cmd == "daemon" && len(rest) == 0:
		err = runDaemon()
	case cmd == "status" && len(rest) == 0:
		err = runStatus(false)
	case cmd == "status" && len(rest) == 1 && (rest[0] == "--follow" || rest[0] == "-f"):
		err = runStatus(true)
	case cmd == "toggle" && len(rest) == 0:
		err = runToggle("")
	case cmd == "toggle" && len(rest) == 1:
		err = runToggle(rest[0])
	default:
		usage()
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
