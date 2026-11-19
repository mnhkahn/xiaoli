package admin

import (
	"encoding/json"
	"fmt"
	"github.com/mnhkahn/xiaoli/internal/event"
	"strings"
)

type mobileSource struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}
type mobileTool struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Status  string         `json:"status"`
	Elapsed int64          `json:"elapsed_ms"`
	Error   string         `json:"error,omitempty"`
	Sources []mobileSource `json:"sources,omitempty"`
}

func (m *mobileAPI) toolEventLocked(s *mobileSession, mid string, e event.Event) {
	data, _ := json.Marshal(e.Data)
	var value struct {
		ID      string         `json:"call_id"`
		Name    string         `json:"name"`
		Elapsed int64          `json:"elapsed_ms"`
		Error   string         `json:"error"`
		Sources []mobileSource `json:"sources"`
	}
	if json.Unmarshal(data, &value) != nil || value.Name == "" {
		return
	}
	for i := range s.Messages {
		msg := &s.Messages[i]
		if msg.ID != mid {
			continue
		}
		if e.Type == event.TypeAgentToolStarted {
			if len(msg.Tools) >= 64 {
				return
			}
			id := value.ID
			if id == "" {
				id = fmt.Sprintf("%s-%d", mid, len(msg.Tools))
			}
			msg.Tools = append(msg.Tools, mobileTool{ID: id, Name: value.Name, Status: "running"})
		} else {
			for j := len(msg.Tools) - 1; j >= 0; j-- {
				run := &msg.Tools[j]
				if value.ID != "" && run.ID != value.ID || run.Name != value.Name || run.Status != "running" {
					continue
				}
				run.Status = "complete"
				run.Elapsed = value.Elapsed
				run.Sources = value.Sources
				if value.Error != "" {
					run.Status = "error"
					run.Error = "执行失败"
					if strings.Contains(value.Error, "timeout") || strings.Contains(value.Error, "deadline") {
						run.Error = "请求超时"
					}
				}
				break
			}
		}
		if len(msg.Tools) > 0 {
			m.emitLocked(s, "tool", map[string]any{"message_id": mid, "tools": append([]mobileTool{}, msg.Tools...)})
		}
		return
	}
}
