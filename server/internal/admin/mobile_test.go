package admin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/mnhkahn/xiaoli/internal/agent/modelcatalog"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type mobileFixture struct {
	s                  *AdminServer
	device, token, sid string
}

func newMobileFixture(t *testing.T) *mobileFixture {
	t.Helper()
	cfg := testConfig()
	cfg.DataDir = t.TempDir()
	cfg.StorageBackend = "local"
	cfg.LocalDataDir = cfg.DataDir
	cfg.GoLLMModel = "test"
	cfg.GoLLMAPIKey = "test-key"
	s := NewServer(cfg)
	code, _, _ := s.deviceRegistry.CreatePairing("owner")
	_, token, err := s.deviceRegistry.Claim(code, "phone-one", "手机", "android")
	if err != nil {
		t.Fatal(err)
	}
	f := &mobileFixture{s: s, device: "phone-one", token: token}
	r := f.request("POST", "/mobile/v1/sessions", nil, "")
	if r.Code != 201 {
		t.Fatalf("create: %d %s", r.Code, r.Body.String())
	}
	var v struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(r.Body.Bytes(), &v)
	f.sid = v.ID
	return f
}
func (f *mobileFixture) request(method, path string, body io.Reader, contentType string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, body)
	r.Header.Set("Device-Id", f.device)
	r.Header.Set("Authorization", "Bearer "+f.token)
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	f.s.ServeHTTP(w, r)
	return w
}
func (f *mobileFixture) send(id, text string, img []byte) *httptest.ResponseRecorder {
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	_ = mw.WriteField("text", text)
	_ = mw.WriteField("request_id", id)
	if img != nil {
		p, _ := mw.CreateFormFile("images", "image.png")
		_, _ = p.Write(img)
	}
	_ = mw.Close()
	return f.request("POST", "/mobile/v1/sessions/"+f.sid+"/messages", &b, mw.FormDataContentType())
}
func (f *mobileFixture) wait(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		f.s.mobile.mu.Lock()
		busy := f.s.mobile.sessions[f.sid].Busy
		f.s.mobile.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("run did not finish")
}
func (f *mobileFixture) reply(id, text, request string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(map[string]string{"interaction_id": id, "text": text, "request_id": request})
	return f.request("POST", "/mobile/v1/sessions/"+f.sid+"/reply", bytes.NewReader(b), "application/json")
}
func TestMobileAuthorizationAndChannelIsolation(t *testing.T) {
	f := newMobileFixture(t)
	r := httptest.NewRequest("GET", "/mobile/v1/sessions", nil)
	w := httptest.NewRecorder()
	f.s.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
	f.device = "other-phone"
	if got := f.request("GET", "/mobile/v1/sessions/"+f.sid, nil, "").Code; got != 401 {
		t.Fatal(got)
	}
	code, _, _ := f.s.deviceRegistry.CreatePairing("different-owner")
	_, token, _ := f.s.deviceRegistry.Claim(code, f.device, "other", "android")
	f.token = token
	if got := f.request("GET", "/mobile/v1/sessions/"+f.sid, nil, "").Code; got != 404 {
		t.Fatal(got)
	}
	if got := f.request("GET", "/mobile/v1/sessions/lark-existing-session", nil, "").Code; got != 404 {
		t.Fatal(got)
	}
}
func TestMobileStreamingIdempotenceAndPersistence(t *testing.T) {
	f := newMobileFixture(t)
	var calls atomic.Int32
	f.s.mobile.run = func(ctx context.Context, sid, device, text string, delta, thinking func(string) bool) (string, []mobileInteraction, error) {
		calls.Add(1)
		thinking("考虑一下")
		delta("**你好")
		delta("**")
		return "**你好**", nil, nil
	}
	if r := f.send("request-123", "你好", nil); r.Code != 202 {
		t.Fatal(r.Body.String())
	}
	f.wait(t)
	if r := f.send("request-123", "你好", nil); r.Code != 202 {
		t.Fatal(r.Code)
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate executed")
	}
	r := f.request("GET", "/mobile/v1/sessions/"+f.sid, nil, "")
	if !strings.Contains(r.Body.String(), "考虑一下") || !strings.Contains(r.Body.String(), "**你好**") {
		t.Fatal(r.Body.String())
	}
	restored := newMobileAPI(f.s, nil)
	s := restored.sessions[f.sid]
	if s == nil || s.Busy || len(s.Messages) != 2 || !s.Requests["request-123"] {
		t.Fatalf("bad restore %+v", s)
	}
}
func TestMobileQuestionsAndPermissionsAreValidatedAndSingleUse(t *testing.T) {
	f := newMobileFixture(t)
	var calls atomic.Int32
	f.s.mobile.run = func(context.Context, string, string, string, func(string) bool, func(string) bool) (string, []mobileInteraction, error) {
		if calls.Add(1) == 1 {
			return "请确认", []mobileInteraction{{ID: "permission-1", Kind: "permission", Question: "执行吗？", Options: []string{"允许", "拒绝"}, Expires: time.Now().Add(time.Minute)}, {ID: "question-1", Kind: "question", Question: "选择？", Options: []string{"A", "B"}}}, nil
		}
		return "完成", nil, nil
	}
	f.send("request-123", "执行", nil)
	f.wait(t)
	if r := f.reply("permission-1", "伪造选项", "reply-bad-123"); r.Code != 400 {
		t.Fatal(r.Code)
	}
	if r := f.reply("other-id", "允许", "reply-bad-456"); r.Code != 409 {
		t.Fatal(r.Code)
	}
	if r := f.send("request-456", "跳过授权", nil); r.Code != 409 {
		t.Fatal(r.Code)
	}
	if r := f.reply("permission-1", "允许", "reply-good-1"); r.Code != 202 {
		t.Fatal(r.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatal("ran before all answers")
	}
	if r := f.reply("question-1", "自定义答案", "reply-good-2"); r.Code != 202 {
		t.Fatal(r.Body.String())
	}
	f.wait(t)
	f.reply("question-1", "自定义答案", "reply-good-2")
	if calls.Load() != 2 {
		t.Fatal("reply duplicated")
	}
}
func TestMobileBusyRejectionAndCancel(t *testing.T) {
	f := newMobileFixture(t)
	started := make(chan struct{})
	f.s.mobile.run = func(ctx context.Context, _ string, _ string, _ string, _ func(string) bool, _ func(string) bool) (string, []mobileInteraction, error) {
		close(started)
		<-ctx.Done()
		return "", nil, ctx.Err()
	}
	f.send("request-123", "test", nil)
	<-started
	if r := f.send("request-456", "test", nil); r.Code != 409 {
		t.Fatal(r.Code)
	}
	f.request("POST", "/mobile/v1/sessions/"+f.sid+"/cancel", nil, "")
	f.wait(t)
	r := f.request("GET", "/mobile/v1/sessions/"+f.sid, nil, "")
	if !strings.Contains(r.Body.String(), "cancelled") {
		t.Fatal(r.Body.String())
	}
}
func TestMobileImagesPassVisionAndRequireOwnership(t *testing.T) {
	f := newMobileFixture(t)
	f.s.deviceHub.vision = fakeVisionAnalyzer{answer: "一只小龙虾"}
	seen := make(chan string, 1)
	f.s.mobile.run = func(_ context.Context, _ string, _ string, text string, _ func(string) bool, _ func(string) bool) (string, []mobileInteraction, error) {
		seen <- text
		return "![原图](/mobile/v1/media/test)", nil, nil
	}
	var img bytes.Buffer
	_ = png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 8, 8)))
	if r := f.send("image-request-123", "图里是什么？", img.Bytes()); r.Code != 202 {
		t.Fatal(r.Body.String())
	}
	f.wait(t)
	if text := <-seen; !strings.Contains(text, "一只小龙虾") {
		t.Fatal(text)
	}
	f.s.mobile.mu.Lock()
	id := f.s.mobile.sessions[f.sid].Messages[0].Images[0].ID
	f.s.mobile.mu.Unlock()
	r := f.request("GET", "/mobile/v1/media/"+id, nil, "")
	if r.Code != 200 || !bytes.Equal(r.Body.Bytes(), img.Bytes()) {
		t.Fatal(r.Code)
	}
	code, _, _ := f.s.deviceRegistry.CreatePairing("other")
	_, token, _ := f.s.deviceRegistry.Claim(code, "phone-two", "other", "android")
	f.device, f.token = "phone-two", token
	if r := f.request("GET", "/mobile/v1/media/"+id, nil, ""); r.Code != 404 {
		t.Fatal(r.Code)
	}
}
func TestMobileSSEReconnectStartsAuthoritativeSnapshot(t *testing.T) {
	f := newMobileFixture(t)
	f.s.mobile.run = func(context.Context, string, string, string, func(string) bool, func(string) bool) (string, []mobileInteraction, error) {
		return "完成", nil, nil
	}
	f.send("request-123", "你好", nil)
	f.wait(t)
	srv := httptest.NewServer(f.s)
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/mobile/v1/sessions/%s/events?after=999999", srv.URL, f.sid), nil)
	r.Header.Set("Device-Id", f.device)
	r.Header.Set("Authorization", "Bearer "+f.token)
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	found := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data:") {
			if !strings.Contains(line, "snapshot") || !strings.Contains(line, "完成") {
				t.Fatal(line)
			}
			found = true
			break
		}
	}
	if !found {
		t.Fatal("no snapshot")
	}
}
func TestMobileExpiredPermissionCanBeAbandoned(t *testing.T) {
	f := newMobileFixture(t)
	m := f.s.mobile
	m.mu.Lock()
	m.sessions[f.sid].Pending = []mobileInteraction{{ID: "expired", Kind: "permission", Options: []string{"允许"}, Expires: time.Now().Add(-time.Minute)}}
	m.mu.Unlock()
	if r := f.reply("expired", "允许", "reply-expired-1"); r.Code != 409 {
		t.Fatal(r.Code)
	}
	f.request("POST", "/mobile/v1/sessions/"+f.sid+"/cancel", nil, "")
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sessions[f.sid].Pending) != 0 {
		t.Fatal("pending not cleared")
	}
}

