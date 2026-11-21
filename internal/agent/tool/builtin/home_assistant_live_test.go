package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"testing"
	"time"
)

// Opt-in live read-only smoke test. Credentials are injected through the test
// process environment and never included in diagnostics or test artifacts.
func TestHALiveReadOnly(t *testing.T) {
	if os.Getenv("XIAOLI_HA_LIVE_TEST") != "1" {
		t.Skip("set XIAOLI_HA_LIVE_TEST=1 for live HA discovery")
	}
	c := HomeAssistantConfig{URL: os.Getenv("XIAOLI_HA_URL"), Token: os.Getenv("XIAOLI_HA_TOKEN")}
	if !c.Enabled() {
		t.Fatal("live HA URL and token are required")
	}
	raw, err := haRun(t, c, "ha_devices", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	var inventory struct {
		Devices    []haDeviceView `json:"devices"`
		Standalone []haEntityView `json:"standalone_entities"`
	}
	if err = json.Unmarshal([]byte(raw), &inventory); err != nil {
		t.Fatal("invalid inventory JSON")
	}
	entities := append([]haEntityView{}, inventory.Standalone...)
	for _, d := range inventory.Devices {
		entities = append(entities, d.Entities...)
	}
	if len(entities) == 0 {
		t.Fatal("no live entities found")
	}
	t.Logf("discovered %d physical devices and %d active entities", len(inventory.Devices), len(entities))
	inspected := 0
	withCommands := 0
	for _, e := range entities {
		// Inspect controls rather than enumerating every diagnostic sensor.
		if e.Type == "sensor" || e.Type == "binary_sensor" || e.State == "unavailable" || e.State == "unknown" {
			continue
		}
		args, _ := json.Marshal(map[string]string{"entity_id": e.EntityID})
		raw, err = haRun(t, c, "ha_commands", string(args))
		if err != nil {
			t.Fatalf("commands for %s: %v", e.EntityID, err)
		}
		var result struct {
			Entities []struct {
				Commands map[string]haService `json:"commands"`
			} `json:"entities"`
		}
		if err = json.Unmarshal([]byte(raw), &result); err != nil || len(result.Entities) != 1 {
			t.Fatal("invalid live commands response")
		}
		names := []string{}
		for name := range result.Entities[0].Commands {
			names = append(names, name)
		}
		sort.Strings(names)
		if len(names) > 0 {
			withCommands++
		}
		t.Logf("%s: %v", e.EntityID, names)
		inspected++
		if inspected >= 8 {
			break
		}
	}
	if withCommands == 0 {
		t.Fatal("no actionable live entities discovered")
	}
}

// This opt-in test controls only a newly-created helper and deletes it afterward.
func TestHALiveHelperControl(t *testing.T) {
	if os.Getenv("XIAOLI_HA_LIVE_CONTROL") != "1" {
		t.Skip("set XIAOLI_HA_LIVE_CONTROL=1 to create and control a temporary helper")
	}
	c := HomeAssistantConfig{URL: os.Getenv("XIAOLI_HA_URL"), Token: os.Getenv("XIAOLI_HA_TOKEN")}
	if !c.Enabled() {
		t.Fatal("live HA URL and token are required")
	}
	open := func() *haConnection {
		t.Helper()
		h, err := connectHA(context.Background(), c)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := open()
	var helper struct {
		ID string `json:"id"`
	}
	err := h.call("input_boolean/create", map[string]any{"name": fmt.Sprintf("Xiaoli HA smoke %d", time.Now().UnixNano()), "initial": false}, &helper)
	h.close()
	if err != nil {
		t.Fatal(err)
	}
	if helper.ID == "" {
		t.Fatal("HA did not return the created helper ID")
	}
	id := "input_boolean." + helper.ID
	defer func() {
		cleanup := open()
		defer cleanup.close()
		if err := cleanup.call("input_boolean/delete", map[string]any{"input_boolean_id": helper.ID}, nil); err != nil {
			t.Errorf("temporary helper cleanup failed (%s): %v", id, err)
			return
		}
		var states []haState
		if err := cleanup.call("get_states", nil, &states); err != nil {
			t.Errorf("helper cleanup verification: %v", err)
			return
		}
		for _, s := range states {
			if s.EntityID == id {
				t.Error("temporary helper still exists after cleanup")
				return
			}
		}
		t.Log("temporary helper deleted and removal verified")
	}()
	for _, desired := range []string{"on", "off"} {
		args, _ := json.Marshal(map[string]any{"entity_id": id, "command": "input_boolean.turn_" + desired})
		raw, err := haRun(t, c, "ha_control", string(args))
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Accepted bool    `json:"accepted"`
			Observed haState `json:"observed_state"`
		}
		if err = json.Unmarshal([]byte(raw), &result); err != nil || !result.Accepted || result.Observed.State != desired {
			t.Fatalf("helper %s state was not confirmed", desired)
		}
		t.Logf("ha_control accepted and read back helper state %s", desired)
	}
}
