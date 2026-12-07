package main

import (
	"context"
	"errors"
	"log"
	"os/signal"
	"syscall"

	"github.com/godbus/dbus/v5"
)

// connectedChange extracts the device and its new Connected value from a
// Device1 PropertiesChanged signal. ok is false for any other signal.
func connectedChange(sig *dbus.Signal) (mac string, connected, ok bool) {
	// Body: [interface_name string, changed_props map[string]Variant, invalidated []string]
	if sig.Name != propsSignal || len(sig.Body) < 2 {
		return "", false, false
	}
	if iface, _ := sig.Body[0].(string); iface != deviceIface {
		return "", false, false
	}
	changed, _ := sig.Body[1].(map[string]dbus.Variant)
	connected, ok = changed["Connected"].Value().(bool)
	mac = macFromPath(sig.Path)
	return mac, connected, ok && mac != ""
}

// runDaemon watches the managed devices: it blocks them whenever they
// disconnect, and switches audio to them while they are connected. It keeps
// no state of its own beyond the audio defaults to restore.
func runDaemon() error {
	bz, err := newBluez()
	if err != nil {
		return err
	}
	defer bz.close()

	sigs, err := bz.subscribe(deviceIface)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if devs, err := loadConfig(); err != nil {
		log.Printf("warning: %v", err)
	} else {
		log.Printf("watching %d device(s) from %s", len(devs), configPath())
	}

	var audio audioSwitcher
	for {
		var sig *dbus.Signal
		select {
		case <-ctx.Done():
			log.Println("shutting down")
			return nil
		case s, ok := <-sigs:
			if !ok {
				return errors.New("lost connection to the system bus")
			}
			sig = s
		}

		mac, connected, ok := connectedChange(sig)
		if !ok {
			continue
		}
		devs, err := loadConfig()
		if err != nil {
			log.Printf("ignoring %s: %v", mac, err)
			continue
		}
		m, managed := findManaged(devs, mac)
		if !managed {
			continue
		}

		if connected {
			log.Printf("%s connected, switching audio", m)
			audio.connected(mac)
			continue
		}
		log.Printf("%s disconnected, restoring audio and blocking", m)
		audio.disconnected(mac)
		if err := bz.setBlocked(&device{path: sig.Path}, true); err != nil {
			log.Printf("blocking %s failed: %v", m, err)
		}
	}
}
