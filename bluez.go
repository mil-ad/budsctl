package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	busName            = "org.bluez"
	adapterIface       = "org.bluez.Adapter1"
	deviceIface        = "org.bluez.Device1"
	propsIface         = "org.freedesktop.DBus.Properties"
	propsSignal        = propsIface + ".PropertiesChanged"
	objectManagerIface = "org.freedesktop.DBus.ObjectManager"

	// Property reads/writes are quick; Connect has to page the device, which
	// BlueZ itself gives up on after a few seconds.
	callTimeout    = 5 * time.Second
	connectTimeout = 30 * time.Second
)

// DeviceState is what budsctl reports for a device.
type DeviceState string

const (
	StateConnected  DeviceState = "connected"
	StateConnecting DeviceState = "connecting" // unblocked, will connect when in range
	StateBlocked    DeviceState = "blocked"
	StateDisabled   DeviceState = "disabled" // adapter off, or device not paired/known
)

var errUnknownDevice = errors.New("device is not known to BlueZ (pair it first)")

var macRE = regexp.MustCompile(`^([0-9A-F]{2}:){5}[0-9A-F]{2}$`)

// normalizeMAC validates a MAC address and returns it in the upper-case,
// colon-separated form BlueZ uses.
func normalizeMAC(addr string) (string, error) {
	mac := strings.ToUpper(strings.TrimSpace(addr))
	if !macRE.MatchString(mac) {
		return "", fmt.Errorf("invalid MAC address %q (expected AA:BB:CC:DD:EE:FF)", addr)
	}
	return mac, nil
}

// macFromPath extracts a MAC address from a BlueZ device object path such as
// "/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF". Returns "" for any other path.
func macFromPath(path dbus.ObjectPath) string {
	s := string(path)
	name := s[strings.LastIndex(s, "/")+1:]
	if !strings.HasPrefix(name, "dev_") {
		return ""
	}
	mac := strings.ReplaceAll(strings.TrimPrefix(name, "dev_"), "_", ":")
	if !macRE.MatchString(mac) {
		return ""
	}
	return mac
}

// device is a snapshot of a BlueZ device and the adapter it belongs to.
type device struct {
	path      dbus.ObjectPath
	adapter   dbus.ObjectPath
	powered   bool // adapter is powered
	paired    bool
	connected bool
	blocked   bool
}

func (d *device) state() DeviceState {
	switch {
	case d == nil || !d.powered || !d.paired:
		return StateDisabled
	case d.connected:
		return StateConnected
	case d.blocked:
		return StateBlocked
	default:
		return StateConnecting
	}
}

// bluez wraps a system D-Bus connection for BlueZ operations.
type bluez struct {
	conn *dbus.Conn
}

func newBluez() (*bluez, error) {
	// A private connection, so that closing it (or losing it) closes our
	// signal channel and cannot affect anything else.
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, fmt.Errorf("connect to system bus: %w", err)
	}
	b := &bluez{conn: conn}

	var hasOwner bool
	if err := b.call(conn.BusObject(), "org.freedesktop.DBus.NameHasOwner", callTimeout, busName).Store(&hasOwner); err != nil {
		conn.Close()
		return nil, fmt.Errorf("query bus for %s: %w", busName, err)
	}
	if !hasOwner {
		conn.Close()
		return nil, fmt.Errorf("%s not found on system bus — is bluetooth.service running?", busName)
	}
	return b, nil
}

func (b *bluez) close() {
	b.conn.Close()
}

func (b *bluez) call(obj dbus.BusObject, method string, timeout time.Duration, args ...any) *dbus.Call {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return obj.CallWithContext(ctx, method, 0, args...)
}

func (b *bluez) setProp(path dbus.ObjectPath, iface, prop string, val any) error {
	obj := b.conn.Object(busName, path)
	return b.call(obj, propsIface+".Set", callTimeout, iface, prop, dbus.MakeVariant(val)).Err
}

func boolProp(props map[string]dbus.Variant, name string) bool {
	v, _ := props[name].Value().(bool)
	return v
}