func TestMobileResultImagesAreDurableAndPrivate(t *testing.T) {
	f := newMobileFixture(t)
	var data bytes.Buffer
	_ = png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 10, 10)))
	file := filepath.Join(f.s.cfg.DataDir, "generated.png")
	if err := os.WriteFile(file, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	f.s.mobile.run = func(context.Context, string, string, string, func(string) bool, func(string) bool) (string, []mobileInteraction, error) {
		return "结果：![图](" + file + ")", nil, nil
	}
	f.send("generated-request-1", "生成图片", nil)
	f.wait(t)
	_ = os.Remove(file)
	f.s.mobile.mu.Lock()
	msg := f.s.mobile.sessions[f.sid].Messages[1]
	f.s.mobile.mu.Unlock()
	if len(msg.Images) != 1 || !strings.Contains(msg.Text, msg.Images[0].URL) || strings.Contains(msg.Text, file) {
		t.Fatalf("unpublished result %+v", msg)
	}
	if r := f.request("GET", msg.Images[0].URL, nil, ""); r.Code != 200 || !bytes.Equal(r.Body.Bytes(), data.Bytes()) {
		t.Fatal("generated image unavailable")
	}
}
func TestMobileRunsRealAgentStreamingAdapter(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"reasoning_content\":\"正在思考\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"你好，**小李**\"}}]}\n\ndata: [DONE]\n\n")
			return
		}
		writeJSON(w, 200, map[string]any{"id": "test", "choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "你好，小李"}, "finish_reason": "stop"}}})
	}))
	defer upstream.Close()
	f := newMobileFixture(t)
	cfg := f.s.cfg
	cfg.GoLLMURL = upstream.URL + "/v1/chat/completions"
	f.s.agent = newEinoAgent(cfg, nil, nil)
	if r := f.send("real-agent-request-1", "你好", nil); r.Code != 202 {
		t.Fatal(r.Body.String())
	}
	f.wait(t)
	f.s.mobile.mu.Lock()
	msg := f.s.mobile.sessions[f.sid].Messages[1]
	f.s.mobile.mu.Unlock()
	if msg.Status != "complete" || !strings.Contains(msg.Text, "小李") || msg.Thinking != "正在思考" {
		t.Fatalf("actual streaming adapter: %+v", msg)
	}
}

