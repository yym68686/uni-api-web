package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestObservationFingerprintSummary(t *testing.T) {
	r := fingerprintRecord{
		fingerprintTarget: fingerprintTarget{Source: "s", Provider: "p", Model: "m"},
		Revision:          "rev", UpdatedAtMS: 123, State: "done", Message: "private",
		Result:           json.RawMessage(`{"checked_at":42,"candidates":[{"model":"private"}],"samples":[{"state":"done","request_id":"private"},{"state":"error","http_status":403,"error_code":"group_disabled","message":"private"}]}`),
		PreviousRevision: "prev", PreviousResult: json.RawMessage(`{"status":"private"}`),
	}
	summarizeFingerprint(&r)
	got := mustJSON(r)
	if strings.Contains(got, "private") || r.PreviousResult != nil || r.Provider != "p" || r.Revision != "rev" || r.UpdatedAtMS != 123 ||
		string(r.Result) != `{"checked_at":42,"samples":[{"state":"done"},{"state":"error","http_status":403,"error_code":"group_disabled"}]}` {
		t.Fatal(got)
	}
}

func TestObservationFingerprintSummaryAndExactVisibleModels(t *testing.T) {
	s, a, src := bindingFixture(t, "https://site.example")
	ctx := context.Background()
	token, err := s.control.newSession(ctx, a.Owner)
	if err != nil {
		t.Fatal(err)
	}
	target := fingerprintTarget{Source: src.ID, Provider: "same", Model: "gpt-6-astra"}
	other := target
	other.Model = "gpt-6.1-sol"
	for _, job := range []fingerprintTarget{target, other} {
		if err := enqueueFingerprint(ctx, s.control.db, job); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.control.db.Exec(`UPDATE console_model_fingerprints SET state='done',result='{"status":"match","checked_at":42,"samples":[{"state":"done","request_id":"only-on-page"}]}' WHERE scope=$1`, target.scope()); err != nil {
		t.Fatal(err)
	}
	read := func(path string) ([]fingerprintRecord, bool) {
		req := httptest.NewRequest("GET", "/v1/model-fingerprints?"+path, nil)
		req.AddCookie(&http.Cookie{Name: "uni_console_session", Value: token})
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		var body struct {
			Data    []fingerprintRecord
			Summary bool
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatal("read failed", w.Code)
		}
		return body.Data, body.Summary
	}
	index, summary := read("view=observation")
	if !summary || len(index) != 2 || strings.Contains(mustJSON(index), "only-on-page") {
		t.Fatal("expected two lightweight records")
	}
	scopes := "scopes=" + url.QueryEscape(mustJSON([]fingerprintTarget{target}))
	visible, summary := read("view=observation&" + scopes)
	if summary || len(visible) != 1 || visible[0].fingerprintTarget != target || !strings.Contains(string(visible[0].Result), "only-on-page") {
		t.Fatal("wrong visible record", visible)
	}
	legacy, summary := read(scopes)
	if summary || len(legacy) != 2 {
		t.Fatal("management scope must retain both models")
	}
}
