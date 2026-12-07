package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// managedDevice is a device budsctl is allowed to connect and will block
// after every disconnect.
type managedDevice struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

func (m managedDevice) String() string {
	if m.Name == "" {
		return m.Address
	}
	return fmt.Sprintf("%s (%s)", m.Name, m.Address)
}

func configPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "budsctl", "devices.json")
}

// loadConfig reads the list of managed devices. It is cheap and re-read on
// every use, so edits take effect without restarting anything.
func loadConfig() ([]managedDevice, error) {
	path := configPath()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read device list: %w", err)
	}
	return parseConfig(data, path)
}

func parseConfig(data []byte, path string) ([]managedDevice, error) {
	var devs []managedDevice
	if err := json.Unmarshal(data, &devs); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if len(devs) == 0 {
		return nil, fmt.Errorf("no devices listed in %s", path)
	}
	for i := range devs {
		mac, err := normalizeMAC(devs[i].Address)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		devs[i].Address = mac
	}
	return devs, nil
}

// findManaged looks a device up by MAC address or (case-insensitive) name.
func findManaged(devs []managedDevice, ref string) (managedDevice, bool) {
	mac, _ := normalizeMAC(ref)
	for _, d := range devs {
		if d.Address == mac || (d.Name != "" && strings.EqualFold(d.Name, strings.TrimSpace(ref))) {
			return d, true
		}
	}
	return managedDevice{}, false
}