// objects is a snapshot of everything BlueZ exports: path → interface → properties.
type objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant

func (b *bluez) snapshot() (objects, error) {
	var objs objects
	root := b.conn.Object(busName, "/")
	if err := b.call(root, objectManagerIface+".GetManagedObjects", callTimeout).Store(&objs); err != nil {
		return nil, fmt.Errorf("query BlueZ objects: %w", err)
	}
	return objs, nil
}

// device finds a device by MAC address on any adapter, or returns nil if
// BlueZ doesn't know it. If several adapters know it, a paired one wins.
func (objs objects) device(addr string) *device {
	var best *device
	for path, ifaces := range objs {
		props, ok := ifaces[deviceIface]
		if !ok {
			continue
		}
		if a, _ := props["Address"].Value().(string); !strings.EqualFold(a, addr) {
			continue
		}
		dev := &device{
			path:      path,
			paired:    boolProp(props, "Paired"),
			connected: boolProp(props, "Connected"),
			blocked:   boolProp(props, "Blocked"),
		}
		dev.adapter, _ = props["Adapter"].Value().(dbus.ObjectPath)
		dev.powered = boolProp(objs[dev.adapter][adapterIface], "Powered")

		switch {
		case best == nil,
			dev.paired && !best.paired,
			dev.paired == best.paired && dev.path < best.path:
			best = dev
		}
	}
	return best
}

func (b *bluez) setBlocked(dev *device, blocked bool) error {
	return b.setProp(dev.path, deviceIface, "Blocked", blocked)
}

func (b *bluez) connect(dev *device) error {
	obj := b.conn.Object(busName, dev.path)
	return b.call(obj, deviceIface+".Connect", connectTimeout).Err
}

func (b *bluez) disconnect(dev *device) error {
	obj := b.conn.Object(busName, dev.path)
	return b.call(obj, deviceIface+".Disconnect", callTimeout).Err
}

// block makes sure a device is disconnected and blocked.
func (b *bluez) block(dev *device) error {
	if dev.connected {
		if err := b.disconnect(dev); err != nil {
			return fmt.Errorf("disconnect: %w", err)
		}
	}
	if err := b.setBlocked(dev, true); err != nil {
		return fmt.Errorf("block: %w", err)
	}
	return nil
}

// toggle flips the device between "in use" (connected or connecting) and
// blocked, and returns the resulting state.
func (b *bluez) toggle(dev *device) (DeviceState, error) {
	state := dev.state()
	switch state {
	case StateConnected, StateConnecting:
		if err := b.block(dev); err != nil {
			return state, err
		}
		return StateBlocked, nil

	case StateBlocked, StateDisabled:
		if !dev.powered {
			if err := b.setProp(dev.adapter, adapterIface, "Powered", true); err != nil {
				return state, fmt.Errorf("power on: %w", err)
			}
		}
		if dev.blocked {
			if err := b.setBlocked(dev, false); err != nil {
				return state, fmt.Errorf("unblock: %w", err)
			}
		}
		if err := b.connect(dev); err != nil {
			// The device stays unblocked ("connecting"), so it will still
			// connect once it comes into range.
			return StateConnecting, fmt.Errorf("connect: %w", err)
		}
		return StateConnected, nil
	}
	return state, fmt.Errorf("unexpected state %q", state)
}

// subscribe delivers PropertiesChanged signals from BlueZ for the given
// interfaces. The channel is closed if the bus connection is lost.
func (b *bluez) subscribe(ifaces ...string) (<-chan *dbus.Signal, error) {
	for _, iface := range ifaces {
		err := b.conn.AddMatchSignal(
			dbus.WithMatchSender(busName),
			dbus.WithMatchInterface(propsIface),
			dbus.WithMatchMember("PropertiesChanged"),
			dbus.WithMatchArg(0, iface),
		)
		if err != nil {
			return nil, fmt.Errorf("subscribe to BlueZ signals: %w", err)
		}
	}
	ch := make(chan *dbus.Signal, 64)
	b.conn.Signal(ch)
	return ch, nil
}
