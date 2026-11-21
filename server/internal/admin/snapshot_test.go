package admin

import (
	"bytes"
	"encoding/json"
	agentmedia "github.com/mnhkahn/xiaoli/internal/agent/media"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Device cameras can return analysis text while the server retains their image.
func TestSnapshotButtonPreviewsCameraWithTextOnlyResult(t *testing.T) {
	for _, question := range []string{"请看看在做什么", ""} {
		t.Run(question, func(t *testing.T) {
			var srv *AdminServer
			bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var call BridgeCallRequest
				if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
					t.Error(err)
					return
				}
				if call.Tool != "self.camera.take_photo" || call.DeviceID != "camera-device" || call.Timeout != 120 {
					t.Errorf("call=%+v", call)
				}
				q, _ := call.Arguments["question"].(string)
				if q == "" || (question != "" && q != question) {
					t.Errorf("question=%q", q)
				}
				body, contentType := visionPairBody(t, "image")
				upload := httptest.NewRequest(http.MethodPost, "/mcp/vision/explain", bytes.NewReader(body))
				upload.Header.Set("Device-Id", "camera-device")
				upload.Header.Set("Content-Type", contentType)
				rr := httptest.NewRecorder()
				srv.handleVisionExplain(rr, upload, body, contentType, "camera-device")
				if rr.Code != 200 {
					t.Errorf("upload status=%d body=%s", rr.Code, rr.Body)
				}
				writeJSON(w, 200, map[string]any{"ok": true, "result": map[string]any{"content": []map[string]string{{"type": "text", "text": "桌子。"}}}})
			}))
			defer bridge.Close()
			cfg := testConfig()
			cfg.DirectDeviceServer = false
			cfg.BridgeBaseURL = bridge.URL
			cfg.DeviceAuthEnabled = false
			srv = NewServer(cfg)
			srv.deviceHub.vision = fakeVisionAnalyzer{answer: "桌子。"}
			srv.storeVisionImage("camera-device", "image/jpeg", []byte("unrelated"))
			request, _ := json.Marshal(map[string]string{"device_id": "camera-device", "question": question})
			rr := httptest.NewRecorder()
			srv.handleSnapshot(rr, httptest.NewRequest(http.MethodPost, "/admin/api/snapshot", bytes.NewReader(request)), nil)
			if rr.Code != 200 {
				t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
			}
			var response struct {
				Question string `json:"question"`
				Tool     string `json:"tool"`
				Preview  struct {
					Images  []string            `json:"images"`
					Text    string              `json:"text"`
					Details []map[string]string `json:"image_details"`
				} `json:"preview"`
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if response.Tool != "self.camera.take_photo" || response.Question == "" || len(response.Preview.Images) != 1 || len(response.Preview.Details) != 1 || response.Preview.Text != "桌子。" {
				t.Fatalf("response=%s", rr.Body)
			}
			for i, src := range response.Preview.Images {
				img := httptest.NewRecorder()
				srv.handleImage(img, httptest.NewRequest(http.MethodGet, src, nil), nil)
				expected := []string{"image-bytes"}[i]
				if img.Code != 200 || img.Body.String() != expected {
					t.Fatalf("image=%s body=%s", src, img.Body)
				}
			}
		})
	}
}

func TestCapturePreviewNeverMixesOlderImages(t *testing.T) {
	srv := NewServer(testConfig())
	srv.storeVisionCapture("camera-device", "旧问题", []agentmedia.VisionImage{{Label: "旧照片", ContentType: "image/jpeg", Body: []byte("old-photo")}})
	srv.storeVisionCapture("camera-device", "本次问题", []agentmedia.VisionImage{{Label: "相机照片", ContentType: "image/jpeg", Body: []byte("new-photo")}})
	preview := srv.buildResultPreviewForCall("camera-device", "self.camera.take_photo", map[string]any{"content": []any{map[string]any{"text": "本次分析", "type": "text"}}}, time.Time{})
	if len(preview["images"].([]string)) != 1 || preview["question"] != "本次问题" {
		t.Fatalf("preview=%v", preview)
	}
	empty := srv.buildResultPreviewForCall("camera-device", "self.camera.take_photo", nil, srv.cfg.now().Add(time.Second))
	if len(empty["images"].([]string)) != 0 {
		t.Fatalf("displayed stale images: %v", empty)
	}
}
