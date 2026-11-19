package admin

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMobileManagementPersistenceAndIsolation(t *testing.T) {
	f := newMobileFixture(t)
	patch := func(body string) *httptest.ResponseRecorder {
		return f.request("PATCH", "/mobile/v1/sessions/"+f.sid, strings.NewReader(body), "application/json")
	}
	if r := patch(`{"title":"口算复习","pinned":true}`); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if r := f.request("GET", "/mobile/v1/sessions?q=口算", nil, ""); !strings.Contains(r.Body.String(), f.sid) {
		t.Fatal("title search missing")
	}
	if r := patch(`{"archived":true}`); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if r := f.request("GET", "/mobile/v1/sessions", nil, ""); strings.Contains(r.Body.String(), f.sid) {
		t.Fatal("archived in normal history")
	}
	if r := f.request("GET", "/mobile/v1/sessions?view=archived", nil, ""); !strings.Contains(r.Body.String(), f.sid) {
		t.Fatal("archive missing")
	}
	if r := f.send("archived-123", "hi", nil); r.Code != 409 {
		t.Fatal("archived accepted", r.Code)
	}
	if r := patch(`{"archived":false,"deleted":true}`); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	restarted := newMobileAPI(f.s, nil)
	if s := restarted.sessions[f.sid]; s.Title != "口算复习" || !s.Pinned || !s.Deleted {
		t.Fatalf("lost management state: %+v", s)
	}
	if r := patch(`{"deleted":false}`); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if r := patch(`{"title":"  "}`); r.Code != 400 {
		t.Fatal("empty title accepted")
	}
}

func TestMobileForkDraftIdempotenceAndExport(t *testing.T) {
	f := newMobileFixture(t)
	m := f.s.mobile
	m.mu.Lock()
	s := m.sessions[f.sid]
	s.Messages = []mobileMessage{{ID: "u1", Role: "user", Text: "早先的问题", Status: "complete"}, {ID: "a1", Role: "assistant", Text: "早先的答案", Status: "complete"}, {ID: "u2", Role: "user", Text: "原问题", Images: []mobileImage{{ID: "private-image", URL: "/mobile/v1/media/private-image", MIME: "image/png"}}, Status: "complete"}, {ID: "a2", Role: "assistant", Text: "原答案", Status: "complete"}}
	m.mu.Unlock()
	body := []byte(`{"message_id":"a2","request_id":"fork-request-123"}`)
	r := f.request("POST", "/mobile/v1/sessions/"+f.sid+"/fork", bytes.NewReader(body), "application/json")
	if r.Code != 201 {
		t.Fatal(r.Code, r.Body.String())
	}
	var branch mobileSession
	if err := json.Unmarshal(r.Body.Bytes(), &branch); err != nil {
		t.Fatal(err)
	}
	if len(branch.Messages) != 2 || branch.Draft == nil || branch.Draft.Text != "原问题" || len(branch.Draft.Images) != 1 || len(branch.Pending) != 0 {
		t.Fatalf("incorrect fork: %+v", branch)
	}
	if r = f.request("POST", "/mobile/v1/sessions/"+f.sid+"/fork", bytes.NewReader(body), "application/json"); r.Code != 200 || !strings.Contains(r.Body.String(), branch.ID) {
		t.Fatal("fork duplicated", r.Body.String())
	}
	restarted := newMobileAPI(f.s, nil)
	if restarted.sessions[branch.ID].Draft.Images[0].ID != "private-image" {
		t.Fatal("draft not persisted")
	}
	r = f.request("GET", "/mobile/v1/sessions/"+f.sid+"/export", nil, "")
	if r.Code != 200 || !strings.Contains(r.Body.String(), "原答案") || strings.Contains(r.Body.String(), "/mobile/v1/media/") || strings.Contains(r.Body.String(), f.token) {
		t.Fatal("unsafe or incomplete export", r.Body.String())
	}
}
