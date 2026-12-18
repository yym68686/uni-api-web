package main

import (
	"encoding/json"
	"math/big"
	"strconv"
	"strings"
)

var astraRequested098 = func() bool {
	var request struct {
		TopP json.RawMessage `json:"top_p"`
	}
	if err := json.Unmarshal(astraQualityBody63, &request); err != nil {
		panic(err)
	}
	return astraIs098(astraTopP(request.TopP))
}()

// Only persist fixed labels. The response ID is local to one HTTP attempt.
type astraStreamSignals struct {
	Hit098       bool               `json:"hit_098"`
	ExplicitNull bool               `json:"explicit_null"`
	Requested098 bool               `json:"requested_098,omitempty"`
	Events       []astraSignalEvent `json:"events"`
}

type astraSignalEvent struct {
	Stage  string `json:"stage"`
	TopP   string `json:"top_p"`
	Access string `json:"access_programs"`
}

func astraTopP(raw json.RawMessage) string {
	switch string(raw) {
	case "":
		return "missing"
	case "null":
		return "null"
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil && (s == "0.98" || s == "1" || s == "1.0") {
			return strconv.Quote(s)
		}
		return "other"
	}
	// Reject nearby decimals that round to 0.98 in binary floating point.
	// Filter out extreme exponents before parsing the exact value.
	if len(raw) > 64 {
		return "other"
	}
	f, err := strconv.ParseFloat(string(raw), 64)
	if err != nil || (f != 0.98 && f != 1) {
		return "other"
	}
	n, ok := new(big.Rat).SetString(string(raw))
	if ok && n.Cmp(big.NewRat(98, 100)) == 0 {
		return "0.98"
	}
	if ok && n.Cmp(big.NewRat(1, 1)) == 0 {
		return "1"
	}
	return "other"
}

func astraIs098(value string) bool {
	return value == "0.98" || value == `"0.98"`
}

func astraAccess(raw json.RawMessage) string {
	switch string(raw) {
	case "":
		return "missing"
	case "null":
		return "null"
	}
	var fields map[string]json.RawMessage
	var cyber string
	if json.Unmarshal(raw, &fields) == nil && json.Unmarshal(fields["cyber"], &cyber) == nil && cyber == "standard" {
		return "standard"
	}
	return "other"
}

type astraStreamTracker struct {
	id      string
	signals astraStreamSignals
}

// One targeted POST must describe a single response. Missing IDs are allowed
// for compatible gateways, but never pool evidence across conflicting IDs.
func (t *astraStreamTracker) observe(kind, id string, topP, access json.RawMessage) bool {
	if id != "" {
		if t.id != "" && t.id != id {
			return false
		}
		t.id = id
	}
	switch kind {
	case "response.created", "response.in_progress", "response.completed", "response.done",
		"response.failed", "response.incomplete", "response.cancelled", "response.error", "error":
	default:
		return true
	}
	e := astraSignalEvent{strings.TrimPrefix(kind, "response."), astraTopP(topP), astraAccess(access)}
	s := &t.signals
	// Bound repeated progress events while retaining the first evidence of
	// each signal and the terminal snapshot even when it clears both fields.
	for _, prior := range s.Events {
		if prior.Stage != e.Stage {
			continue
		}
		if e.Stage == "created" {
			return false
		}
		if (!astraIs098(e.TopP) || s.Hit098) && (e.Access != "null" || s.ExplicitNull) {
			return true
		}
	}
	s.Hit098 = s.Hit098 || astraIs098(e.TopP)
	s.ExplicitNull = s.ExplicitNull || e.Access == "null"
	s.Events = append(s.Events, e)
	return true
}
