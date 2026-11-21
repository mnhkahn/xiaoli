package admin

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func visionPairBody(t *testing.T, fields ...string) ([]byte, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, field := range fields {
		part, err := writer.CreateFormFile(field, field+".jpg")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write([]byte(field + "-bytes")); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.WriteField("question", "正在做什么？"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes(), writer.FormDataContentType()
}

func TestVisionExplainAcceptsSingleCameraImage(t *testing.T) {
	cfg := testConfig()
	cfg.DirectDeviceServer = true
	cfg.DeviceAuthEnabled = false
	srv := NewServer(cfg)
	srv.deviceHub.vision = fakeVisionAnalyzer{answer: "桌子。"}
	body, contentType := visionPairBody(t, "image")
	req := httptest.NewRequest(http.MethodPost, "/mcp/vision/explain", bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Device-Id", "device-1")
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
	}
	var response map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response["response"] != "桌子。" {
		t.Fatal(response)
	}
	receipts, question := srv.visionCapturePreview("device-1", srv.cfg.now().Add(-time.Minute))
	if len(receipts) != 1 || question != "正在做什么？" {
		t.Fatalf("previews=%v question=%s", receipts, question)
	}
	rr = httptest.NewRecorder()
	srv.handleImage(rr, httptest.NewRequest(http.MethodGet, receipts[0]["url"], nil), nil)
	if rr.Code != 200 || rr.Body.String() != "image-bytes" {
		t.Fatalf("image=%s", rr.Body)
	}
}

func TestVisionExplainRejectsAmbiguousOrOversizedImages(t *testing.T) {
	srv := &AdminServer{}
	for _, fields := range [][]string{{"image", "image"}, {"image", "screenshot", "screenshot"}, {"screenshot"}} {
		body, contentType := visionPairBody(t, fields...)
		if _, err := srv.visionExplainImages(contentType, body); err == nil {
			t.Fatalf("accepted %v", fields)
		}
	}
	if _, err := srv.visionExplainImages("image/jpeg", make([]byte, 2*1024*1024+1)); err == nil {
		t.Fatal("accepted oversized image")
	}
}

func TestVisionExplainRejectsLegacyScreenUpload(t *testing.T) {
	cfg := testConfig()
	cfg.DirectDeviceServer = true
	cfg.DeviceAuthEnabled = false
	srv := NewServer(cfg)
	srv.deviceHub.vision = fakeVisionAnalyzer{answer: "single only"}
	body, contentType := visionPairBody(t, "image", "screenshot")
	req := httptest.NewRequest(http.MethodPost, "/mcp/vision/explain", bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Device-Id", "device-1")
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
	}
}
