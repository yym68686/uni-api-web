package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

func subTierModel(model string) bool {
	return subCapabilityModel(model) && subModelProtocol(model) == "responses"
}

func supportsServiceTierProbe(model, tier string) bool {
	return tier != "ultrafast" || canonicalPriceModel(model) != "gpt-6.3-astra"
}

func subSiteProbeTiers(model string) []string {
	if !subTierModel(model) {
		return nil
	}
	if !supportsServiceTierProbe(model, "ultrafast") {
		return []string{"fast"}
	}
	return []string{"fast", "ultrafast"}
}

// Site probes record the observed tier for a specific group and upstream
// model. An import can bind that result to the group's installed channel.
type subTierProbe struct {
	Status    string `json:"status"`
	Observed  string `json:"observed,omitempty"`
	CheckedAt int64  `json:"checked_at"`
}

type subSiteTierWork struct {
	group            int64
	model, key, tier string
}

// Speed tiers do not occupy main model workers. Both tiers still pass
// through the same HTTP limits and persist independently behind the job fence.
func (s *Service) subTestSiteTiers(ctx context.Context, id, base, job, run string, pool *siteCapabilityPool) error {
	if run == "" {
		return nil
	}
	rows, err := s.control.db.QueryContext(ctx, `SELECT m.group_id,m.model,t.encrypted_key,tier
 FROM console_sub_models m JOIN console_sub_targets t USING(account_id,group_id)
 CROSS JOIN LATERAL unnest(m.pending_tiers) AS tier
 WHERE m.account_id=$1 AND m.sync_run_id=$2 AND m.state='done' AND t.active
 AND tier IN ('fast','ultrafast') ORDER BY m.group_id,m.model,tier`, id, run)
	if err != nil {
		return err
	}
	var work []subSiteTierWork
	for rows.Next() {
		var t subSiteTierWork
		if err = rows.Scan(&t.group, &t.model, &t.key, &t.tier); err != nil {
			break
		}
		work = append(work, t)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return err
	}
	clients := make(map[int64]*http.Client)
	for _, t := range work {
		if clients[t.group] == nil {
			client, err := s.siteProbeClient(ctx, subHTTP, id, t.group, job)
			if err != nil {
				return err
			}
			clients[t.group] = client
		}
	}
	var once sync.Once
	var first error
	fail := func(err error) {
		log.Printf("site tier result save failed class=%s", databaseErrorClass(err))
		once.Do(func() { first = errors.New("档位检测结果保存失败") })
	}
	pool.probe(ctx, len(work), true, func(i int) bool {
		t := work[i]
		key, err := s.control.decrypt(t.key)
		if err != nil {
			once.Do(func() { first = errors.New("档位检测 key 无法解密") })
			return false
		}
		// Once claimed, this billable request must not be replayed on a
		// restart, even if the upstream response is still uncertain.
		n, err := s.subProbeWrite(ctx, `UPDATE console_sub_models SET pending_tiers=array_remove(pending_tiers,$4::text),
 running_tiers=array_append(running_tiers,$4::text)
 WHERE account_id=$1 AND group_id=$2 AND model=$3 AND $4=ANY(pending_tiers) AND state='done' AND sync_run_id=$6
 AND EXISTS(SELECT 1 FROM console_sub_accounts WHERE id=$1 AND job_id=$5 AND state='running'
 AND COALESCE(sync_lease_until,lease_until)>clock_timestamp() FOR SHARE)`, id, t.group, t.model, t.tier, job, run)
		if err != nil {
			fail(err)
			return false
		}
		if n == 0 {
			return true
		}
		probe := probeSiteTier(ctx, clients[t.group], base, key, t.model, t.tier)
		if ctx.Err() != nil {
			return false
		}
		_, err = s.subProbeWrite(ctx, `UPDATE console_sub_models
 SET result=CASE WHEN $4::jsonb->>'status'<>'inconclusive' OR COALESCE(result->'service_tiers'->$6::text->>'status','') NOT IN ('supported','unsupported','not_honored')
 THEN jsonb_set(result,'{service_tiers}',COALESCE(result->'service_tiers','{}'::jsonb) || jsonb_build_object($6::text,$4::jsonb)) ELSE result END,
 tier_read_version=tier_read_version+1,running_tiers=array_remove(running_tiers,$6::text)
 WHERE account_id=$1 AND group_id=$2 AND model=$3 AND state='done' AND sync_run_id=$7 AND $6=ANY(running_tiers) AND EXISTS
 (SELECT 1 FROM console_sub_accounts WHERE id=$1 AND job_id=$5 AND state='running'
 AND COALESCE(sync_lease_until,lease_until)>clock_timestamp() FOR SHARE)`,
			id, t.group, t.model, mustJSON(probe), job, t.tier, run)
		if err != nil {
			fail(err)
		}
		return true
	})
	if first != nil {
		return first
	}
	return ctx.Err()
}

