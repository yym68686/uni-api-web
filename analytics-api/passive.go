package main

import "strings"

// Only attempt facts have receipts. Each filter contributes at most once per
// attempt, including when access and sampling both match in different frames.
const samplingScope = "(lower(model)='gpt-6.3-astra' OR lower(upstream_model)='gpt-6.3-astra')"
const automaticSampling = samplingScope + " AND p->>'requested_098'='false' AND p->>'sent_098'='false'"
const samplingHit = "(" + automaticSampling + " AND p->>'top_p'='0.98')"
const receiptHit = "(p->>'access'='null' OR " + samplingHit + ")"
const receiptChecked = "(p->>'access' IN ('standard','null') OR (" + automaticSampling + " AND p->>'top_p' IN ('1','0.98')))"

var passiveFields = []struct{ name, condition string }{
	{"samples", "p IS NOT NULL"},
	{"standard", "p->>'access'='standard'"},
	{"explicit_null", "p->>'access'='null'"},
	{"empty", "p->>'access'='empty'"},
	{"access_missing", "p->>'access'='missing'"},
	{"top_one", "p->>'top_p'='1'"},
	{"top_098", "p->>'top_p'='0.98'"},
	{"top_missing", "p->>'top_p'='missing'"},
	{"requested_098", "p->>'top_p'='0.98' AND p->>'requested_098'='true'"},
	{"wire_098", "p->>'top_p'='0.98' AND p->>'sent_098'='true' AND p->>'requested_098'='false'"},
	{"top_checked", automaticSampling + " AND p->>'top_p' IN ('1','0.98')"},
	{"unexpected_098", samplingHit},
	{"checked", receiptChecked},
	{"suspect", receiptHit},
	{"blocked", receiptHit + " AND failure_reason='empty_access_programs'"},
}

func passiveSQL() (string, string, string) {
	var columns, facts, sums []string
	for _, f := range passiveFields {
		name := "passive_" + f.name
		columns = append(columns, name)
		facts = append(facts, "count(*) FILTER(WHERE "+f.condition+")")
		sums = append(sums, "sum("+name+")")
	}
	return strings.Join(columns, ","), strings.Join(facts, ","), strings.Join(sums, ",")
}

var passiveColumns, passiveFactAggregate, passiveRollupAggregate = passiveSQL()

type passiveStats map[string]int64

func passiveValues(values []int64, success bool) passiveStats {
	if len(values) != len(passiveFields) || values[0] == 0 {
		return nil
	}
	p := passiveStats{}
	for i, field := range passiveFields {
		p[field.name] = values[i]
	}
	if success {
		p["successful"] = p["suspect"]
	}
	return p
}
func (p *passiveStats) merge(x passiveStats) {
	if x == nil {
		return
	}
	if *p == nil {
		*p = passiveStats{}
	}
	for k, v := range x {
		(*p)[k] += v
	}
}
