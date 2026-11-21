package admin

import (
	agentworkflow "github.com/mnhkahn/xiaoli/internal/agent/workflow"
	"testing"
	"time"
)

func TestPickOnlineDevice(t *testing.T) {
	devices := []Device{
		{DeviceID: "device-1"},
		{DeviceID: "device-2"},
		{DeviceID: "device-3"},
	}

	cases := []struct {
		name      string
		devices   []Device
		allowlist []string
		want      string
	}{
		{"empty allowlist returns first device", devices, nil, "device-1"},
		{"empty allowlist with empty device list", nil, nil, ""},
		{"allowlist matches first device", devices, []string{"device-1"}, "device-1"},
		{"allowlist matches middle device", devices, []string{"device-2"}, "device-2"},
		{"allowlist matches last device", devices, []string{"device-3"}, "device-3"},
		{"allowlist with no match returns empty", devices, []string{"device-99"}, ""},
		{"allowlist with multiple entries picks first online device that matches", devices, []string{"device-99", "device-2", "device-1"}, "device-1"},
		{"Mac hardwareUUID excluded when ESP32 MAC only", []Device{
			{DeviceID: "D3AEA19E-5592-54A4-A993-B4D8135AEA29"},
			{DeviceID: "28:84:85:8c:ef:f4"},
		}, []string{"28:84:85:8c:ef:f4"}, "28:84:85:8c:ef:f4"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := pickOnlineDevice(tc.devices, tc.allowlist)
			if got != tc.want {
				t.Fatalf("pickOnlineDevice(%v, %v) = %q, want %q", tc.devices, tc.allowlist, got, tc.want)
			}
		})
	}
}

func TestMorningGreetingSlotFiresAtConfiguredTime(t *testing.T) {
	cfg := testConfig()
	hour := 8
	minute := 0
	cfg.Workflows = parseWorkflows(map[string]settingsWorkflowDef{
		"morning_greeting": {
			Name: "早安问候", Enabled: true,
			Trigger: settingsWorkflowTrigger{Timezone: "Asia/Shanghai", AtHour: &hour, AtMinute: &minute},
			Agent:   settingsWorkflowAgent{Name: "dispatch_agent", Mode: "react", MaxSteps: 4, Timeout: "120s"},
		},
	})
	srv := NewServer(cfg)
	def := srv.workflowByID("morning_greeting")
	if def == nil || def.Trigger.Cron == nil {
		t.Fatal("morning_greeting workflow not found or has no cron spec")
	}
	cronSpec := def.Trigger.Cron
	before := time.Date(2026, 6, 4, 7, 59, 30, 0, time.FixedZone("CST", 8*3600))
	atTime := time.Date(2026, 6, 4, 8, 0, 0, 0, time.FixedZone("CST", 8*3600))
	later := time.Date(2026, 6, 4, 8, 0, 59, 0, time.FixedZone("CST", 8*3600))

	if slot := agentworkflow.CronSlot(*cronSpec, before); slot != nil {
		t.Fatalf("slot = %v before greeting time", *slot)
	}
	firstSlot := agentworkflow.CronSlot(*cronSpec, atTime)
	if firstSlot == nil {
		t.Fatal("slot is nil at greeting time")
	}
	secondSlot := agentworkflow.CronSlot(*cronSpec, later)
	if secondSlot == nil || *secondSlot != *firstSlot {
		t.Fatalf("slot within same minute = %v, want %v", secondSlot, firstSlot)
	}
}
