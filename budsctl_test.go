package main

import (
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestNormalizeMAC(t *testing.T) {
	for in, want := range map[string]string{
		"AA:BB:CC:DD:EE:FF":   "AA:BB:CC:DD:EE:FF",
		"aa:bb:cc:dd:ee:ff\n": "AA:BB:CC:DD:EE:FF",
	} {
		if got, err := normalizeMAC(in); err != nil || got != want {
			t.Errorf("normalizeMAC(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "AA:BB:CC:DD:EE", "AA-BB-CC-DD-EE-FF", "GG:BB:CC:DD:EE:FF", `AA:BB:CC:DD:EE:FF"}`} {
		if got, err := normalizeMAC(in); err == nil {
			t.Errorf("normalizeMAC(%q) = %q; want error", in, got)
		}
	}
}

func TestMacFromPath(t *testing.T) {
	for path, want := range map[dbus.ObjectPath]string{
		"/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF":      "AA:BB:CC:DD:EE:FF",
		"/org/bluez/hci1/dev_AA_BB_CC_DD_EE_FF":      "AA:BB:CC:DD:EE:FF",
		"/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF/sep1": "",
		"/org/bluez/hci0":                            "",
		"":                                           "",
	} {
		if got := macFromPath(path); got != want {
			t.Errorf("macFromPath(%q) = %q; want %q", path, got, want)
		}
	}
}

func TestDeviceState(t *testing.T) {
	tests := []struct {
		dev  *device
		want DeviceState
	}{
		{nil, StateDisabled},
		{&device{paired: true, connected: true}, StateDisabled}, // adapter off
		{&device{powered: true}, StateDisabled},                 // not paired
		{&device{powered: true, paired: true, connected: true}, StateConnected},
		{&device{powered: true, paired: true, blocked: true}, StateBlocked},
		{&device{powered: true, paired: true}, StateConnecting},
	}
	for _, tt := range tests {
		if got := tt.dev.state(); got != tt.want {
			t.Errorf("%+v.state() = %q; want %q", tt.dev, got, tt.want)
		}
	}
}

func TestParseMetadataNodeName(t *testing.T) {
	out := "Found \"default\" metadata 39\n" +
		`update: id:0 key:'default.audio.sink' value:'{"name":"alsa_output.pci-0000_09_00.6.analog-stereo"}' type:'Spa:String:JSON'` + "\n"
	if got, want := parseMetadataNodeName(out), "alsa_output.pci-0000_09_00.6.analog-stereo"; got != want {
		t.Errorf("got %q; want %q", got, want)
	}
	if got := parseMetadataNodeName("Found \"default\" metadata 39\n"); got != "" {
		t.Errorf("got %q for unset key; want empty", got)
	}
}

func TestFindBluezNodes(t *testing.T) {
	dump := []byte(`[
	  {"id": 1, "type": "PipeWire:Interface:Core", "info": null},
	  {"id": 2, "type": "PipeWire:Interface:Node", "info": {"props": {"node.name": "alsa_output.pci", "media.class": "Audio/Sink", "priority.session": 1000}}},
	  {"id": 3, "type": "PipeWire:Interface:Node", "info": {"props": {"node.name": "bluez_output.AA_BB_CC_DD_EE_FF.1", "media.class": "Audio/Sink"}}},
	  {"id": 4, "type": "PipeWire:Interface:Node", "info": {"props": {"node.name": "bluez_input.AA_BB_CC_DD_EE_FF.0", "media.class": "Audio/Source"}}},
	  {"id": 5, "type": "PipeWire:Interface:Node", "info": {"props": {"node.name": "bluez_output.11_22_33_44_55_66.1", "media.class": "Audio/Sink"}}},
	  {"id": 6, "type": "PipeWire:Interface:Node", "info": {"props": {"node.name": "bluez_input.AA_BB_CC_DD_EE_FF.2", "media.class": "Stream/Input/Audio/Internal"}}}
	]`)
	sink, source := findBluezNodes(dump, "AA:BB:CC:DD:EE:FF")
	if sink != "bluez_output.AA_BB_CC_DD_EE_FF.1" || source != "bluez_input.AA_BB_CC_DD_EE_FF.0" {
		t.Errorf("got sink=%q source=%q", sink, source)
	}
	if sink, source := findBluezNodes(dump, "00:00:00:00:00:00"); sink != "" || source != "" {
		t.Errorf("unknown device: got sink=%q source=%q", sink, source)
	}
}

// fakeObjects builds a BlueZ snapshot with one powered adapter.
func fakeObjects(devs map[string][3]bool) objects {
	adapter := dbus.ObjectPath("/org/bluez/hci0")
	objs := objects{adapter: {adapterIface: {"Powered": dbus.MakeVariant(true)}}}
	for mac, f := range devs {
		path := dbus.ObjectPath(string(adapter) + "/dev_" + strings.ReplaceAll(mac, ":", "_"))
		objs[path] = map[string]map[string]dbus.Variant{deviceIface: {
			"Address":   dbus.MakeVariant(mac),
			"Adapter":   dbus.MakeVariant(adapter),
			"Paired":    dbus.MakeVariant(f[0]),
			"Connected": dbus.MakeVariant(f[1]),
			"Blocked":   dbus.MakeVariant(f[2]),
		}}
	}
	return objs
}

const (
	macA = "AA:AA:AA:AA:AA:AA"
	macB = "BB:BB:BB:BB:BB:BB"
	macC = "CC:CC:CC:CC:CC:CC"
)

var testDevs = []managedDevice{{"A", macA}, {"B", macB}, {"C", macC}}

func TestParseConfig(t *testing.T) {
	devs, err := parseConfig([]byte(`[{"name":"Buds","address":"aa:aa:aa:aa:aa:aa"}]`), "x")
	if err != nil || len(devs) != 1 || devs[0].Address != macA {
		t.Fatalf("got %v, %v", devs, err)
	}
	for _, bad := range []string{`[]`, `{`, `[{"name":"x","address":"nope"}]`} {
		if _, err := parseConfig([]byte(bad), "x"); err == nil {
			t.Errorf("parseConfig(%s): want error", bad)
		}
	}
	for _, ref := range []string{macA, "aa:aa:aa:aa:aa:aa", "buds"} {
		if _, ok := findManaged(devs, ref); !ok {
			t.Errorf("findManaged(%q) not found", ref)
		}
	}
	if _, ok := findManaged(devs, macB); ok {
		t.Error("findManaged matched an unlisted device")
	}
}

func TestSummarize(t *testing.T) {
	// {paired, connected, blocked}; C is not known to BlueZ at all.
	tests := []struct {
		devs      map[string][3]bool
		wantState DeviceState
		wantDev   string
	}{
		{map[string][3]bool{macA: {true, false, true}, macB: {true, false, true}}, StateBlocked, macA},
		{map[string][3]bool{macA: {true, false, true}, macB: {true, true, false}}, StateConnected, macB},
		{map[string][3]bool{macA: {true, false, false}, macB: {true, true, false}}, StateConnected, macB},
		{map[string][3]bool{macA: {true, false, true}, macB: {true, false, false}}, StateConnecting, macB},
		{map[string][3]bool{macB: {true, false, true}}, StateBlocked, macB},
		{map[string][3]bool{}, StateDisabled, macA},
	}
	for _, tt := range tests {
		got := summarize(testDevs, fakeObjects(tt.devs))
		if got.State != tt.wantState || got.Device != tt.wantDev {
			t.Errorf("summarize(%v) = %+v; want %s %s", tt.devs, got, tt.wantState, tt.wantDev)
		}
	}
}

func TestPickTarget(t *testing.T) {
	allBlocked := fakeObjects(map[string][3]bool{macA: {true, false, true}, macB: {true, false, true}})
	bInUse := fakeObjects(map[string][3]bool{macA: {true, false, true}, macB: {true, true, false}})

	if m, err := pickTarget(testDevs, allBlocked, "b"); err != nil || m.Address != macB {
		t.Errorf("by name: got %v, %v", m, err)
	}
	if _, err := pickTarget(testDevs, allBlocked, "DD:DD:DD:DD:DD:DD"); err == nil {
		t.Error("unlisted device: want error")
	}
	if m, err := pickTarget(testDevs, bInUse, ""); err != nil || m.Address != macB {
		t.Errorf("no arg, B in use: got %v, %v", m, err)
	}
	if _, err := pickTarget(testDevs, allBlocked, ""); err == nil {
		t.Error("no arg, nothing in use, several devices: want error")
	}
	if m, err := pickTarget(testDevs[:1], allBlocked, ""); err != nil || m.Address != macA {
		t.Errorf("no arg, single device: got %v, %v", m, err)
	}
}

func TestConnectedChange(t *testing.T) {
	sig := &dbus.Signal{
		Path: "/org/bluez/hci0/dev_AA_AA_AA_AA_AA_AA",
		Name: propsSignal,
		Body: []any{deviceIface, map[string]dbus.Variant{"Connected": dbus.MakeVariant(false)}, []string{}},
	}
	if mac, connected, ok := connectedChange(sig); !ok || mac != macA || connected {
		t.Errorf("got %q %v %v", mac, connected, ok)
	}
	sig.Body[1] = map[string]dbus.Variant{"RSSI": dbus.MakeVariant(int16(-60))}
	if _, _, ok := connectedChange(sig); ok {
		t.Error("unrelated property change reported as a connection change")
	}
}
