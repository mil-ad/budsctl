package main

import (
	"context"
	"encoding/json"
	"log"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	// How long to wait for PipeWire to create the audio nodes after BlueZ
	// reports the device as connected.
	nodeWaitTimeout  = 15 * time.Second
	nodePollInterval = 500 * time.Millisecond
)

// audioSwitcher points the PipeWire default sink/source at a Bluetooth device
// while it is connected, and puts the previous defaults back afterwards.
type audioSwitcher struct {
	mu     sync.Mutex
	mac    string             // device the defaults currently point at
	prev   *previousAudio     // defaults to restore; nil if nothing is saved
	cancel context.CancelFunc // stops a pending switch
}

// previousAudio holds the node names that were the defaults before we switched.
type previousAudio struct {
	sink   string
	source string
}

// connected is called when a managed device connects. It returns
// immediately; the switch happens once PipeWire has created the nodes.
func (a *audioSwitcher) connected(mac string) {
	for _, tool := range []string{"pw-metadata", "pw-dump"} {
		if _, err := exec.LookPath(tool); err != nil {
			log.Printf("audio switch: %s not found, skipping (install pipewire)", tool)
			return
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		a.cancel()
	}
	a.mac = mac
	// Keep an existing snapshot: when switching from one Bluetooth device to
	// another we want to go back to what was in use before the first one.
	if a.prev == nil {
		// Save the runtime defaults — what the user is actually listening
		// on, which may differ from the configured (persistent) defaults.
		a.prev = &previousAudio{
			sink:   restorable(runtimeDefault("default.audio.sink")),
			source: restorable(runtimeDefault("default.audio.source")),
		}
		log.Printf("audio switch: saved previous sink=%q source=%q", a.prev.sink, a.prev.source)
	}

	ctx, cancel := context.WithTimeout(context.Background(), nodeWaitTimeout)
	a.cancel = cancel
	go a.switchWhenReady(ctx, mac)
}

// disconnected is called when a managed device disconnects. It only acts if
// that device is the one audio was last switched to.
func (a *audioSwitcher) disconnected(mac string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.mac != mac {
		return
	}
	a.mac = ""
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	prev := a.prev
	a.prev = nil
	if prev == nil {
		return
	}
	if _, err := exec.LookPath("pw-metadata"); err != nil {
		return
	}
	a.setDefault("sink", prev.sink)
	a.setDefault("source", prev.source)
}

func (a *audioSwitcher) switchWhenReady(ctx context.Context, mac string) {
	var sink, source string
	for {
		sink, source = bluezNodes(ctx, mac)
		if sink != "" {
			break
		}
		select {
		case <-ctx.Done():
			if ctx.Err() == context.DeadlineExceeded {
				log.Printf("audio switch: no PipeWire sink appeared for %s", mac)
			}
			return
		case <-time.After(nodePollInterval):
		}
	}
	// The source (HFP microphone) is best-effort and may show up a moment
	// after the sink, so look once more if it wasn't there.
	if source == "" {
		select {
		case <-ctx.Done():
			return
		case <-time.After(nodePollInterval):
		}
		_, source = bluezNodes(ctx, mac)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() != nil {
		return // disconnected (or superseded) in the meantime
	}
	a.setDefault("sink", sink)
	a.setDefault("source", source)
}

// setDefault sets the configured default sink or source by node name. This
// tells WirePlumber the user's preferred device, so it re-routes streams
// there. An empty name is a no-op.
func (a *audioSwitcher) setDefault(kind, nodeName string) {
	if nodeName == "" {
		return
	}
	value, _ := json.Marshal(map[string]string{"name": nodeName})
	key := "default.configured.audio." + kind
	if err := exec.Command("pw-metadata", "0", key, string(value), "Spa:String:JSON").Run(); err != nil {
		log.Printf("audio switch: failed to set %s to %q: %v", key, nodeName, err)
		return
	}
	log.Printf("audio switch: set %s to %q", key, nodeName)
}

// restorable filters out defaults that make no sense to go back to: another
// Bluetooth device's node is either about to vanish or already gone.
func restorable(nodeName string) string {
	if strings.HasPrefix(nodeName, "bluez_") {
		return ""
	}
	return nodeName
}

// runtimeDefault reads a key such as "default.audio.sink" from pw-metadata
// and returns the node name, or "" if it is not set.
func runtimeDefault(key string) string {
	out, err := exec.Command("pw-metadata", "0", key).Output()
	if err != nil {
		return ""
	}
	return parseMetadataNodeName(string(out))
}

// parseMetadataNodeName extracts the node name from pw-metadata output like:
//
//	update: id:0 key:'default.audio.sink' value:'{"name":"..."}' type:'Spa:String:JSON'
func parseMetadataNodeName(out string) string {
	const prefix = "value:'"
	i := strings.Index(out, prefix)
	if i < 0 {
		return ""
	}
	out = out[i+len(prefix):]
	j := strings.Index(out, "' type:")
	if j < 0 {
		return ""
	}
	var v struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(out[:j]), &v); err != nil {
		return ""
	}
	return v.Name
}

// bluezNodes returns the names of the PipeWire sink and source nodes that
// belong to the Bluetooth device, or "" for the ones that don't exist (yet).
func bluezNodes(ctx context.Context, mac string) (sink, source string) {
	out, err := exec.CommandContext(ctx, "pw-dump").Output()
	if err != nil {
		return "", ""
	}
	return findBluezNodes(out, mac)
}

// findBluezNodes picks the device's nodes out of pw-dump output. Node names
// look like "bluez_output.AA_BB_CC_DD_EE_FF.1"; the suffix depends on the
// PipeWire version and the active profile, so it can't be predicted.
func findBluezNodes(dump []byte, mac string) (sink, source string) {
	var objs []struct {
		Type string `json:"type"`
		Info struct {
			Props map[string]any `json:"props"`
		} `json:"info"`
	}
	if err := json.Unmarshal(dump, &objs); err != nil {
		return "", ""
	}

	id := strings.ReplaceAll(mac, ":", "_")
	matches := func(name, prefix string) bool {
		return name == prefix+id || strings.HasPrefix(name, prefix+id+".")
	}
	for _, o := range objs {
		if o.Type != "PipeWire:Interface:Node" {
			continue
		}
		name, _ := o.Info.Props["node.name"].(string)
		class, _ := o.Info.Props["media.class"].(string)
		switch {
		case class == "Audio/Sink" && matches(name, "bluez_output."):
			sink = name
		case class == "Audio/Source" && matches(name, "bluez_input."):
			source = name
		}
	}
	return sink, source
}
