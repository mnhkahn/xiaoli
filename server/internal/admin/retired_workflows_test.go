package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	agentworkflow "github.com/mnhkahn/xiaoli/internal/agent/workflow"
)

func TestPersistentSettingsIgnoreRetiredStudyMonitor(t *testing.T) {
	defs := parseWorkflows(map[string]settingsWorkflowDef{
		"study_monitor":   {Enabled: true, Trigger: settingsWorkflowTrigger{Every: "10m"}},
		"device_reminder": {Enabled: true, Trigger: settingsWorkflowTrigger{Every: "10m"}},
	})
	if len(defs) != 1 || defs[0].ID != "device_reminder" {
		t.Fatalf("workflows = %+v", defs)
	}
}

func TestLegacyAgentReminderDoesNotInvokeDevice(t *testing.T) {
	srv := NewServer(testConfig())
	if err := srv.runReminderAction(context.Background(), agentworkflow.Definition{}, time.Now(), "agent"); err == nil {
		t.Fatal("legacy study action accepted")
	}
}

func TestNotifyReminderSendsPlainTextAndReportsRejection(t *testing.T) {
	for _, code := range []int{0, 19001} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload struct {
					MsgType string `json:"msg_type"`
					Content struct {
						Text string `json:"text"`
					} `json:"content"`
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				if payload.MsgType != "text" || payload.Content.Text != "喝水提醒" {
					t.Errorf("payload=%+v", payload)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": code})
			}))
			defer webhook.Close()
			cfg := testConfig()
			cfg.LarkWebhookURL = webhook.URL
			srv := NewServer(cfg)
			err := srv.runNotifyAction(context.Background(), agentworkflow.Definition{Metadata: map[string]any{"text": "喝水提醒"}}, time.Now())
			if (err != nil) != (code != 0) {
				t.Fatalf("code=%d error=%v", code, err)
			}
		})
	}
}