func TestMobilePersistenceFailureRollsBackMessageAndRequest(t *testing.T) {
	f := newMobileFixture(t)
	m := f.s.mobile
	m.dir = "/dev/null/no-directory"
	r := f.send("request-save-failure", "你好", nil)
	if r.Code != 500 {
		t.Fatal(r.Code, r.Body.String())
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[f.sid]
	if s.Busy || len(s.Messages) != 0 || s.Requests["request-save-failure"] {
		t.Fatalf("failed transaction was accepted: %+v", s)
	}
}

func TestMobileSelectedModelGetsOriginalImageWithoutChangingOtherChannels(t *testing.T) {
	const selected = "nvidia/nemotron-3.5-super-vl:free"
	captured := make(chan map[string]any, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		captured <- body
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"图片已核对\"}}]}\n\ndata: [DONE]\n\n")
			return
		}
		writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": `{ "goal":"批改图片", "requirements":[{"capability":"input.analysis","required":false}], "verification":"核对所附图片", "risk":"read_only" }`}, "finish_reason": "stop"}}})
	}))
	defer upstream.Close()
	f := newMobileFixture(t)
	cfg := f.s.cfg
	cfg.GoLLMURL = upstream.URL + "/v1/chat/completions"
	cfg.GoLLMModelConfigs = map[string]LLMModelConfig{selected: {ID: selected, Model: selected, BaseURL: cfg.GoLLMURL, APIKey: "test-key", MaxTokens: 4096}}
	f.s.cfg = cfg
	f.s.agent = newEinoAgent(cfg, nil, nil)
	before := f.s.agent.CurrentLLMModel()
	r := f.request("PATCH", "/mobile/v1/sessions/"+f.sid, strings.NewReader(`{"model":"`+selected+`"}`), "application/json")
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	var img bytes.Buffer
	_ = png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 10, 10)))
	r = f.send("selected-model-request", "批改图片", img.Bytes())
	if r.Code != 202 {
		t.Fatal(r.Body.String())
	}
	f.wait(t)
	for i := 0; i < 2; i++ {
		select {
		case body := <-captured:
			if body["stream"] != true {
				f, ok := body["response_format"].(map[string]any)
				if !ok || f["type"] != "json_object" {
					t.Fatal("selected-model planning must request JSON output")
				}
			}
			if body["stream"] == true {
				encoded, _ := json.Marshal(body["messages"])
				if strings.Contains(string(encoded), "必须通过真实工具结果") {
					t.Fatal("input-only answer contaminated by tool-execution control")
				}
			}
			if body["tools"] != nil {
				t.Fatal("input-only image task received external tools")
			}
			if body["model"] != selected {
				t.Fatalf("wrong model %v", body["model"])
			}
			encoded, _ := json.Marshal(body["messages"])
			if !strings.Contains(string(encoded), base64.StdEncoding.EncodeToString(img.Bytes())) {
				t.Fatal("original image missing from selected model request")
			}
		case <-time.After(time.Second):
			t.Fatal("no selected-model request")
		}
	}
	if f.s.agent.CurrentLLMModel() != before {
		t.Fatal("mobile model change affected global channel model")
	}
	if r := f.request("PATCH", "/mobile/v1/sessions/"+f.sid, strings.NewReader(`{"model":"not-configured"}`), "application/json"); r.Code != 400 {
		t.Fatal(r.Code)
	}
}

