package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

var errUpstreamConflict = errors.New("upstream rotation preconditions changed")
var errUpstreamUnavailable = errors.New("upstream rotation is not eligible")

type upstreamReport struct {
	Protocol    int    `json:"protocol"`
	Generation  int64  `json:"generation"`
	Seq         int64  `json:"seq"`
	Operation   string `json:"operation"`
	Weight      int    `json:"weight"`
	Check       string `json:"check"`
	Draining    int64  `json:"draining"`
	LastDrained int64  `json:"last_drained_ms"`
	Sample      int64  `json:"sample_ms"`
}

type upstreamPolicy struct {
	Generation int64             `json:"generation"`
	Aliases    map[string]string `json:"aliases"`
	Retired    []string          `json:"retired"`
	Rollout    *upstreamRollout  `json:"rollout"`
}

type upstreamRollout struct {
	Operation string         `json:"operation"`
	Revision  int64          `json:"revision"`
	Site      string         `json:"site"`
	Providers map[string]int `json:"providers"`
	Previous  string         `json:"previous"`
	Candidate string         `json:"candidate"`
	Weight    int            `json:"weight"`
}

func (s *controlStore) readUpstreamPolicy(ctx context.Context, tx *sql.Tx, source string) (p upstreamPolicy, err error) {
	p.Aliases = map[string]string{}
	p.Retired = []string{}
	var aliases, retired []byte
	err = tx.QueryRowContext(ctx, `SELECT generation,aliases,retired FROM console_upstream_policies WHERE source_id=$1`, source).Scan(&p.Generation, &aliases, &retired)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err == nil {
		err = json.Unmarshal(aliases, &p.Aliases)
	}
	if err == nil {
		err = json.Unmarshal(retired, &p.Retired)
	}
	return
}

func (s *controlStore) upstreamDelivery(ctx context.Context, tx *sql.Tx, source string, revision, applied int64) (upstreamPolicy, json.RawMessage, error) {
	policy, err := s.readUpstreamPolicy(ctx, tx, source)
	if err != nil {
		return policy, nil, err
	}
	var task upstreamRotation
	var raw []byte
	var encrypted string
	err = tx.QueryRowContext(ctx, `SELECT task,encrypted_candidate FROM console_upstream_rotations WHERE source_id=$1 AND NOT finished AND stage<>'awaiting_external'`, source).Scan(&raw, &encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return policy, nil, nil
	}
	if err != nil {
		return policy, nil, err
	}
	if err = json.Unmarshal(raw, &task); err != nil {
		return policy, nil, err
	}
	if !task.deliversCandidate() {
		return policy, nil, nil
	}
	if revision != task.Revision || task.Generation != policy.Generation {
		return policy, nil, errUpstreamConflict
	}
	secret, err := s.upstreamSecret(task, encrypted)
	if err != nil {
		return policy, nil, err
	}
	policy.Rollout = &upstreamRollout{Operation: task.ID, Revision: task.PolicyRevision, Site: task.Site, Providers: task.Providers,
		Previous: task.Previous, Candidate: secret, Weight: task.Weight}
	if task.Stage == "preloading" && applied == revision {
		version, e := s.managedVersion(ctx, tx, source, revision)
		if e != nil {
			return policy, nil, e
		}
		staged, e := candidateUpstreamBundle(version.Bundle, task, task.Previous, secret)
		return policy, staged, e
	}
	return policy, nil, nil
}

func (s *controlStore) upstreamSecret(task upstreamRotation, encrypted string) (string, error) {
	plain, err := s.decrypt(encrypted)
	prefix := task.Source + "\n" + task.ID + "\n" + task.Site + "\n" + task.Owner + "\n" + task.Account + "\n"
	if err != nil || !strings.HasPrefix(plain, prefix) || tokenHash(strings.TrimPrefix(plain, prefix)) != task.Candidate {
		return "", errUpstreamConflict
	}
	return strings.TrimPrefix(plain, prefix), nil
}

