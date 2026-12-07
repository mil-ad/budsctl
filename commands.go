package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// Status is what `budsctl status` and `budsctl toggle` print.
type Status struct {
	State  DeviceState `json:"state"`
	Device string      `json:"device,omitempty"` // MAC address
	Name   string      `json:"name,omitempty"`
}

func (s Status) print() error {
	return json.NewEncoder(os.Stdout).Encode(s)
}

// How much attention a state deserves when summarising several devices.
var stateRank = map[DeviceState]int{
	StateDisabled:   0,
	StateBlocked:    1,
	StateConnecting: 2,
	StateConnected:  3,
}

// summarize reduces the managed devices to the one worth reporting: the
// connected one if any, else one that is waiting to connect, and so on.
// Ties go to whichever is listed first.
func summarize(devs []managedDevice, objs objects) Status {
	var best Status
	for i, m := range devs {
		state := objs.device(m.Address).state()
		if i == 0 || stateRank[state] > stateRank[best.State] {
			best = Status{State: state, Device: m.Address, Name: m.Name}
		}
	}
	return best
}

func currentStatus(bz *bluez) (Status, error) {
	devs, err := loadConfig()
	if err != nil {
		return Status{}, err
	}
	objs, err := bz.snapshot()
	if err != nil {
		return Status{}, err
	}
	return summarize(devs, objs), nil
}

func runStatus(follow bool) error {
	bz, err := newBluez()
	if err != nil {
		return err
	}
	defer bz.close()

	if !follow {
		st, err := currentStatus(bz)
		if err != nil {
			return err
		}
		return st.print()
	}

	sigs, err := bz.subscribe(deviceIface, adapterIface)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Print a line whenever the summary changes.
	var last Status
	first := true
	for {
		st, err := currentStatus(bz)
		if err != nil {
			return err
		}
		if first || st != last {
			if err := st.print(); err != nil {
				return err
			}
			last, first = st, false
		}

		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-sigs:
			if !ok {
				return errors.New("lost connection to the system bus")
			}
		}
		// A connect or disconnect fires a burst of signals; let it settle
		// and handle it as one change.
		time.Sleep(100 * time.Millisecond)
		for drained := false; !drained; {
			select {
			case _, ok := <-sigs:
				if !ok {
					return errors.New("lost connection to the system bus")
				}
			default:
				drained = true
			}
		}
	}
}

// pickTarget decides which device a toggle is about. With no argument it is
// the device currently in use, or the only one configured.
func pickTarget(devs []managedDevice, objs objects, ref string) (managedDevice, error) {
	if ref != "" {
		m, ok := findManaged(devs, ref)
		if !ok {
			return m, fmt.Errorf("%q is not listed in %s", ref, configPath())
		}
		return m, nil
	}
	if st := summarize(devs, objs); st.State == StateConnected || st.State == StateConnecting {
		return managedDevice{Name: st.Name, Address: st.Device}, nil
	}
	if len(devs) == 1 {
		return devs[0], nil
	}
	names := make([]string, len(devs))
	for i, m := range devs {
		names[i] = m.String()
	}
	return managedDevice{}, fmt.Errorf("no device in use; say which one to connect:\n  %s", strings.Join(names, "\n  "))
}

func runToggle(ref string) error {
	devs, err := loadConfig()
	if err != nil {
		return err
	}
	bz, err := newBluez()
	if err != nil {
		return err
	}
	defer bz.close()
	objs, err := bz.snapshot()
	if err != nil {
		return err
	}

	target, err := pickTarget(devs, objs, ref)
	if err != nil {
		return err
	}
	dev := objs.device(target.Address)
	if dev == nil {
		return fmt.Errorf("%s: %w", target, errUnknownDevice)
	}

	// Only one managed device is ever left unblocked.
	for _, m := range devs {
		other := objs.device(m.Address)
		if m.Address == target.Address || other == nil || other.blocked {
			continue
		}
		if err := bz.block(other); err != nil {
			fmt.Fprintf(os.Stderr, "warning: blocking %s: %v\n", m, err)
		}
	}

	state, err := bz.toggle(dev)
	if err != nil {
		return fmt.Errorf("%s: %w", target, err)
	}
	return Status{State: state, Device: target.Address, Name: target.Name}.print()
}
