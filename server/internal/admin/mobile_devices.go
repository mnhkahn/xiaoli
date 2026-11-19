package admin

import (
	"sort"
	"strings"
	"time"

	agentchannel "github.com/mnhkahn/xiaoli/internal/agent/channel"
)

// Presence follows authenticated requests, including the existing SSE streams.
// Pairing remains durable; a server restart must not invent an online connection.
type mobilePresence struct {
	Connections int
	LastSeen    time.Time
}

func (m *mobileAPI) trackConnection(device string) func() {
	m.mu.Lock()
	if m.presence == nil {
		m.presence = make(map[string]mobilePresence)
	}
	p := m.presence[device]
	p.Connections++
	p.LastSeen = m.server.cfg.now()
	m.presence[device] = p
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		p := m.presence[device]
		p.Connections--
		p.LastSeen = m.server.cfg.now()
		m.presence[device] = p
	}
}

// Keep the legacy device fields intact without exposing registry ownership or
// token hashes. An Android HTTP client does not advertise remote MCP controls.
type listedDevice struct {
	Device
	Name   string `json:"name,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Online bool   `json:"online"`
}

func (s *AdminServer) pairedMobileDevices(user map[string]any) []listedDevice {
	if s.deviceRegistry == nil {
		return nil
	}
	owner := strings.TrimSpace(stringValue(user["sub"]))
	if owner == "" {
		return nil
	}
	var devices []listedDevice
	for _, paired := range s.deviceRegistry.DevicesForOwner(owner) {
		device := listedDevice{Device: Device{DeviceID: paired.DeviceID}, Name: paired.Name, Kind: paired.Kind}
		if s.mobile != nil {
			s.mobile.mu.Lock()
			presence := s.mobile.presence[paired.DeviceID]
			s.mobile.mu.Unlock()
			device.Online = presence.Connections > 0
			if !presence.LastSeen.IsZero() {
				device.LastActivity = float64(presence.LastSeen.UnixNano()) / 1e9
			}
		}
		devices = append(devices, device)
	}
	sort.Slice(devices, func(i, j int) bool { return devices[i].DeviceID < devices[j].DeviceID })
	return devices
}

func mobileChannel(device listedDevice) ChannelInfo {
	status := "offline"
	if device.Online {
		status = "online"
	}
	name := device.Name
	if name == "" {
		name = device.DeviceID
	}
	return ChannelInfo{
		ID: "android:" + device.DeviceID, Type: "android", DisplayName: name,
		Status: status, DeviceID: device.DeviceID, LastActivity: device.LastActivity,
		Capabilities: agentchannel.Capabilities{Text: true, Image: true, Audio: true},
		Raw:          map[string]any{"device": device},
	}
}
