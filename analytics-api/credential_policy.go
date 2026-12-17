package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

type credentialVersion struct {
	Binding  string `json:"binding"`
	Caller   string `json:"caller_id"`
	ID       string `json:"credential_id"`
	Verifier string `json:"verifier"`
}

type credentialPolicy struct {
	Revision int64               `json:"revision"`
	Versions []credentialVersion `json:"versions"`
	Retired  []string            `json:"retired"`
}

type credentialActivity struct {
	Completed int64 `json:"completed"`
	Failed    int64 `json:"failed"`
	Rejected  int64 `json:"rejected"`
	Requests  int64 `json:"requests"`
	Last      int64 `json:"last_used_ms"`
	InFlight  int64 `json:"in_flight"`
}

type gatewayReceipt struct {
	Upstream    *upstreamReport               `json:"upstream,omitempty"`
	Protocol    int                           `json:"protocol"`
	Boot        string                        `json:"boot_id"`
	Instance    string                        `json:"instance_id"`
	Revision    int64                         `json:"revision"`
	Applied     int64                         `json:"applied_revision"`
	Accepted    []string                      `json:"accepted"`
	Elevated    []string                      `json:"elevated"`
	Activity    map[string]credentialActivity `json:"activity"`
	ConfigAdmin string                        `json:"config_admin"`
	Management  string                        `json:"management_caller"`
}