func probeSiteTier(ctx context.Context, client *http.Client, base, key, model, tier string) subTierProbe {
	out := subTierProbe{Status: "inconclusive", CheckedAt: time.Now().Unix()}
	if !supportsServiceTierProbe(model, tier) {
		out.Status = "unsupported"
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	payload := map[string]any{"model": model, "input": []map[string]string{{"role": "user", "content": "Reply OK."}},
		"instructions": "", "service_tier": tier, "store": false, "stream": true}
	if tier == persistentCheck {
		delete(payload, "service_tier")
		payload["reasoning"] = map[string]string{"effort": "disabled"}
	}
	body := mustJSON(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/responses", strings.NewReader(body))
	if err != nil {
		return out
	}
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream, application/json")
	req.Header.Set("X-Request-ID", "site-tier-"+randomID())
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.Do(req)
	if err != nil {
		return out
	}
	defer resp.Body.Close()
	const budget = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, budget+1))
	if err != nil || len(raw) > budget {
		return out
	}
	if resp.StatusCode == 400 || resp.StatusCode == 422 {
		var denial struct {
			Error struct{ Param, Code, Message string } `json:"error"`
		}
		if json.Unmarshal(raw, &denial) != nil {
			return out
		}
		if tier == persistentCheck {
			if denial.Error.Param == "reasoning.effort" && strings.Contains(denial.Error.Message, "disabled") && (denial.Error.Code == "unsupported_value" || denial.Error.Code == "unsupported_parameter") {
				out.Status = "unsupported"
			}
			return out
		}
		if denial.Error.Param == "service_tier" {
			switch denial.Error.Code {
			case "unsupported_service_tier", "service_tier_not_supported", "service_tier_not_allowed":
				out.Status = "unsupported"
			default:
				if strings.Contains(denial.Error.Message, "The requested service tier is not allowed for this project.") {
					out.Status = "unsupported"
				}
			}
		}
		return out
	}
	if resp.StatusCode != 200 {
		return out
	}
	if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		raw = siteTierCompletedEvent(raw)
	}
	var completed struct {
		ID, Model, Status string
		Reasoning         struct{ Effort string } `json:"reasoning"`
		Tier              string                  `json:"service_tier"`
		Output            []json.RawMessage       `json:"output"`
		Error             json.RawMessage         `json:"error"`
	}
	if json.Unmarshal(raw, &completed) != nil || completed.Status != "completed" || completed.Model != model ||
		completed.ID == "" || completed.Output == nil || len(completed.Error) > 0 && string(completed.Error) != "null" {
		return out
	}
	if tier == persistentCheck {
		switch completed.Reasoning.Effort {
		case "disabled":
			out.Status, out.Observed = "supported", "disabled"
		case "none", "minimal", "low", "medium", "high", "xhigh":
			out.Status, out.Observed = "not_honored", completed.Reasoning.Effort
		}
		return out
	}
	switch completed.Tier {
	case "fast", "priority", "ultrafast", "default", "flex", "scale":
		out.Observed, out.Status = completed.Tier, "not_honored"
		if completed.Tier == tier || tier == "fast" && completed.Tier == "priority" {
			out.Status = "supported"
		}
	}
	return out
}

func siteTierCompletedEvent(raw []byte) json.RawMessage {
	reader := bufio.NewScanner(bytes.NewReader(raw))
	reader.Buffer(make([]byte, 4096), 256<<10)
	var completed json.RawMessage
	var data strings.Builder
	eventName := ""
	flush := func() bool {
		var event struct {
			Type     string          `json:"type"`
			Response json.RawMessage `json:"response"`
		}
		if data.Len() != 0 {
			_ = json.Unmarshal([]byte(data.String()), &event)
		}
		data.Reset()
		if event.Type == "response.failed" || event.Type == "response.incomplete" || event.Type == "error" ||
			eventName == "response.failed" || eventName == "response.incomplete" || eventName == "error" {
			return false
		}
		eventName = ""
		if event.Type == "response.completed" {
			if completed != nil {
				return false
			}
			completed = event.Response
		}
		return true
	}
	for reader.Scan() {
		line := reader.Text()
		if line == "" {
			if !flush() {
				return nil
			}
		} else if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(line[len("event:"):])
		} else if strings.HasPrefix(line, "data:") {
			data.WriteString(strings.TrimPrefix(line[len("data:"):], " "))
			data.WriteByte('\n')
		}
	}
	if reader.Err() != nil || !flush() {
		return nil
	}
	return completed
}
