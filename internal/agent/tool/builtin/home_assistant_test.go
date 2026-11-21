package builtin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const haTestStates = `[
 {"entity_id":"light.living","state":"off","attributes":{"friendly_name":"客厅灯","supported_color_modes":["brightness"],"supported_features":0}},
 {"entity_id":"sensor.temperature","state":"22","attributes":{"device_class":"temperature","unit_of_measurement":"°C"}},
 {"entity_id":"media_player.projector","state":"on","attributes":{"supported_features":4}},
 {"entity_id":"light.missing","state":"unavailable","attributes":{}},
 {"entity_id":"sensor.disabled","state":"0","attributes":{}},
 {"entity_id":"switch.free","state":"on","attributes":{}}
]`
const haTestServices = `{
 "light":{"turn_on":{"target":{"entity":{"domain":"light"}},"fields":{"brightness_pct":{"filter":{"attribute":{"supported_color_modes":["brightness","hs"]}},"selector":{"number":{"min":0,"max":100}}},"rgb_color":{"filter":{"attribute":{"supported_color_modes":["rgb"]}}}}},"turn_off":{"target":{},"fields":{}}},
 "media_player":{"volume_set":{"target":{"entity":{"domain":"media_player","supported_features":[4]}},"fields":{"volume_level":{"required":true,"selector":{"number":{"min":0,"max":1}}}}},"media_play":{"target":{"entity":{"supported_features":[16384]}},"fields":{}},"toggle":{"target":{"entity":{"supported_features":[[128,256]]}},"fields":{}}},
 "custom":{"set_level":{"target":{"entity":{"domain":"light"}},"fields":{"level":{"required":true}},"response":{"optional":false}}},
 "sensor":{},"homeassistant":{"restart":{"fields":{}}}
}`

type haFixture struct {
	mu            sync.Mutex
	calls         []map[string]any
	authInvalid   bool
	serviceError  bool
	readbackError bool
	dropControl   bool
	on            bool
}

