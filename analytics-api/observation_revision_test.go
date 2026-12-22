package main

import (
	"net/http/httptest"
	"testing"
)

func TestObservationValidation(t *testing.T) {
	s := managementHydrationFixture(t)
	for _, fp := range []bool{true, false} {
		r := httptest.NewRequest("GET", "/v1/test", nil)
		w := httptest.NewRecorder()
		tag, hit := s.validateObservation(w, r, "owner", fp)
		if tag == "" || hit {
			t.Fatal("no revision", fp)
		}
		s.stampObservation(w, r, "owner", fp, tag)
		if w.Header().Get("ETag") != tag {
			t.Fatal("missing tag")
		}
		r.Header.Set("If-None-Match", tag)
		w = httptest.NewRecorder()
		if _, hit = s.validateObservation(w, r, "owner", fp); !hit || w.Code != 304 || w.Body.Len() != 0 {
			t.Fatal("expected empty 304", fp)
		}
		if _, hit = s.validateObservation(httptest.NewRecorder(), r, "other", fp); hit {
			t.Fatal("owner isolation")
		}
		if _, err := s.control.db.Exec("UPDATE console_sub_targets SET name=name||'x' WHERE group_id=1"); err != nil {
			t.Fatal(err)
		}
		if _, hit = s.validateObservation(httptest.NewRecorder(), r, "owner", fp); hit {
			t.Fatal("stale validator")
		}
		w = httptest.NewRecorder()
		s.stampObservation(w, r, "owner", fp, tag)
		if w.Header().Get("ETag") != "" {
			t.Fatal("published across change")
		}
	}
}
func TestWalletBatchScope(t *testing.T) {
	s := managementHydrationFixture(t)
	db := s.control.db
	_, err := db.Exec(`UPDATE console_sub_accounts SET balance=jsonb_build_object('amount',0,'status','ok','checked_at',extract(epoch from now())::bigint) WHERE id='a'`)
	if err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"owner", "other"} {
		data, err := s.cachedAccountBalances(t.Context(), owner, []string{"a", "a", "missing"})
		if err != nil || owner == "other" && len(data) != 0 || owner == "owner" && (len(data) != 1 || data["a"].Amount == nil || *data["a"].Amount != 0) {
			t.Fatal("zero/scope", err, data)
		}
	}
	if _, err = db.Exec(`UPDATE console_sub_accounts SET balance='{"amount":12,"status":"ok","checked_at":1}' WHERE id='a'`); err != nil {
		t.Fatal(err)
	}
	if data, err := s.cachedAccountBalances(t.Context(), "owner", []string{"a"}); err != nil || len(data) != 0 {
		t.Fatal("stale", err, data)
	}
}