func isCredentialHash(v string) bool {
	if len(v) != 64 || strings.ToLower(v) != v {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}

func (p *credentialPolicy) addVersion(v credentialVersion) bool {
	if !isCredentialHash(v.ID) || !isCredentialHash(v.Verifier) || v.ID == v.Verifier || slices.Contains(p.Retired, v.Verifier) || slices.Contains(p.Retired, v.ID) {
		return false
	}
	n := 0
	if !slices.Contains(p.Retired, v.Caller) {
		n++
	}
	for _, old := range p.Versions {
		if old.ID == v.ID || old.Verifier == v.Verifier {
			return false
		}
		if old.Caller == v.Caller && old.Binding == v.Binding {
			n++
		}
	}
	if n >= 2 {
		return false
	}
	p.Versions = append(p.Versions, v)
	p.Revision++
	return true
}

func (p *credentialPolicy) retire(caller, id string) bool {
	if slices.Contains(p.Retired, id) {
		return false
	}
	if id != caller {
		i := slices.IndexFunc(p.Versions, func(v credentialVersion) bool { return v.ID == id && v.Caller == caller })
		if i < 0 {
			return false
		}
		p.Retired = append(p.Retired, p.Versions[i].Verifier)
		p.Versions = slices.Delete(p.Versions, i, i+1)
	}
	p.Retired = append(p.Retired, id)
	sort.Strings(p.Retired)
	p.Revision++
	return true
}

func (p credentialPolicy) active(caller, channel string) string {
	if !slices.Contains(p.Retired, caller) {
		return caller
	}
	for _, v := range p.Versions {
		if v.Caller == caller && v.Binding == channel {
			return v.ID
		}
	}
	return ""
}

func readCredentialPolicy(ctx context.Context, tx *sql.Tx, source string, lock bool) (credentialPolicy, error) {
	var p credentialPolicy
	p.Versions = []credentialVersion{}
	p.Retired = []string{}
	var raw []byte
	query := `SELECT policy FROM console_credential_policies p JOIN console_sources s ON s.id=p.source_id WHERE p.source_id=$1 AND s.enabled AND s.base=p.target`
	if lock {
		query += " FOR UPDATE OF p"
	}
	err := tx.QueryRowContext(ctx, query, source).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_credential_policies WHERE source_id=$1)`, source).Scan(&exists); err != nil {
			return p, err
		}
		if exists {
			return p, errors.New("credential target changed")
		}
		return p, nil
	}
	if err != nil {
		return p, err
	}
	err = json.Unmarshal(raw, &p)
	return p, err
}

func (s *controlStore) recordGateway(ctx context.Context, src controlSource, encoded string) error {
	if encoded == "" {
		return nil
	}
	if len(encoded) > 65536 {
		return errors.New("invalid report size")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	var r gatewayReceipt
	if err != nil || json.Unmarshal(raw, &r) != nil || r.Protocol != 1 || len(r.Boot) == 0 || len(r.Boot) > 200 || len(r.Instance) > 255 || r.Instance == "" || r.Applied < 0 || r.Revision < 0 {
		return errors.New("invalid receipt")
	}
	for _, id := range r.Accepted {
		if !isCredentialHash(strings.TrimPrefix(id, "key-")) {
			return errors.New("invalid version")
		}
	}
	if r.Upstream != nil && (r.Upstream.Protocol != 1 || r.Upstream.Seq <= 0 || r.Upstream.Generation < 0 || r.Upstream.Draining < 0 || len(r.Upstream.Operation) > 96 || len(r.Upstream.Check) > 64) {
		return errors.New("invalid upstream report")
	}
	material, _ := json.Marshal(r)
	_, err = s.db.ExecContext(ctx, `INSERT INTO console_credential_reports(source_id,boot_id,report) VALUES($1,$2,$3)
 ON CONFLICT (source_id,boot_id) DO UPDATE SET report=excluded.report,seen_at=clock_timestamp()
 WHERE (console_credential_reports.report->>'revision')::bigint <= (excluded.report->>'revision')::bigint
 AND ((excluded.report->'upstream'->>'seq') IS NULL OR coalesce((console_credential_reports.report->'upstream'->>'seq')::bigint,0) < (excluded.report->'upstream'->>'seq')::bigint)
 AND coalesce((console_credential_reports.report->'upstream'->>'generation')::bigint,0) <= coalesce((excluded.report->'upstream'->>'generation')::bigint,0)`, src.ID, r.Boot, string(material))
	return err
}

// These credentials are scoped to one deployment source. Legacy authentication
// is retained only until the sender rollout has been explicitly confirmed.
func runtimeAuthorization(src controlSource, purpose, header, legacy string) bool {
	if src.ID == "" || src.ID != os.Getenv("ROTATION_SOURCE_ID") {
		return managedAuthorized(header, legacy)
	}
	token := os.Getenv(purpose)
	if len(token) >= 32 && managedAuthorized(header, token) {
		return true
	}
	return os.Getenv("ROTATION_STRICT_ROLES") != "true" && managedAuthorized(header, legacy)
}

func rotationOperator(r *http.Request) bool {
	expected := os.Getenv("ROTATION_OPERATOR_TOKEN")
	return len(expected) >= 32 && hmac.Equal([]byte(expected), []byte(r.Header.Get("X-Rotation-Operator")))
}

func rotationMAC(key string, fields ...string) string {
	h := hmac.New(sha256.New, []byte(key))
	for _, part := range fields {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func gatewayReports(ctx context.Context, tx *sql.Tx, source string) ([]gatewayReceipt, error) {
	rows, err := tx.QueryContext(ctx, `SELECT report FROM console_credential_reports WHERE source_id=$1 AND seen_at>clock_timestamp()-interval '25 seconds' ORDER BY boot_id`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var reports []gatewayReceipt
	for rows.Next() {
		var raw []byte
		var r gatewayReceipt
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		reports = append(reports, r)
	}
	return reports, rows.Err()
}

func quietVersion(reports []gatewayReceipt, id string, since time.Time, window time.Duration) bool {
	if len(reports) == 0 || time.Since(since) < window {
		return false
	}
	for _, r := range reports {
		v, present := r.Activity[id]
		if !present || v.InFlight != 0 || time.Since(time.UnixMilli(v.Last)) < window {
			return false
		}
	}
	return true
}

// A dedicated console identity can replace the source key without losing the
// binding of retained snapshots to the original source and URL.
func applyControlIdentity(src *controlSource) error {
	if src.ID == "" || src.ID != os.Getenv("ROTATION_SOURCE_ID") || os.Getenv("ROTATION_STRICT_ROLES") != "true" {
		return nil
	}
	if src.Base != os.Getenv("ROTATION_GATEWAY_BASE") {
		return errors.New("gateway origin changed")
	}
	seen := map[string]bool{src.Key: true, src.ConfigKey: true}
	for _, k := range []string{"UNI_API_MANAGEMENT_TOKEN", "UNI_API_CONTROL_RESTORE_TOKEN", "FACTS_INGEST_TOKEN", "UNI_API_RUNTIME_CONFIG_TOKEN", "ROTATION_LINK_KEY", "ROTATION_OPERATOR_TOKEN", "UNI_API_CONFIG_ACCESS_TOKEN"} {
		secret := os.Getenv(k)
		if len(secret) < 32 || seen[secret] {
			return errors.New("missing or reused service credential")
		}
		seen[secret] = true
	}
	src.boundTarget = controlTarget(*src)
	src.Key = os.Getenv("UNI_API_MANAGEMENT_TOKEN")
	src.ConfigKey = os.Getenv("UNI_API_CONFIG_ACCESS_TOKEN")
	src.HasConfigKey = true
	src.configKeyError = nil
	return nil
}
func versionTotals(reports []gatewayReceipt, id string) credentialActivity {
	var total credentialActivity
	for _, r := range reports {
		v := r.Activity[id]
		total.Requests += v.Requests
		total.InFlight += v.InFlight
		total.Last = max(total.Last, v.Last)
		total.Completed += v.Completed
		total.Failed += v.Failed
		total.Rejected += v.Rejected
	}
	return total
}