func TestMobileFreeModelsUsesCatalogAndConfiguredProviders(t *testing.T) {
	var calls atomic.Int32
	catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"version":1,"updated_at":"2026-11-14","providers":{"openrouter":["vision:free","missing:free","vision:free","BAAI/bge-m3"],"nvidia":["no-key"],"untrusted":["external"]}}`)
	}))
	defer catalog.Close()
	f := newMobileFixture(t)
	f.s.cfg.GoModelCatalog = modelcatalog.Config{Enabled: true, URL: catalog.URL, Providers: map[string]modelcatalog.Provider{"openrouter": {BaseURL: "https://openrouter.ai/api/v1", APIKeyEnv: "OPENROUTER_API_KEY"}, "nvidia": {BaseURL: "https://integrate.api.nvidia.com/v1", APIKeyEnv: "NVIDIA_API_KEY"}}}
	f.s.cfg.GoLLMModelConfigs = map[string]LLMModelConfig{"vision:free": {Model: "vision:free", BaseURL: "https://openrouter.ai/api/v1", APIKey: "private-key"}, "nvidia:no-key": {Model: "no-key", BaseURL: "https://integrate.api.nvidia.com/v1"}, "openrouter:BAAI/bge-m3": {Model: "BAAI/bge-m3", BaseURL: "https://openrouter.ai/api/v1", APIKey: "private-key"}, "paid": {Model: "paid", APIKey: "private-key"}}
	for i := 0; i < 2; i++ {
		r := f.request("GET", "/mobile/v1/models", nil, "")
		if r.Code != 200 {
			t.Fatal(r.Code, r.Body.String())
		}
		var body struct {
			Models []struct {
				ID string `json:"id"`
			}
			Source string `json:"source"`
		}
		_ = json.Unmarshal(r.Body.Bytes(), &body)
		if len(body.Models) != 1 || body.Models[0].ID != "vision:free" || body.Source != "https://www.cyeam.com/ai/models" {
			t.Fatal(r.Body.String())
		}
		if strings.Contains(r.Body.String(), "private-key") || strings.Contains(r.Body.String(), "base_url") {
			t.Fatal("credentials leaked")
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("catalog not cached: %d", calls.Load())
	}
	r := httptest.NewRecorder()
	f.s.ServeHTTP(r, httptest.NewRequest("GET", "/mobile/v1/models", nil))
	if r.Code != 401 {
		t.Fatal("model endpoint missing authentication")
	}
}
