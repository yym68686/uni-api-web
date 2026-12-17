package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// Internal task data is never serialized to a browser. Credentials are stored
// separately, with contextual encryption. The previous secret already exists
// in the immutable source revision and is never copied to task metadata.
type upstreamRotation struct {
	ID, Source, Owner, Target, Account, Kind, Site, Provider, Nonce string
	Group, PreviousID, CandidateID, UserID                          int64
	Slot                                                            int
	Providers                                                       map[string]int
	Revision, OriginalRevision, PolicyRevision, Generation          int64
	Gateways                                                        []string
	Previous, Candidate, Permissions                                string
	Shared, Managed, Exclusive, Sealed, Created                     bool
	Stage, Reason, RequestHash                                      string
	Since, Started, QuietSince, LastRemoteUse                       int64
	Weight, Failures                                                int
	Held                                                            bool
	ControlRevision                                                 int64
	Samples                                                         upstreamSamples
	Baseline                                                        upstreamSamples
}

func (j upstreamRotation) deliversCandidate() bool {
	return slices.Contains([]string{"preloading", "canary", "expanding", "draining"}, j.Stage)
}

// Binds a browser action to what the administrator actually inspected.
// Progress samples alone must not invalidate an open confirmation dialog.
func (j upstreamRotation) controlTag() string {
	data, _ := json.Marshal([]any{j.ID, j.Nonce, j.Generation, j.Revision, j.Stage, j.Sealed, j.ControlRevision})
	return tokenHash(string(data))
}

func (j upstreamRotation) canCancel() bool {
	return !j.finished() && !j.Sealed && j.Stage != "creating" && j.Stage != "rolling_back" && (j.Account != "" || j.Weight < 100)
}

func (j upstreamRotation) finished() bool {
	return j.Stage == "complete" || j.Stage == "cancelled" || j.Stage == "archived"
}

type upstreamPreview struct {
	Source    string            `json:"source"`
	Provider  string            `json:"provider"`
	Slot      int               `json:"slot"`
	Site      string            `json:"site"`
	Kind      string            `json:"kind,omitempty"`
	Providers map[string]int    `json:"providers"`
	Shared    bool              `json:"shared"`
	Revision  int64             `json:"revision"`
	Expected  int               `json:"expected"`
	Ready     int               `json:"ready"`
	Baseline  int64             `json:"baseline"`
	CanStart  bool              `json:"can_start"`
	Automatic bool              `json:"automatic"`
	Reason    string            `json:"reason"`
	Binding   string            `json:"binding,omitempty"`
	Schedule  *upstreamSchedule `json:"schedule,omitempty"`
}

func (j upstreamRotation) binding() string {
	// Changing any consumer, owner, destination or binding invalidates a
	// submitted preview. Only the opaque challenge is sent to the administrator.
	material, _ := json.Marshal([]any{j.Source, j.Owner, j.Target, j.Account, j.Site, j.Kind, j.Group, j.PreviousID, j.Previous, j.Shared, j.Providers, j.Permissions})
	return tokenHash(string(material))
}

func (j upstreamRotation) publicPreview() upstreamPreview {
	return upstreamPreview{Source: j.Source, Provider: j.Provider, Slot: j.Slot, Site: j.Site, Kind: j.Kind, Providers: j.Providers, Shared: j.Shared,
		Revision: j.Revision, Expected: expectedMembers("ROTATION_GATEWAY_REPLICAS"), Ready: len(j.Gateways),
		Baseline: j.Baseline.Completed, CanStart: j.Reason == "", Automatic: j.Reason == "" && j.Managed, Reason: j.Reason, Binding: j.binding()}
}

func validUpstreamKey(k string) bool {
	if len(k) < 8 || len(k) > 8192 || strings.ContainsAny(k, ",*") || strings.Contains(k, "$") {
		return false
	}
	for i := 0; i < len(k); i++ {
		if k[i] < 33 || k[i] > 126 {
			return false
		}
	}
	return true
}

func upstreamSite(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || u.User != nil || u.Hostname() == "" {
		return ""
	}
	return subBindingSite(base)
}

