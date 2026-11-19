package admin

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type mobileProfile struct {
	Instructions  string `json:"instructions"`
	MemoryEnabled bool   `json:"memory_enabled"`
	DefaultModel  string `json:"default_model"`
}

func (m *mobileAPI) profilePath(device string) string {
	return filepath.Join(m.dir, fmt.Sprintf("profile-%x.json", sha256.Sum256([]byte(device))))
}
func (m *mobileAPI) loadProfile(device string) mobileProfile {
	profile := mobileProfile{MemoryEnabled: true}
	data, err := os.ReadFile(m.profilePath(device))
	if err == nil {
		_ = json.Unmarshal(data, &profile)
	}
	return profile
}
func (m *mobileAPI) profile(w http.ResponseWriter, r *http.Request, device string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	profile := m.loadProfile(device)
	if r.Method == "PATCH" {
		var patch struct {
			Instructions  *string `json:"instructions"`
			MemoryEnabled *bool   `json:"memory_enabled"`
			DefaultModel  *string `json:"default_model"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&patch) != nil {
			mobileError(w, 400, "设置格式无效")
			return
		}
		if patch.Instructions != nil {
			if len([]rune(*patch.Instructions)) > 4000 {
				mobileError(w, 400, "自定义说明最多 4000 字")
				return
			}
			profile.Instructions = strings.TrimSpace(*patch.Instructions)
		}
		if patch.MemoryEnabled != nil {
			profile.MemoryEnabled = *patch.MemoryEnabled
		}
		if patch.DefaultModel != nil {
			if *patch.DefaultModel != "" {
				if _, ok := m.server.cfg.GoLLMModelConfigs[*patch.DefaultModel]; !ok {
					mobileError(w, 400, "模型未配置")
					return
				}
			}
			profile.DefaultModel = *patch.DefaultModel
		}
		data, _ := json.Marshal(profile)
		temp, err := os.CreateTemp(m.dir, "profile-*.tmp")
		if err != nil {
			mobileError(w, 500, "保存设置失败")
			return
		}
		name := temp.Name()
		defer os.Remove(name)
		if _, err = temp.Write(data); err == nil {
			err = temp.Sync()
		}
		closeErr := temp.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(name, m.profilePath(device))
		}
		if err != nil {
			mobileError(w, 500, "保存设置失败")
			return
		}
	} else if r.Method != "GET" {
		mobileError(w, 405, "请求方法无效")
		return
	}
	writeJSON(w, 200, profile)
}
func (m *mobileAPI) memories(w http.ResponseWriter, r *http.Request, device string) {
	if m.server.agent == nil {
		mobileError(w, 503, "记忆不可用")
		return
	}
	backend := m.server.agent.MobileMemory(device)
	if backend == nil {
		mobileError(w, 503, "记忆存储不可用")
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.Method == "PUT" || r.Method == "DELETE" {
		var b struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&b) != nil {
			mobileError(w, 400, "记忆格式无效")
			return
		}
		b.Key = strings.TrimSpace(b.Key)
		b.Value = strings.TrimSpace(b.Value)
		if b.Key == "" || len([]rune(b.Key)) > 100 || len([]rune(b.Value)) > 4000 {
			mobileError(w, 400, "记忆内容超出限制")
			return
		}
		var err error
		if r.Method == "DELETE" {
			err = backend.Forget(r.Context(), b.Key)
		} else {
			current, e := backend.List(r.Context())
			if e != nil {
				mobileError(w, 500, "读取记忆失败")
				return
			}
			if len(current) >= 100 && current[b.Key] == "" {
				mobileError(w, 400, "最多保存 100 条记忆")
				return
			}
			if b.Value == "" {
				mobileError(w, 400, "请输入记忆内容")
				return
			}
			err = backend.Save(r.Context(), b.Key, b.Value)
		}
		if err != nil {
			mobileError(w, 500, "保存记忆失败")
			return
		}
	} else if r.Method != "GET" {
		mobileError(w, 405, "请求方法无效")
		return
	}
	items, err := backend.List(r.Context())
	if err != nil {
		mobileError(w, 500, "读取记忆失败")
		return
	}
	writeJSON(w, 200, map[string]any{"memories": items})
}