func (f *haFixture) server(t *testing.T) HomeAssistantConfig {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/websocket" || r.URL.RawQuery != "" {
			t.Errorf("unexpected URL %s", r.URL)
			http.NotFound(w, r)
			return
		}
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		c.WriteJSON(map[string]any{"type": "auth_required"})
		var auth map[string]any
		if c.ReadJSON(&auth) != nil {
			return
		}
		if auth["access_token"] != "private-test-token" {
			t.Error("token not sent in auth")
		}
		if f.authInvalid {
			c.WriteJSON(map[string]any{"type": "auth_invalid", "message": "private-test-token"})
			return
		}
		c.WriteJSON(map[string]any{"type": "auth_ok"})
		for {
			var m map[string]any
			if c.ReadJSON(&m) != nil {
				return
			}
			f.mu.Lock()
			f.calls = append(f.calls, m)
			f.mu.Unlock()
			result := json.RawMessage(`null`)
			success := true
			code := ""
			switch m["type"] {
			case "get_states":
				result = json.RawMessage(haTestStates)
				if f.on {
					result = json.RawMessage(strings.Replace(haTestStates, `"state":"off"`, `"state":"on"`, 1))
					if f.readbackError {
						success = false
						code = "unauthorized"
					}
				}
			case "get_services":
				result = json.RawMessage(haTestServices)
			case "config/device_registry/list":
				result = json.RawMessage(`[{"id":"d1","name":"original","name_by_user":"客厅设备","manufacturer":"Xiaomi","model":"light","area_id":"living"},{"id":"d2","name":"empty device","area_id":"living"}]`)
			case "config/entity_registry/list":
				result = json.RawMessage(`[{"entity_id":"light.living","device_id":"d1"},{"entity_id":"sensor.temperature","device_id":"d1","area_id":"bedroom"},{"entity_id":"sensor.disabled","disabled_by":"user"}]`)
			case "config/area_registry/list":
				result = json.RawMessage(`[{"area_id":"living","name":"客厅"},{"area_id":"bedroom","name":"卧室"}]`)
			case "call_service":
				if m["return_response"] == true {
					result = json.RawMessage(`{"response":{"result":"ok"}}`)
				}
				if f.dropControl {
					return
				}
				if f.serviceError {
					success = false
					code = "service_validation_error"
				} else {
					f.on = true
				}
			default:
				t.Errorf("unexpected message %v", m)
			}
			c.WriteJSON(map[string]any{"type": "result", "id": m["id"], "success": success, "result": result, "error": map[string]any{"code": code, "message": "private-test-token"}})
		}
	}))
	t.Cleanup(srv.Close)
	return HomeAssistantConfig{URL: srv.URL + "/?external_auth=1", Token: "private-test-token"}
}
func (f *haFixture) controlCalls() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []map[string]any{}
	for _, m := range f.calls {
		if m["type"] == "call_service" {
			out = append(out, m)
		}
	}
	return out
}
func haRun(t *testing.T, c HomeAssistantConfig, name, args string) (string, error) {
	t.Helper()
	return (&HomeAssistantTool{config: c, name: name}).InvokableRun(context.Background(), args)
}
func TestHAInventory(t *testing.T) {
	f := &haFixture{}
	c := f.server(t)
	raw, err := haRun(t, c, "ha_devices", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Devices    []haDeviceView `json:"devices"`
		Standalone []haEntityView `json:"standalone_entities"`
	}
	if err = json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Devices) != 2 || result.Devices[0].Name != "客厅设备" || result.Devices[0].Area != "客厅" || len(result.Devices[0].Types) != 2 || len(result.Devices[0].Entities) != 2 {
		t.Fatalf("inventory %s", raw)
	}
	if result.Devices[0].Entities[1].Area != "卧室" {
		t.Fatalf("entity area override missing: %s", raw)
	}
	if strings.Contains(raw, "sensor.disabled") || !strings.Contains(raw, "switch.free") || strings.Contains(raw, c.Token) {
		t.Fatalf("bad inventory %s", raw)
	}
	filtered, err := haRun(t, c, "ha_devices", `{"query":"XIAOMI"}`)
	if err != nil || strings.Contains(filtered, "switch.free") || !strings.Contains(filtered, "客厅设备") {
		t.Fatalf("filter %s %v", filtered, err)
	}
}
func TestHACommands(t *testing.T) {
	f := &haFixture{}
	c := f.server(t)
	raw, err := haRun(t, c, "ha_commands", `{"entity_id":"light.living"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, "light.turn_on") || !strings.Contains(raw, "brightness_pct") || strings.Contains(raw, "rgb_color") || strings.Contains(raw, "homeassistant.restart") {
		t.Fatalf("commands %s", raw)
	}
	raw, err = haRun(t, c, "ha_commands", `{"device_id":"d1"}`)
	if err != nil || !strings.Contains(raw, "sensor.temperature") {
		t.Fatalf("device commands %s %v", raw, err)
	}
	raw, err = haRun(t, c, "ha_commands", `{"entity_id":"media_player.projector"}`)
	if err != nil || !strings.Contains(raw, "volume_set") || strings.Contains(raw, "media_player.media_play") || strings.Contains(raw, "toggle") {
		t.Fatalf("feature constraints %s %v", raw, err)
	}
	raw, err = haRun(t, c, "ha_commands", `{"entity_id":"sensor.temperature"}`)
	if err != nil || !strings.Contains(raw, `"commands":{}`) {
		t.Fatalf("sensor commands %s %v", raw, err)
	}
}
func TestHAControlAndReadback(t *testing.T) {
	f := &haFixture{}
	c := f.server(t)
	raw, err := haRun(t, c, "ha_control", `{"entity_id":"light.living","command":"light.turn_on","data":{"brightness_pct":40}}`)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	json.Unmarshal([]byte(raw), &result)
	if result["accepted"] != true || result["physical_effect_confirmed"] != false || result["observed_state"].(map[string]any)["state"] != "on" {
		t.Fatalf("readback %s", raw)
	}
	calls := f.controlCalls()
	if len(calls) != 1 || calls[0]["target"].(map[string]any)["entity_id"] != "light.living" || calls[0]["service_data"].(map[string]any)["brightness_pct"] != float64(40) {
		t.Fatalf("calls %#v", calls)
	}
}
func TestHARejectsInvalidControlWithoutSideEffects(t *testing.T) {
	tests := []string{
		`{"entity_id":"all","command":"light.turn_on"}`,
		`{"entity_id":"light.fake","command":"light.turn_on"}`,
		`{"entity_id":"light.missing","command":"light.turn_on"}`,
		`{"entity_id":"sensor.temperature","command":"light.turn_on"}`,
		`{"entity_id":"light.living","command":"homeassistant.restart"}`,
		`{"entity_id":"media_player.projector","command":"media_player.media_play"}`,
		`{"entity_id":"media_player.projector","command":"media_player.volume_set"}`,
		`{"entity_id":"light.living","command":"light.turn_on","data":{"rgb_color":[1,2,3]}}`,
		`{"entity_id":"light.living","command":"light.turn_on","data":{"entity_id":"all"}}`,
		`{"entity_id":"light.living","command":"light.turn_on","data":{"area_id":"living"}}`,
		`{"entity_id":"light.living","command":"light.turn_on","data":{"unknown":true}}`,
		`{"entity_id":"light.living","command":"light.turn_on","data":{"brightness_pct":101}}`,
		`{"entity_id":"light.living","command":"light.turn_on","data":{"brightness_pct":"40"}}`,
		`{"entity_id":"media_player.projector","command":"media_player.volume_set","data":{"volume_level":null}}`,
		`{"entity_id":"light.living","command":"light.turn_on","target":{"entity_id":"all"}}`,
	}
	for _, args := range tests {
		t.Run(args, func(t *testing.T) {
			f := &haFixture{}
			c := f.server(t)
			_, err := haRun(t, c, "ha_control", args)
			if err == nil {
				t.Fatal("expected rejection")
			}
			if len(f.controlCalls()) != 0 {
				t.Fatal("control was sent")
			}
		})
	}
}
func TestHAErrorsAndUnknownOutcome(t *testing.T) {
	for _, mode := range []string{"auth", "service", "readback", "drop"} {
		t.Run(mode, func(t *testing.T) {
			f := &haFixture{authInvalid: mode == "auth", serviceError: mode == "service", readbackError: mode == "readback", dropControl: mode == "drop"}
			c := f.server(t)
			raw, err := haRun(t, c, "ha_control", `{"entity_id":"light.living","command":"light.turn_on"}`)
			if strings.Contains(raw, c.Token) || (err != nil && strings.Contains(err.Error(), c.Token)) {
				t.Fatal("token leaked")
			}
			if mode == "readback" {
				if err != nil || !strings.Contains(raw, `"accepted":true`) || !strings.Contains(raw, "state_readback_error") {
					t.Fatalf("lost accepted result: %s %v", raw, err)
				}
			} else if err == nil {
				t.Fatalf("expected error: %s", raw)
			}
			if mode == "drop" && !strings.Contains(err.Error(), "outcome may be unknown") {
				t.Fatal(err)
			}
			if mode != "auth" && len(f.controlCalls()) != 1 {
				t.Fatal("control unexpectedly retried")
			}
		})
	}
}
func TestHACancellationAndConfig(t *testing.T) {
	if NewHomeAssistantTools(HomeAssistantConfig{URL: "https://example.com"}) != nil {
		t.Fatal("missing token enabled tools")
	}
	if _, err := connectHA(context.Background(), HomeAssistantConfig{URL: "https://user:secret@example.com"}); err == nil {
		t.Fatal("accepted embedded credentials")
	}
	f := &haFixture{}
	c := f.server(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := connectHA(ctx, c)
	if err == nil {
		t.Fatal("cancel ignored")
	}
	raw, err := haRun(t, c, "ha_commands", `{}`)
	if err == nil {
		t.Fatalf("missing target accepted: %s", raw)
	}
	// A peer that never completes authentication must unblock on cancellation.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err == nil {
			defer conn.Close()
			conn.ReadMessage()
		}
	}))
	defer srv.Close()
	ctx, cancel = context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = connectHA(ctx, HomeAssistantConfig{URL: srv.URL, Token: "test"})
	if err == nil || time.Since(start) > time.Second {
		t.Fatal("handshake cancellation did not interrupt read", err)
	}
}

func TestHACrossDomainResponseService(t *testing.T) {
	f := &haFixture{}
	c := f.server(t)
	raw, err := haRun(t, c, "ha_control", `{"entity_id":"light.living","command":"custom.set_level","data":{"level":5}}`)
	if err != nil || !strings.Contains(raw, `"service_response":{"result":"ok"}`) {
		t.Fatalf("custom response service: %s %v", raw, err)
	}
	calls := f.controlCalls()
	if len(calls) != 1 || calls[0]["return_response"] != true {
		t.Fatal("did not request response", calls)
	}
}