func upstreamReferences(providers []configuredProvider, provider string, slot int) (j upstreamRotation) {
	j.Provider, j.Slot, j.Providers = provider, slot, map[string]int{}
	for _, p := range providers {
		if p.Provider != provider {
			continue
		}
		keys := providerKeys(p.API)
		if slot < 0 || slot >= len(keys) || !validUpstreamKey(keys[slot]) || j.Previous != "" {
			j.Reason = "unsupported_slot"
			return
		}
		j.Previous = tokenHash(keys[slot])
		j.Site = upstreamSite(p.Base)
	}
	if j.Previous == "" || j.Site == "" {
		j.Reason = "unsupported_slot"
		return
	}
	for _, p := range providers {
		for i, key := range providerKeys(p.API) {
			if tokenHash(key) != j.Previous {
				continue
			}
			if upstreamSite(p.Base) != j.Site {
				j.Reason = "multiple_sites"
			}
			if _, has := j.Providers[p.Provider]; has {
				j.Reason = "duplicate_slot"
			}
			j.Providers[p.Provider] = i
			for _, mode := range p.ServiceTierRouting {
				if mode != "" && mode != "disabled" && mode != "off" && mode != "standard" && mode != "unconfigured" {
					j.Reason = "tier_evidence"
				}
			}
		}
	}
	return
}