func (s *controlStore) encryptUpstreamSecret(task upstreamRotation, secret string) (string, error) {
	return s.encrypt(task.Source + "\n" + task.ID + "\n" + task.Site + "\n" + task.Owner + "\n" + task.Account + "\n" + secret)
}

func advanceUpstreamPolicy(ctx context.Context, tx *sql.Tx, task *upstreamRotation, p upstreamPolicy) (err error) {
	if task.Candidate != "" {
		logical := p.Aliases[task.Previous]
		if logical == "" {
			logical = task.Previous
		}
		if old := p.Aliases[task.Candidate]; old != "" && old != logical {
			return errUpstreamConflict
		}
		p.Aliases[task.Candidate] = logical
	}
	if task.Sealed && !slices.Contains(p.Retired, task.Previous) {
		p.Retired = append(p.Retired, task.Previous)
		slices.Sort(p.Retired)
	}
	aliases, err := json.Marshal(p.Aliases)
	if err != nil {
		return err
	}
	retired, err := json.Marshal(p.Retired)
	if err != nil {
		return err
	}
	task.Generation = p.Generation + 1
	task.PolicyRevision = task.Revision
	_, err = tx.ExecContext(ctx, `INSERT INTO console_upstream_policies(source_id,generation,aliases,retired) VALUES($1,$2,$3,$4)
 ON CONFLICT(source_id) DO UPDATE SET generation=excluded.generation,aliases=excluded.aliases,retired=excluded.retired`, task.Source, task.Generation, aliases, retired)
	return
}

