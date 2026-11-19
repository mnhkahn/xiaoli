package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type mobileTask struct {
	ID             string    `json:"id"`
	Device         string    `json:"-"`
	Owner          string    `json:"owner"`
	SessionID      string    `json:"session_id"`
	Title          string    `json:"title"`
	Prompt         string    `json:"prompt"`
	Next           time.Time `json:"next"`
	Timezone       string    `json:"timezone"`
	Repeat         string    `json:"repeat"`
	Paused         bool      `json:"paused"`
	PendingRequest string    `json:"pending_request,omitempty"`
	LastRequest    string    `json:"last_request,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
}

func (m *mobileAPI) loadTasks() {
	m.tasks = map[string]*mobileTask{}
	paths, _ := filepath.Glob(filepath.Join(m.dir, "task-*.json"))
	for _, path := range paths {
		data, e := os.ReadFile(path)
		if e != nil {
			continue
		}
		var task mobileTask
		if json.Unmarshal(data, &task) == nil && validPairedDeviceID(task.ID) && task.Owner != "" {
			task.Device = task.Owner
			m.tasks[task.ID] = &task
		}
	}
}
func (m *mobileAPI) saveTask(task *mobileTask) error {
	task.Owner = task.Device
	data, err := json.Marshal(task)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(m.dir, ".task-*")
	if err != nil {
		return err
	}
	name := file.Name()
	defer os.Remove(name)
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(m.dir, "task-"+task.ID+".json"))
}
func (m *mobileAPI) taskStatusLocked(task *mobileTask) string {
	if task.LastError != "" {
		return "error"
	}
	if s := m.sessions[task.SessionID]; s != nil && task.LastRequest != "" {
		for i, msg := range s.Messages {
			if msg.ID == task.LastRequest && i+1 < len(s.Messages) {
				if len(s.Pending) > 0 {
					return "waiting"
				}
				return s.Messages[i+1].Status
			}
		}
	}
	if task.PendingRequest != "" {
		return "queued"
	}
	if task.Paused {
		return "paused"
	}
	return "scheduled"
}
func (m *mobileAPI) taskSnapshotLocked(task *mobileTask) map[string]any {
	data, _ := json.Marshal(task)
	var snapshot map[string]any
	_ = json.Unmarshal(data, &snapshot)
	delete(snapshot, "owner")
	snapshot["status"] = m.taskStatusLocked(task)
	return snapshot
}
func (m *mobileAPI) tasksHTTP(w http.ResponseWriter, r *http.Request, device, id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	task := m.tasks[id]
	if id != "" && (task == nil || task.Device != device) {
		mobileError(w, 404, "任务不存在")
		return
	}
	if id == "" && r.Method == "GET" {
		items := []map[string]any{}
		for _, value := range m.tasks {
			if value.Device == device {
				items = append(items, m.taskSnapshotLocked(value))
			}
		}
		sort.Slice(items, func(i, j int) bool { return items[i]["next"].(string) < items[j]["next"].(string) })
		writeJSON(w, 200, map[string]any{"tasks": items})
		return
	}
	if id != "" && r.Method == "DELETE" {
		if err := os.Remove(filepath.Join(m.dir, "task-"+id+".json")); err != nil && !os.IsNotExist(err) {
			mobileError(w, 500, "删除失败")
			return
		}
		delete(m.tasks, id)
		writeJSON(w, 200, map[string]bool{"deleted": true})
		return
	}
	if r.Method != "POST" && r.Method != "PATCH" {
		mobileError(w, 405, "请求方法无效")
		return
	}
	var patch struct {
		SessionID *string    `json:"session_id"`
		Title     *string    `json:"title"`
		Prompt    *string    `json:"prompt"`
		Next      *time.Time `json:"next"`
		Timezone  *string    `json:"timezone"`
		Repeat    *string    `json:"repeat"`
		Paused    *bool      `json:"paused"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 48<<10)).Decode(&patch) != nil {
		mobileError(w, 400, "任务格式无效")
		return
	}
	next := mobileTask{ID: randomToken(16), Device: device, Timezone: "Asia/Shanghai", Repeat: "none"}
	if task != nil {
		next = *task
		if task.PendingRequest != "" && (patch.Paused == nil || patch.Title != nil || patch.Prompt != nil || patch.Next != nil || patch.Timezone != nil || patch.Repeat != nil || patch.SessionID != nil) {
			mobileError(w, 409, "任务正等待执行，请稍候")
			return
		}
	} else {
		count := 0
		for _, t := range m.tasks {
			if t.Device == device {
				count++
			}
		}
		if count >= 50 {
			mobileError(w, 409, "最多创建 50 个任务")
			return
		}
	}
	if patch.SessionID != nil {
		next.SessionID = *patch.SessionID
	}
	if patch.Title != nil {
		next.Title = strings.TrimSpace(*patch.Title)
	}
	if patch.Prompt != nil {
		next.Prompt = strings.TrimSpace(*patch.Prompt)
	}
	if patch.Next != nil {
		next.Next = *patch.Next
	}
	if patch.Timezone != nil {
		next.Timezone = *patch.Timezone
	}
	if patch.Repeat != nil {
		next.Repeat = *patch.Repeat
	}
	if patch.Paused != nil {
		next.Paused = *patch.Paused
	}
	session := m.sessions[next.SessionID]
	if session == nil || session.Device != device || session.Temporary || session.Deleted || session.Archived {
		mobileError(w, 400, "请选择有效的普通会话")
		return
	}
	if next.Title == "" || len([]rune(next.Title)) > 100 || next.Prompt == "" || len([]rune(next.Prompt)) > 8000 || next.Next.IsZero() {
		mobileError(w, 400, "请填写标题、指令和时间")
		return
	}
	if next.Repeat != "none" && next.Repeat != "daily" && next.Repeat != "weekly" {
		mobileError(w, 400, "重复方式无效")
		return
	}
	if _, err := time.LoadLocation(next.Timezone); err != nil {
		mobileError(w, 400, "时区无效")
		return
	}
	if patch.Next != nil && !next.Next.After(time.Now().Add(-time.Minute)) {
		mobileError(w, 400, "请选择未来时间")
		return
	}
	next.LastError = ""
	if err := m.saveTask(&next); err != nil {
		mobileError(w, 500, "保存任务失败")
		return
	}
	m.tasks[next.ID] = &next
	code := 200
	if task == nil {
		code = 201
	}
	writeJSON(w, code, m.taskSnapshotLocked(&next))
}
func (m *mobileAPI) startTasks(ctx context.Context) {
	m.taskLoop.Do(func() {
		go func() {
			ticker := time.NewTicker(15 * time.Second)
			defer ticker.Stop()
			for {
				m.runDue(time.Now())
				m.pruneTemporary(time.Now())
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	})
}
func nextTaskTime(task *mobileTask, now time.Time) time.Time {
	if task.Repeat == "none" {
		return task.Next
	}
	location, _ := time.LoadLocation(task.Timezone)
	if location == nil {
		location = time.UTC
	}
	next := task.Next.In(location)
	days := 1
	if task.Repeat == "weekly" {
		days = 7
	}
	// Jump near now first, then calendar arithmetic preserves local wall time at DST boundaries.
	if now.Sub(next) > 366*24*time.Hour {
		next = next.AddDate(now.Year()-next.Year()-1, 0, 0)
	}
	for !next.After(now) {
		next = next.AddDate(0, 0, days)
	}
	return next
}
func (m *mobileAPI) runDue(now time.Time) {
	type due struct{ id, request, session, prompt, device string }
	jobs := []due{}
	m.mu.Lock()
	for _, task := range m.tasks {
		if task.Paused || task.Next.After(now) || !m.server.deviceRegistry.IsKnown(task.Device) {
			continue
		}
		session := m.sessions[task.SessionID]
		if session == nil || session.Deleted || session.Archived || session.Busy || len(session.Pending) > 0 {
			continue
		}
		if task.PendingRequest == "" {
			task.PendingRequest = fmt.Sprintf("task-%x", sha256.Sum256([]byte(task.ID+"/"+task.Next.Format(time.RFC3339Nano))))
			if m.saveTask(task) != nil {
				task.PendingRequest = ""
				continue
			}
		}
		jobs = append(jobs, due{task.ID, task.PendingRequest, task.SessionID, task.Prompt, task.Device})
	}
	m.mu.Unlock()
	for _, job := range jobs {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		_ = form.WriteField("text", job.prompt)
		_ = form.WriteField("request_id", job.request)
		_ = form.Close()
		request := httptest.NewRequest("POST", "/mobile/v1/sessions/"+job.session+"/messages", &body)
		request.Header.Set("Content-Type", form.FormDataContentType())
		response := httptest.NewRecorder()
		m.mu.Lock()
		session := m.sessions[job.session]
		task := m.tasks[job.id]
		valid := task != nil && task.Device == job.device && task.PendingRequest == job.request && !task.Paused
		m.mu.Unlock()
		if !valid || session == nil {
			continue
		}
		m.submit(response, request, session, false)
		m.mu.Lock()
		task = m.tasks[job.id]
		if task != nil && task.PendingRequest == job.request {
			previous := *task
			if response.Code == 202 {
				task.LastRequest = job.request
				task.PendingRequest = ""
				task.LastError = ""
				if task.Repeat == "none" {
					task.Paused = true
				} else {
					task.Next = nextTaskTime(task, now)
				}
			} else if response.Code != 409 && response.Code != 429 {
				task.LastError = "任务未能提交，请检查会话并重新启用"
				task.PendingRequest = ""
				task.Paused = true
			}
			if m.saveTask(task) != nil {
				*task = previous
			}
		}
		m.mu.Unlock()
	}
}

// A snapshot stream reconnects safely; the client deduplicates notifications by
// request/message identity. It never exposes another device's conversations.
func (m *mobileAPI) activity(w http.ResponseWriter, r *http.Request, device string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		mobileError(w, 500, "流不可用")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	deadline := time.NewTimer(5 * time.Minute)
	defer deadline.Stop()
	last := ""
	for {
		m.mu.Lock()
		items := []map[string]any{}
		for _, session := range m.sessions {
			if session.Device != device || session.Temporary || session.Deleted {
				continue
			}
			if len(session.Messages) == 0 {
				continue
			}
			msg := session.Messages[len(session.Messages)-1]
			if msg.Role != "assistant" {
				continue
			}
			state := msg.Status
			if len(session.Pending) > 0 {
				state = "waiting"
			}
			items = append(items, map[string]any{"session_id": session.ID, "message_id": msg.ID, "title": session.Title, "status": state})
		}
		sort.Slice(items, func(i, j int) bool { return items[i]["session_id"].(string) < items[j]["session_id"].(string) })
		data, _ := json.Marshal(map[string]any{"items": items})
		m.mu.Unlock()
		if string(data) != last {
			if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
				return
			}
			last = string(data)
		} else {
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
		}
		flusher.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-deadline.C:
			return
		case <-ticker.C:
		}
	}
}