// Resolve many slots from one consistent inventory. The batch view does
// not log in to vendor sites or send candidates to them.
func (s *controlStore) resolveUpstreams(ctx context.Context, tx *sql.Tx, source string, targets map[string]*upstreamRotation) error {
	rows, err := tx.QueryContext(ctx, `SELECT a.id,a.owner,a.base,a.provider_kind,t.group_id,t.routing_key_id,
 t.encrypted_routing_key,t.remote_key_id,t.encrypted_key,t.active
 FROM console_sub_targets t JOIN console_sub_accounts a ON a.id=t.account_id
 WHERE t.encrypted_routing_key<>'' OR t.encrypted_key<>''`)
	if err != nil {
		return err
	}
	defer rows.Close()
	lookup := func(cipher string) (*upstreamRotation, error) {
		if cipher == "" {
			return nil, nil
		}
		secret, e := s.decrypt(cipher)
		if e != nil {
			return nil, errUpstreamUnavailable
		}
		return targets[tokenHash(secret)], nil
	}
	for rows.Next() {
		var account, owner, base, kind, route, probe string
		var group, id, probeID int64
		var active bool
		if err = rows.Scan(&account, &owner, &base, &kind, &group, &id, &route, &probeID, &probe, &active); err != nil {
			return err
		}
		business, e := lookup(route)
		if e != nil {
			return e
		}
		test, e := lookup(probe)
		if e != nil {
			return e
		}
		if test != nil && business != test && test.Reason == "" {
			test.Reason = "ownership_conflict"
		}
		if business == nil || business.Reason != "" {
			continue
		}
		j := business
		shared := test == business
		if !active || owner != j.Owner || id <= 0 || group <= 0 || j.Account != "" || shared != (probeID == id) || base != j.Site {
			j.Reason = "ownership_conflict"
			continue
		}
		j.Account, j.Kind, j.Group, j.PreviousID, j.Shared = account, kind, group, id, shared
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	keys := make([]string, 0, len(targets))
	for k := range targets {
		keys = append(keys, k)
	}
	others, err := tx.QueryContext(ctx, `SELECT DISTINCT k FROM console_configured_channels c
 CROSS JOIN LATERAL jsonb_array_elements_text(c.key_hashes) AS refs(k)
 WHERE c.active AND c.source_id<>$1 AND k=ANY($2::text[])`, source, keys)
	if err != nil {
		return err
	}
	defer others.Close()
	for others.Next() {
		var k string
		if err = others.Scan(&k); err != nil {
			return err
		}
		targets[k].Reason = "multiple_sources"
	}
	if err = others.Err(); err != nil {
		return err
	}
	others.Close()
	indexed, err := tx.QueryContext(ctx, `SELECT key_hash,account_id,group_id,remote_key_id FROM console_sub_key_index WHERE key_hash=ANY($1::text[])`, keys)
	if err != nil {
		return err
	}
	defer indexed.Close()
	for indexed.Next() {
		var k, account string
		var group, id int64
		if err = indexed.Scan(&k, &account, &group, &id); err != nil {
			return err
		}
		j := targets[k]
		if j.Reason == "" && (j.Account != account || j.Group != group || j.PreviousID != id) {
			j.Reason = "ownership_conflict"
		}
	}
	if err = indexed.Err(); err != nil {
		return err
	}
	for _, j := range targets {
		if j.Reason != "" {
			continue
		}
		if j.Account == "" {
			j.Kind = "external"
		} else if j.Kind != "sub2api" && j.Kind != "newapi" {
			j.Reason = "unsupported_site"
		}
	}
	return nil
}
func (s *controlStore) resolveUpstream(ctx context.Context, tx *sql.Tx, j *upstreamRotation) error {
	return s.resolveUpstreams(ctx, tx, j.Source, map[string]*upstreamRotation{j.Previous: j})
}

func (j *upstreamRotation) bindGateways(reports []gatewayReceipt, generation int64) bool {
	if len(reports) == 0 || len(reports) != expectedMembers("ROTATION_GATEWAY_REPLICAS") {
		return false
	}
	seen := map[string]bool{}
	for _, r := range reports {
		u := r.Upstream
		if r.Applied != j.Revision || u == nil || u.Protocol != 1 || u.Operation != "" || u.Generation != generation || !freshUpstream(u) || seen[r.Instance] {
			return false
		}
		seen[r.Instance] = true
	}
	j.Gateways = roster(reports)
	return true
}

func freshUpstream(u *upstreamReport) bool {
	delta := time.Now().UnixMilli() - u.Sample
	return u.Seq > 0 && delta >= -5000 && delta < 25000
}

func (s *Service) previewUpstream(ctx context.Context, owner, source, provider string, slot int) (upstreamRotation, error) {
	src, err := s.control.source(ctx, source)
	if err != nil {
		return upstreamRotation{}, err
	}
	providers, err := effectiveProviders(ctx, src, true)
	if err != nil {
		return upstreamRotation{}, err
	}
	j := upstreamReferences(providers, provider, slot)
	j.Source, j.Owner, j.Target = source, owner, controlTarget(src)
	if j.Reason != "" {
		return j, nil
	}
	tx, err := s.control.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return j, err
	}
	defer tx.Rollback()
	state, err := s.control.managedState(ctx, tx, source, false)
	if err != nil {
		return j, err
	}
	j.OriginalRevision, j.Revision = state.Published, state.Published
	if err = s.control.resolveUpstream(ctx, tx, &j); err != nil || j.Reason != "" {
		return j, err
	}
	policy, err := s.control.readUpstreamPolicy(ctx, tx, source)
	if err != nil {
		return j, err
	}
	j.Generation = policy.Generation
	reports, err := gatewayReports(ctx, tx, source)
	if err != nil {
		return j, err
	}
	var busy bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_upstream_rotations WHERE source_id=$1 AND NOT finished
 AND (stage<>'awaiting_external' OR task->>'Candidate'=$2 OR (account_id=$3 AND group_id=$4 AND $3<>'')))`, source, j.Previous, j.Account, j.Group).Scan(&busy); err != nil {
		return j, err
	}
	switch {
	case source != os.Getenv("ROTATION_SOURCE_ID") || os.Getenv("ROTATION_STRICT_ROLES") != "true" || j.Revision == 0:
		j.Reason = "unmanaged"
	case busy:
		j.Reason = "busy"
	case state.Requested || state.Draft > state.Published:
		j.Reason = "pending_draft"
	case slices.Contains(policy.Retired, j.Previous):
		j.Reason = "retired"
	case !j.bindGateways(reports, policy.Generation):
		j.Reason = "roster"
	}
	if j.Reason == "" {
		version, e := s.control.managedVersion(ctx, tx, j.Source, j.Revision)
		if e != nil {
			return j, e
		}
		if _, e = candidateUpstreamBundle(version.Bundle, j, j.Previous, "rotation-preview"); e != nil {
			j.Reason = "unverified_references"
		}
	}
	if err = tx.Commit(); err != nil || j.Reason != "" {
		return j, err
	}
	if j.Account != "" {
		original, readErr := s.remoteUpstream(ctx, &j, j.PreviousID, j.Previous)
		if readErr != nil {
			j.Reason = "remote_unverified"
			return j, nil
		}
		if !original.Eligible {
			j.Reason = "policy_unsupported"
			return j, nil
		}
		j.UserID, j.Permissions = original.UserID, original.Permissions
		j.Managed = original.CanCreate
	}
	return j, nil
}

func (s *controlStore) recheckUpstream(ctx context.Context, tx *sql.Tx, j upstreamRotation, expectedID int64, expectedHash string) error {
	check := upstreamRotation{Source: j.Source, Previous: expectedHash, Site: j.Site, Owner: j.Owner}
	if err := s.resolveUpstream(ctx, tx, &check); err != nil {
		return err
	}
	if check.Reason != "" || check.Account != j.Account || check.PreviousID != expectedID || check.Group != j.Group || j.Shared != check.Shared || check.Kind != j.Kind {
		return errUpstreamConflict
	}
	return nil
}

func loadUpstream(ctx context.Context, tx *sql.Tx, source, id string, lock bool) (j upstreamRotation, encrypted string, err error) {
	query := `SELECT task,encrypted_candidate FROM console_upstream_rotations WHERE source_id=$1 AND operation_id=$2`
	if lock {
		query += " FOR UPDATE"
	}
	var data []byte
	if err = tx.QueryRowContext(ctx, query, source, id).Scan(&data, &encrypted); err == nil {
		err = json.Unmarshal(data, &j)
	}
	return
}

func (s *controlStore) checkUpstreamTask(ctx context.Context, tx *sql.Tx, j upstreamRotation) (upstreamPolicy, error) {
	var p upstreamPolicy
	state, err := s.managedState(ctx, tx, j.Source, true)
	if err != nil {
		return p, err
	}
	if j.Revision != state.Published || state.Draft > state.Published || state.Requested {
		return p, errUpstreamConflict
	}
	p, err = s.readUpstreamPolicy(ctx, tx, j.Source)
	if err != nil {
		return p, err
	}
	if p.Generation != j.Generation {
		return p, errUpstreamConflict
	}
	return p, nil
}

func saveUpstream(ctx context.Context, tx *sql.Tx, j upstreamRotation, encrypted, actor string, delay time.Duration) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO console_upstream_rotations(operation_id,source_id,owner,account_id,group_id,stage,task,encrypted_candidate,finished,next_run)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,clock_timestamp()+$10*interval '1 second')
 ON CONFLICT(operation_id) DO UPDATE SET stage=excluded.stage,task=excluded.task,encrypted_candidate=excluded.encrypted_candidate,
 finished=excluded.finished,next_run=excluded.next_run,updated_at=clock_timestamp() WHERE NOT console_upstream_rotations.finished AND console_upstream_rotations.source_id=excluded.source_id AND console_upstream_rotations.owner=excluded.owner AND console_upstream_rotations.task->>'Nonce'=excluded.task->>'Nonce'`, j.ID, j.Source, j.Owner, j.Account, j.Group, j.Stage, data, encrypted, j.finished(), delay.Seconds())
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return errUpstreamConflict
	}
	if j.Stage == "cancelled" || j.Stage == "archived" {
		if _, err = tx.ExecContext(ctx, `UPDATE console_upstream_schedules SET enabled=false,reason='needs_review' WHERE source_id=$1 AND account_id=$2 AND group_id=$3`, j.Source, j.Account, j.Group); err != nil {
			return err
		}
	}
	if actor != "" {
		evidence, _ := json.Marshal(map[string]any{"reason": j.Reason, "generation": j.Generation, "revision": j.Revision, "weight": j.Weight, "gateways": j.Gateways, "quiet_since": j.QuietSince, "held": j.Held, "samples": j.Samples})
		_, err = tx.ExecContext(ctx, `INSERT INTO console_upstream_events(operation_id,actor,stage,evidence) VALUES($1,$2,$3,$4)`, j.ID, actor, j.Stage, evidence)
	}
	return err
}

func (in upstreamCommand) requestHash() string {
	data, _ := json.Marshal([]any{in.Operation, in.Provider, in.Slot, in.Exclusive, in.Revision, in.Binding, in.RemoteID, tokenHash(in.Candidate)})
	return tokenHash(string(data))
}