func (s *controlStore) guardUpstreamEdit(ctx context.Context, tx *sql.Tx, source string, in managedAction) error {
	if in.Action == "reject" {
		return nil
	}
	var rotating bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_upstream_rotations WHERE source_id=$1 AND NOT finished AND stage <> 'awaiting_external')`, source).Scan(&rotating); err != nil {
		return err
	}
	if rotating {
		if in.Action != "commit" || in.Operation == "" {
			return errUpstreamConflict
		}
		before, e := s.managedVersion(ctx, tx, source, in.Expected)
		if e != nil {
			return e
		}
		if !creditOnly(before.Bundle, in.Bundle, *in.Credits) {
			return errUpstreamConflict
		}
	}
	p, err := s.readUpstreamPolicy(ctx, tx, source)
	if err != nil || len(p.Retired) == 0 {
		return err
	}
	bundle := in.Bundle
	if in.Action == "publish" || in.Action == "promote" {
		v, e := s.managedVersion(ctx, tx, source, in.Draft)
		if e != nil {
			return e
		}
		bundle = v.Bundle
	}
	return rejectRetiredUpstreamBundle(bundle, p.Retired)
}

// The managed bundle contains an editable base and preserved controls. Visit
// both, including inactive definitions, so a later reset cannot reintroduce a
// retired key. The running gateway independently checks its compiled graph.
func visitUpstreamSecrets(bundle []byte, scope *upstreamRotation, transform func(string) (string, error)) ([]byte, int, error) {
	var raw managedBundle
	if err := json.Unmarshal(bundle, &raw); err != nil {
		return nil, 0, err
	}
	decode := func(data json.RawMessage, dest *map[string]any) error {
		decoder := json.NewDecoder(strings.NewReader(string(data)))
		decoder.UseNumber()
		return decoder.Decode(dest)
	}
	var base, controls map[string]any
	if raw.Schema != 1 || decode(raw.Base, &base) != nil || decode(raw.Controls, &controls) != nil || base == nil || controls == nil {
		return nil, 0, errUpstreamUnavailable
	}
	changed := 0
	var replace func(any) (any, error)
	replace = func(value any) (any, error) {
		switch v := value.(type) {
		case string:
			next, err := transform(strings.TrimSpace(v))
			if err != nil {
				return nil, err
			}
			if next != "" && next != strings.TrimSpace(v) {
				changed++
				return next, nil
			}
		case []any:
			for i, k := range v {
				next, err := replace(k)
				if err != nil {
					return nil, err
				}
				v[i] = next
			}
		}
		return value, nil
	}
	sites := map[string]string{}
	field := func(o map[string]any, k, name, base string) error {
		count := changed
		if v, ok := o[k]; ok {
			out, err := replace(v)
			if err != nil {
				return err
			}
			if count != changed && scope != nil {
				if _, known := scope.Providers[name]; !known || upstreamSite(base) != scope.Site {
					return errUpstreamConflict
				}
			}
			o[k] = out
		}
		return nil
	}
	_, hasProviderBase := base["providers"]
	for _, list := range []string{"providers", "video_providers"} {
		values, _ := base[list].([]any)
		for _, item := range values {
			provider, _ := item.(map[string]any)
			name, _ := provider["provider"].(string)
			base, _ := provider["base_url"].(string)
			if list == "video_providers" {
				name = ""
			} else {
				sites[name] = base
			}
			for _, k := range []string{"api", "api_key"} {
				if err := field(provider, k, name, base); err != nil {
					return nil, 0, err
				}
			}
		}
	}
	channels, _ := controls["temporary_channels"].([]any)
	for _, item := range channels {
		c, _ := item.(map[string]any)
		name, _ := c["provider"].(string)
		base, _ := c["base_url"].(string)
		sites[name] = base
		if err := field(c, "api_key", name, base); err != nil {
			return nil, 0, err
		}
		definition, _ := c["definition"].(map[string]any)
		if dest, ok := definition["base_url"].(string); ok {
			base = dest
		}
		if id, ok := definition["provider"].(string); ok && id != name {
			name = ""
		}
		if err := field(definition, "api", name, base); err != nil {
			return nil, 0, err
		}
	}
	settings, _ := controls["channel_settings"].(map[string]any)
	for name, item := range settings {
		c, _ := item.(map[string]any)
		edits, _ := c["set"].(map[string]any)
		base, found := sites[name]
		if !found && scope != nil && !hasProviderBase {
			base = scope.Site
		} // Standalone control snapshots omit the base providers.
		if addr, ok := edits["/base_url"].(string); ok {
			base = addr
		}
		for k := range edits {
			if k == "/api" || strings.HasPrefix(k, "/api/") {
				if err := field(edits, k, name, base); err != nil {
					return nil, 0, err
				}
			}
		}
	}
	if changed == 0 {
		return bundle, 0, nil
	}
	raw.Base, _ = json.Marshal(base)
	raw.Controls, _ = json.Marshal(controls)
	data, err := json.Marshal(raw)
	return data, changed, err
}

func rejectRetiredUpstreamBundle(bundle []byte, retired []string) error {
	_, _, err := visitUpstreamSecrets(bundle, nil, func(key string) (string, error) {
		if slices.Contains(retired, tokenHash(key)) {
			return "", errUpstreamConflict
		}
		return "", nil
	})
	return err
}

func (s *controlStore) replaceUpstreamBundle(ctx context.Context, tx *sql.Tx, task *upstreamRotation, from, toSecret string) error {
	v, err := s.managedVersion(ctx, tx, task.Source, task.Revision)
	if err != nil {
		return err
	}
	out, err := candidateUpstreamBundle(v.Bundle, *task, from, toSecret)
	if err != nil {
		return err
	}
	encrypted, err := s.encrypt(task.Source + "\n" + string(out))
	if err != nil {
		return err
	}
	if err = tx.QueryRowContext(ctx, `INSERT INTO console_managed_config_versions(source_id,encrypted_bundle)
 VALUES($1,$2) RETURNING revision`, task.Source, encrypted).Scan(&task.Revision); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE console_managed_config_state SET published_revision=$2,draft_revision=NULL,requested=false,failure=''
 WHERE source_id=$1`, task.Source, task.Revision)
	return err
}

