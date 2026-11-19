package admin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func deviceListResponse(t *testing.T, s *AdminServer, owner, path string) string {
	t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	w := httptest.NewRecorder()
	user := map[string]any{"sub": owner}
	if strings.HasSuffix(path, "channels") {
		s.handleChannels(w, r, user)
	} else {
		s.handleDevices(w, r, user)
	}
	if w.Code != 200 {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
	}
	for _, secret := range []string{"token_hash", "\"owner\""} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatalf("registry secrets exposed: %s", w.Body.String())
		}
	}
	return w.Body.String()
}

func TestMobileDeviceListingIncludesPairingsAndPreservesLegacyChannels(t *testing.T) {
	f := newMobileFixture(t)
	code, _, _ := f.s.deviceRegistry.CreatePairing("another-owner")
	if _, _, err := f.s.deviceRegistry.Claim(code, "other-phone", "private phone", "android"); err != nil {
		t.Fatal(err)
	}
	var legacyTablet atomic.Bool
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if legacyTablet.Load() {
			writeJSON(w, 200, map[string]any{"devices": []Device{{DeviceID: f.device, MCPReady: true, ToolCount: 2}}})
			return
		}
		writeJSON(w, 200, map[string]any{"devices": []Device{{DeviceID: "legacy-board", MCPReady: true, ToolCount: 3}, {DeviceID: "other-phone"}}})
	}))
	defer bridge.Close()
	f.s.bridge = NewBridgeClient(bridge.URL, nil)
	f.s.cfg.WeChatEnabled = true
	f.s.cfg.WeChatBotToken = "test-bot"
	for _, path := range []string{"/admin/api/devices", "/admin/api/channels"} {
		body := deviceListResponse(t, f.s, "owner", path)
		if !strings.Contains(body, "phone-one") || !strings.Contains(body, "legacy-board") || strings.Contains(body, "other-phone") {
			t.Fatalf("incorrect visible devices: %s", body)
		}
		if strings.HasSuffix(path, "channels") {
			if !strings.Contains(body, "wechat") {
				t.Fatal("existing WeChat channel disappeared")
			}
			var payload struct {
				Channels []ChannelInfo `json:"channels"`
			}
			if err := json.Unmarshal([]byte(body), &payload); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, channel := range payload.Channels {
				if channel.DeviceID == f.device {
					found = true
					if channel.Type != "android" || channel.DisplayName != "手机" || channel.Status != "offline" || channel.Capabilities.Tools || channel.Capabilities.Video || channel.LastActivity == 0 {
						t.Fatalf("incorrect mobile channel: %#v", channel)
					}
				}
			}
			if !found {
				t.Fatal("mobile channel missing")
			}
		}
	}
	// A paired tablet using the old WebSocket protocol must remain one legacy
	// channel, retaining its remote tools instead of becoming a duplicate phone.
	legacyTablet.Store(true)
	var payload struct {
		Channels []ChannelInfo `json:"channels"`
	}
	json.Unmarshal([]byte(deviceListResponse(t, f.s, "owner", "/admin/api/channels")), &payload)
	count := 0
	for _, channel := range payload.Channels {
		if channel.DeviceID == f.device {
			count++
			if channel.Type != "esp32" || !channel.Capabilities.Tools {
				t.Fatalf("legacy tablet changed: %#v", channel)
			}
		}
	}
	if count != 1 {
		t.Fatalf("duplicate paired device: %d", count)
	}
}

func TestMobilePresenceTracksAuthenticatedStreamsAndDisconnects(t *testing.T) {
	f := newMobileFixture(t)
	server := httptest.NewServer(f.s)
	defer server.Close()
	open := func(token string) (context.CancelFunc, *http.Response) {
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/mobile/v1/activity", nil)
		req.Header.Set("Device-Id", f.device)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		return cancel, res
	}
	get := func() listedDevice { return f.s.pairedMobileDevices(map[string]any{"sub": "owner"})[0] }
	last := get().LastActivity
	cancelBad, bad := open("wrong-token")
	io.Copy(io.Discard, bad.Body)
	bad.Body.Close()
	cancelBad()
	if bad.StatusCode != 401 || get().Online || get().LastActivity != last {
		t.Fatal("bad token changed presence")
	}
	cancelA, a := open(f.token)
	defer cancelA()
	defer a.Body.Close()
	cancelB, b := open(f.token)
	defer cancelB()
	defer b.Body.Close()
	if !get().Online {
		t.Fatal("active SSE streams not online")
	}
	// Wait on server request cleanup, not a fixed sleep; closing one stream
	// must not hide a second still-connected subscription.
	waitConnections := func(want int) {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			f.s.mobile.mu.Lock()
			n := f.s.mobile.presence[f.device].Connections
			f.s.mobile.mu.Unlock()
			if n == want {
				return
			}
			time.Sleep(time.Millisecond * 5)
		}
		t.Fatalf("connection count did not become %d", want)
	}
	cancelA()
	a.Body.Close()
	waitConnections(1)
	if !get().Online {
		t.Fatal("closing one stream hid a connected device")
	}
	cancelB()
	b.Body.Close()
	waitConnections(0)
	if get().Online || get().LastActivity == 0 {
		t.Fatal("disconnected phone should remain paired, offline, with recent activity")
	}
	restarted := NewServer(f.s.cfg)
	devices := restarted.pairedMobileDevices(map[string]any{"sub": "owner"})
	if len(devices) != 1 || devices[0].Online || devices[0].LastActivity != 0 {
		t.Fatalf("restart invented presence or lost pairing: %#v", devices)
	}
}

func TestMobileDevicesRemainVisibleWhenLegacyBridgeFails(t *testing.T) {
	f := newMobileFixture(t)
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer bridge.Close()
	f.s.bridge = NewBridgeClient(bridge.URL, nil)
	for _, path := range []string{"/admin/api/devices", "/admin/api/channels"} {
		body := deviceListResponse(t, f.s, "owner", path)
		if !strings.Contains(body, f.device) || !strings.Contains(body, "device_error") {
			t.Fatal(body)
		}
	}
}
