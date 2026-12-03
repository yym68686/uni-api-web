package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"testing"
	"time"
)

func TestManagementFingerprintProbabilityFiltersCompleteSelection(t *testing.T) {
	models := currentFingerprintCatalog().names
	model, other := models[0], models[1]
	input := managementQueryInput{FingerprintReady: true}
	rows := []managementQueryRow{}
	add := func(id string, group int64, model, state, result, previous string) {
		input.Fingerprints = append(input.Fingerprints, managementFingerprintRecord{fingerprintRecord: fingerprintRecord{
			fingerprintTarget: fingerprintTarget{Account: "account", Group: group, Model: model},
			State:             state, Result: json.RawMessage(result), PreviousResult: json.RawMessage(previous),
		}})
		if model == models[0] {
			rows = append(rows, managementQueryRow{ID: id, Account: subAccount{ID: "account"}, Target: subTarget{GroupID: group, Active: true}})
		}
	}
	add("zero", 1, model, "done", `{"status":"mismatch","probability":0}`, "")
	add("ninety", 2, model, "done", `{"status":"match","probability":0.90}`, "")
	add("retained", 3, model, "running", `{"status":"insufficient","estimated_probability":0.98}`, `{"status":"match","probability":0.91}`)
	add("unknown", 4, model, "done", `{"status":"insufficient","estimated_probability":0.99}`, "")
	add("", 4, other, "done", `{"status":"match","probability":1}`, "")
	for i := range 28 {
		add(fmt.Sprintf("perfect-%02d", i), int64(10+i), model, "done", `{"status":"match","probability":1}`, "")
	}
	for _, tc := range []struct {
		minimum string
		total   int
		first   string
	}{
		{"", 32, "zero"}, {"0", 31, "zero"}, {"90", 30, "ninety"}, {"91", 29, "retained"}, {"99", 28, "perfect-00"},
	} {
		f := managementQueryFilters{Model: model, MinFingerprint: tc.minimum}
		evidence := managementQueryEvidenceForFilters(input, rows, f, nil)
		filtered := filterManagementQueryRows(rows, f, evidence)
		if len(filtered.Rows) != tc.total || filtered.Rows[0].ID != tc.first {
			t.Fatalf("minimum %q: got %d rows; want %d beginning with %s", tc.minimum, len(filtered.Rows), tc.total, tc.first)
		}
		page, err := buildManagementQueryPageFromRows(input, rows, f, evidence, "owner", []byte("fixture"), "", time.Now())
		if err != nil || page.Total != tc.total || len(page.Rows) != 25 || page.NextCursor == "" {
			t.Fatalf("minimum %q: pagination count=%d, page rows=%d, next=%t, error=%v", tc.minimum, page.Total, len(page.Rows), page.NextCursor != "", err)
		}
	}
	f := managementQueryFilters{MinFingerprint: "99"}
	filtered := filterManagementQueryRows(rows, f, managementQueryEvidenceForFilters(input, rows, f, nil))
	if len(filtered.Rows) != 29 || filtered.Rows[0].ID != "unknown" {
		t.Fatal("all-model view must allow evidence from any displayed model")
	}
}

func TestManagementFingerprintProbabilityThresholdValidation(t *testing.T) {
	var valid []string
	for i := 0; i <= 100; i++ {
		raw := fmt.Sprintf(`{"minFingerprint":"%d"}`, i)
		if _, err := parseManagementQuery(url.Values{"filters": {raw}}); err == nil {
			valid = append(valid, fmt.Sprint(i))
		}
	}
	want := []string{"0", "5", "10", "15", "20", "25", "30", "35", "40", "45", "50", "55", "60", "65", "70", "75", "80", "85", "90", "91", "92", "93", "94", "95", "96", "97", "98", "99"}
	if !reflect.DeepEqual(valid, want) {
		t.Fatalf("unexpected steps: %v", valid)
	}
}