func upstreamConflict(detail string) error {
	return fmt.Errorf("%w: %s", errUpstreamConflict, detail)
}

// A credit commit must keep all routing, identity and control bindings intact.
// Compare the parsed documents before accepting the single balance delta.
func creditOnly(before, after []byte, reported float64) bool {
	if reported <= 0 {
		return false
	}
	decode := func(data []byte) (map[string]any, []any) {
		var doc map[string]any
		d := json.NewDecoder(strings.NewReader(string(data)))
		d.UseNumber()
		if d.Decode(&doc) != nil {
			return nil, nil
		}
		base, _ := doc["base"].(map[string]any)
		keys, _ := base["api_keys"].([]any)
		controls, _ := doc["controls"].(map[string]any)
		for _, field := range []string{"rules", "temporary_channels"} {
			if entries, ok := controls[field].([]any); ok && len(entries) == 0 {
				delete(controls, field)
			}
		}
		return doc, keys
	}
	left, old := decode(before)
	right, next := decode(after)
	if len(old) == 0 || len(old) != len(next) {
		return false
	}
	changed := false
	for i, item := range next {
		if reflect.DeepEqual(old[i], item) {
			continue
		}
		if changed {
			return false
		}
		a, _ := old[i].(map[string]any)
		b, _ := item.(map[string]any)
		p, _ := a["preferences"].(map[string]any)
		q, _ := b["preferences"].(map[string]any)
		value, ok := q["credits"].(json.Number)
		balance, err := value.Float64()
		if !ok || err != nil || balance != reported {
			return false
		}
		if prior, exists := p["credits"]; exists {
			num, ok := prior.(json.Number)
			prev, err := num.Float64()
			if !ok || err != nil || balance <= prev {
				return false
			}
			delete(p, "credits")
		}
		delete(q, "credits")
		if len(p) == 0 {
			delete(a, "preferences")
		}
		if len(q) == 0 {
			delete(b, "preferences")
		}
		changed = true
	}
	return changed && reflect.DeepEqual(left, right)
}

func candidateUpstreamBundle(raw []byte, task upstreamRotation, from, toSecret string) (json.RawMessage, error) {
	out, count, err := visitUpstreamSecrets(raw, &task, func(key string) (string, error) {
		if tokenHash(key) == from {
			return toSecret, nil
		}
		return "", nil
	})
	if err != nil || count < len(task.Providers) {
		return nil, errUpstreamConflict
	}
	if err = checkManagedBundle(out); err != nil {
		return nil, err
	}
	return out, nil
}

// This projection is also read by spend attribution and background discovery.
// It cannot keep the old key until someone next opens channel settings.
func (s *controlStore) replaceUpstreamInventory(ctx context.Context, tx *sql.Tx, j upstreamRotation, from, to string) error {
	names := make([]string, 0, len(j.Providers))
	for name := range j.Providers {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		var raw []byte
		var site string
		err := tx.QueryRowContext(ctx, `SELECT site,key_hashes FROM console_configured_channels
            WHERE source_id=$1 AND provider=$2 AND active FOR UPDATE`, j.Source, name).Scan(&site, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		var keys []string
		if site != j.Site || json.Unmarshal(raw, &keys) != nil || slices.Contains(keys, to) {
			return errUpstreamConflict
		}
		index := slices.Index(keys, from)
		if index < 0 {
			return errUpstreamConflict
		}
		keys[index] = to
		slices.Sort(keys)
		data, _ := json.Marshal(keys)
		fingerprint := tokenHash(j.Target + "\n" + name + "\n" + site + "\n" + string(data))
		if _, err = tx.ExecContext(ctx, `UPDATE console_configured_channels SET key_hashes=$3,fingerprint=$4,checked_at=$5 WHERE source_id=$1 AND provider=$2`, j.Source, name, data, fingerprint, time.Now().Unix()); err != nil {
			return err
		}
	}
	return nil
}
