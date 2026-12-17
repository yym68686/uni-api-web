package main

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Bindings are provisioned independently of both HTTP clients. In particular,
// the channel cannot register itself against another caller or change the URL.
type credentialBinding struct {
	IntervalDays int    `json:"rotation_days,omitempty"`
	Workload     string `json:"workload,omitempty"`
	Label        string `json:"label,omitempty"`
	Channel      string `json:"channel_id"`
	Caller       string `json:"caller_id"`
	Split        bool   `json:"split_control,omitempty"`
}

type rotationJob struct {
	ID         string             `json:"operation_id"`
	Channel    string             `json:"channel_id"`
	Caller     string             `json:"caller_id"`
	Old        string             `json:"old_id"`
	New        string             `json:"credential_id,omitempty"`
	State      string             `json:"state"`
	Reason     string             `json:"reason,omitempty"`
	Generation int64              `json:"generation"`
	Revision   int64              `json:"applied_revision"`
	Policy     int64              `json:"policy_revision"`
	Catalog    string             `json:"catalog_digest,omitempty"`
	Gateways   []string           `json:"gateways"`
	Workers    []string           `json:"workers"`
	Consumers  []string           `json:"consumers,omitempty"`
	NoRollback bool               `json:"no_rollback,omitempty"`
	Usage      credentialActivity `json:"usage"`
	LastLegacy credentialActivity `json:"old_usage"`
	Switched   time.Time          `json:"switched_at,omitempty"`
	Updated    time.Time          `json:"updated_at"`
}

type rotationMessage struct {
	ActiveID   string `json:"active_id,omitempty"`
	ActiveGen  int64  `json:"active_generation,omitempty"`
	SentAt     int64  `json:"sent_at,omitempty"`
	Action     string `json:"action"`
	ID         string `json:"operation_id"`
	Channel    string `json:"channel_id"`
	Worker     string `json:"worker,omitempty"`
	Stage      string `json:"stage,omitempty"`
	Version    string `json:"credential_id,omitempty"`
	Generation int64  `json:"generation,omitempty"`
	Proof      string `json:"verifier,omitempty"`
	Catalog    string `json:"catalog_digest,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Expected   int64  `json:"expected_revision,omitempty"`
}

func credentialBindings() []credentialBinding {
	var binds []credentialBinding
	if json.Unmarshal([]byte(os.Getenv("ROTATION_BINDINGS")), &binds) != nil {
		return nil
	}
	channels := map[string]bool{}
	for _, v := range binds {
		if v.IntervalDays < 0 || v.IntervalDays > 3650 || (len(binds) > 1 && v.Workload == "") || v.Channel == "" || !strings.HasPrefix(v.Caller, "key-") || !isCredentialHash(strings.TrimPrefix(v.Caller, "key-")) || channels[v.Channel] {
			return nil
		}
		channels[v.Channel] = true
	}
	return binds
}

func rotationBinding(channel string) (credentialBinding, bool) {
	for _, v := range credentialBindings() {
		if channel == v.Channel {
			return v, true
		}
	}
	return credentialBinding{}, false
}

func expectedMembers(name string) int {
	n, _ := strconv.Atoi(os.Getenv(name))
	if n <= 0 || n > 256 {
		return 0
	}
	return n
}

func roster(reports []gatewayReceipt) []string {
	var boots []string
	for _, r := range reports {
		boots = append(boots, r.Boot)
	}
	slices.Sort(boots)
	return boots
}

func (j rotationJob) allApplied(reports []gatewayReceipt, p credentialPolicy, require, deny string) bool {
	if len(reports) == 0 || len(reports) != expectedMembers("ROTATION_GATEWAY_REPLICAS") || !slices.Equal(roster(reports), j.Gateways) {
		return false
	}
	for _, r := range reports {
		if r.Applied != j.Revision || r.Revision != p.Revision || !slices.Contains(r.Accepted, require) || slices.Contains(r.Accepted, deny) {
			return false
		}
	}
	return true
}

var errRotationConflict = errors.New("rotation precondition changed")
var errRotationNotReady = errors.New("rotation not ready")

func (s *Service) credentialAdmin(w http.ResponseWriter, r *http.Request) {
	actor := "operator"
	source := r.PathValue("id")
	if strings.HasPrefix(r.URL.Path, "/v1/credential-operator/") {
		if !rotationOperator(r) {
			http.Error(w, "unauthorized", 401)
			return
		}
	} else {
		if s.control == nil {
			http.Error(w, "unavailable", 503)
			return
		}
		user, err := s.controlUser(r)
		if err != nil {
			http.Error(w, "unauthorized", 401)
			return
		}
		actor = "console:" + user
	}
	if s.control == nil || source == "" || source != os.Getenv("ROTATION_SOURCE_ID") {
		http.Error(w, "rotation not configured", 404)
		return
	}
	if r.Method == http.MethodGet {
		result, err := s.control.rotationStatus(r.Context(), source)
		if err != nil {
			http.Error(w, "status unavailable", 503)
			return
		}
		writeJSON(w, 200, result)
		return
	}
	var msg rotationMessage
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&msg) != nil || dec.Decode(&struct{}{}) != io.EOF || msg.ID == "" || len(msg.ID) > 100 || msg.Worker != "" || msg.Action == "poll" {
		http.Error(w, "invalid action", 400)
		return
	}
	if msg.Action == "verify_roles" {
		src, err := s.control.source(r.Context(), source)
		if err != nil || src.Base != os.Getenv("ROTATION_GATEWAY_BASE") || len(os.Getenv("UNI_API_MANAGEMENT_TOKEN")) < 32 || len(os.Getenv("UNI_API_CONFIG_ACCESS_TOKEN")) < 32 {
			rotationError(w, errRotationNotReady)
			return
		}
		src.Key, src.ConfigKey = os.Getenv("UNI_API_MANAGEMENT_TOKEN"), os.Getenv("UNI_API_CONFIG_ACCESS_TOKEN")
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		body, _, observeErr := fetchSource(ctx, src, "/v1/api-keys", nil)
		_, configErr := configuredProviders(ctx, src)
		writeJSON(w, 200, map[string]bool{"management": observeErr == nil && body["can_inspect_all"] == true, "configuration": configErr == nil})
		return
	}
	result, err := s.control.advanceRotation(r.Context(), source, msg, actor)
	if err != nil {
		rotationError(w, err)
		return
	}
	writeJSON(w, 202, result)
}

func rotationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errRotationConflict):
		http.Error(w, "rotation precondition changed", 409)
	case errors.Is(err, errRotationNotReady):
		http.Error(w, "required rotation evidence unavailable", 412)
	default:
		http.Error(w, "rotation temporarily unavailable", 503)
	}
}

// The control plane signs the reply against the unique request nonce. Neither
// the secret nor a client-provided serving URL is accepted in the messages.
func (s *Service) credentialWorker(w http.ResponseWriter, r *http.Request) {
	source := r.PathValue("id")
	key := os.Getenv("ROTATION_LINK_KEY")
	nonce := r.Header.Get("X-Rotation-Nonce")
	stamp := r.Header.Get("X-Rotation-Time")
	at, _ := strconv.ParseInt(stamp, 10, 64)
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
	var msg rotationMessage
	if json.Unmarshal(raw, &msg) != nil || msg.Action != "poll" || msg.Worker == "" || len(msg.Worker) > 200 {
		http.Error(w, "invalid receipt", 400)
		return
	}
	bound, ok := rotationBinding(msg.Channel)
	if !ok || len(key) < 32 || bound.Workload == "" && len(credentialBindings()) > 1 {
		http.Error(w, "unbound consumer", 403)
		return
	}
	if bound.Workload != "" {
		key = rotationMAC(key, "workload", source, bound.Workload)
	}
	if s.control == nil || err != nil || source == "" || source != os.Getenv("ROTATION_SOURCE_ID") || len(key) < 32 || !isCredentialHash(nonce) || at < time.Now().Unix()-60 || at > time.Now().Unix()+60 ||
		!hmac.Equal([]byte(rotationMAC(key, "poll", source, nonce, stamp, string(raw))), []byte(r.Header.Get("X-Rotation-Signature"))) {
		http.Error(w, "unauthorized", 401)
		return
	}
	if err = s.control.observeConsumer(r.Context(), source, msg); err != nil {
		rotationError(w, err)
		return
	}
	result, err := s.control.advanceRotation(r.Context(), source, msg, "consumer")
	if err != nil {
		rotationError(w, err)
		return
	}
	data, _ := json.Marshal(result)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Rotation-Signature", rotationMAC(key, "reply", source, nonce, stamp, string(data)))
	_, _ = w.Write(data)
}

func (s *controlStore) rotationStatus(ctx context.Context, source string) (any, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	p, err := readCredentialPolicy(ctx, tx, source, false)
	if err != nil {
		return nil, err
	}
	reports, err := gatewayReports(ctx, tx, source)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT r.receipt, first_revoke.receipt->'old_usage'
 FROM (SELECT * FROM console_credential_rotations WHERE source_id=$1 ORDER BY updated_at DESC LIMIT 100) r
 LEFT JOIN LATERAL (
   SELECT origin.receipt
   FROM console_credential_rotations origin
   JOIN console_credential_events e ON e.source_id=origin.source_id AND e.operation_id=origin.operation_id AND e.state='revoking'
   WHERE origin.source_id=r.source_id AND origin.caller_id=r.caller_id
     AND origin.receipt->>'old_id'=r.caller_id
     AND origin.receipt->'policy_revision'=r.receipt->'policy_revision'
     AND origin.receipt->'gateways'=r.receipt->'gateways'
     AND origin.receipt->>'state'='completed'
   ORDER BY e.seq LIMIT 1
 ) first_revoke ON r.receipt->>'state'='completed' AND r.receipt->>'old_id'=r.caller_id
 ORDER BY r.updated_at DESC`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []rotationJob{}
	for rows.Next() {
		var raw, shared []byte
		var job rotationJob
		if err = rows.Scan(&raw, &shared); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &job); err != nil {
			return nil, err
		}
		// Before atomic cohort revocation, only the first revoking member
		// persisted the gateway totals that triggered the shared retirement.
		// Project that original evidence without rewriting the audit trail.
		if len(shared) > 0 {
			if err = json.Unmarshal(shared, &job.LastLegacy); err != nil {
				return nil, err
			}
		}
		jobs = append(jobs, job)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	var revision int64
	if err = tx.QueryRowContext(ctx, `SELECT published_revision FROM console_managed_config_state WHERE source_id=$1`, source).Scan(&revision); err != nil {
		return nil, err
	}
	workers, err := consumerReports(ctx, tx, source)
	if err != nil {
		return nil, err
	}
	src, err := s.sourceFrom(ctx, tx, source)
	if err != nil {
		return nil, err
	}
	return map[string]any{"consumers": workers, "expected_consumers": expectedMembers("ROTATION_CONSUMER_REPLICAS"), "management_caller_id": src.managementID, "config_admin_id": src.configAdminID, "jobs": jobs, "bindings": credentialBindings(), "policy_revision": p.Revision, "applied_revision": revision, "gateways": reports,
		"expected_gateways": expectedMembers("ROTATION_GATEWAY_REPLICAS"), "strict_roles": os.Getenv("ROTATION_STRICT_ROLES") == "true"}, tx.Commit()
}

func (s *controlStore) advanceRotation(ctx context.Context, source string, m rotationMessage, actor string) (rotationJob, error) {
	var j rotationJob
	b, ok := rotationBinding(m.Channel)
	if !ok {
		return j, errRotationConflict
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return j, err
	}
	defer tx.Rollback()
	var base string
	var rev int64
	err = tx.QueryRowContext(ctx, `SELECT s.base,c.published_revision FROM console_sources s JOIN console_managed_config_state c ON c.source_id=s.id WHERE s.id=$1 AND s.enabled FOR UPDATE OF s`, source).Scan(&base, &rev)
	if err != nil {
		return j, err
	}
	if base != os.Getenv("ROTATION_GATEWAY_BASE") || rev < 1 {
		return j, errRotationConflict
	}
	var raw []byte
	if m.Action == "poll" {
		err = tx.QueryRowContext(ctx, `SELECT receipt FROM console_credential_rotations WHERE source_id=$1 AND channel_id=$2 AND NOT finished FOR UPDATE`, source, b.Channel).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) && m.ID != "" {
			// The last acknowledgement can have been submitted by another
			// process. Echo the durable terminal result for this exact task.
			err = tx.QueryRowContext(ctx, `SELECT receipt FROM console_credential_rotations WHERE source_id=$1 AND channel_id=$2 AND operation_id=$3 AND finished`, source, b.Channel, m.ID).Scan(&raw)
			if err == nil {
				if json.Unmarshal(raw, &j) != nil || j.Caller != b.Caller {
					return j, errRotationConflict
				}
				return j, nil
			}
		}
		if errors.Is(err, sql.ErrNoRows) {
			// Interval policies are opt-in. The first split always requires
			// explicit authorization. Cancellation suspends the schedule.
			if b.IntervalDays == 0 || os.Getenv("ROTATION_STRICT_ROLES") != "true" {
				return j, nil
			}
			var previous rotationJob
			var stamp time.Time
			err = tx.QueryRowContext(ctx, `SELECT receipt,updated_at FROM console_credential_rotations WHERE source_id=$1 AND channel_id=$2 ORDER BY updated_at DESC LIMIT 1`, source, b.Channel).Scan(&raw, &stamp)
			if errors.Is(err, sql.ErrNoRows) {
				return j, nil
			}
			if err != nil {
				return j, err
			}
			if json.Unmarshal(raw, &previous) != nil || previous.State != "completed" || previous.Caller != b.Caller || previous.New != m.ActiveID || time.Now().Before(stamp.AddDate(0, 0, b.IntervalDays)) {
				return j, nil
			}
			m.Action = "start"
			m.Expected = rev
			m.ID = tokenHash("periodic\x00" + source + "\x00" + previous.ID)
			actor = "schedule"
			err = sql.ErrNoRows
		}
	} else {
		err = tx.QueryRowContext(ctx, `SELECT receipt FROM console_credential_rotations WHERE source_id=$1 AND operation_id=$2 FOR UPDATE`, source, m.ID).Scan(&raw)
	}
	if err == nil {
		if json.Unmarshal(raw, &j) != nil || j.Channel != m.Channel || j.Caller != b.Caller {
			return j, errRotationConflict
		}
		if m.Action == "start" && m.Expected != j.Revision {
			return j, errRotationConflict
		}
		if m.Action == "start" || m.Action == "poll" && m.ID != j.ID {
			return j, nil
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return j, err
	} else if m.Action != "start" {
		return j, errRotationConflict
	}
	p, err := readCredentialPolicy(ctx, tx, source, true)
	if err != nil {
		return j, err
	}
	reports, err := gatewayReports(ctx, tx, source)
	if err != nil {
		return j, err
	}
	prior := p.Revision
	before := j.State
	switch m.Action {
	case "start":
		if m.Expected != rev || expectedMembers("ROTATION_CONSUMER_REPLICAS") == 0 || os.Getenv("ROTATION_STRICT_ROLES") != "true" {
			return j, errRotationNotReady
		}
		var busy bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM console_credential_rotations WHERE source_id=$1 AND NOT finished)`, source).Scan(&busy); err != nil {
			return j, err
		}
		if busy {
			return j, errRotationConflict
		}
		j = rotationJob{ID: m.ID, Channel: b.Channel, Caller: b.Caller, State: "preparing", Old: p.active(b.Caller, b.Channel), Gateways: roster(reports), Revision: rev, Policy: p.Revision, NoRollback: b.Split && p.active(b.Caller, b.Channel) == b.Caller}
		if j.Old == "" || !j.allApplied(reports, p, j.Old, "") {
			return j, errRotationNotReady
		}
		for _, r := range reports {
			if slices.Contains(r.Elevated, b.Caller) && j.Old == b.Caller && (!b.Split || (r.Management != b.Caller && r.ConfigAdmin != b.Caller)) {
				return j, errRotationNotReady
			}
		}
		if err = j.checkConsumers(ctx, tx, source, j.Old, 0, true); err != nil {
			return j, err
		}
		if j.Old == j.Caller {
			if err = addSharedBindings(ctx, tx, source, &j, actor); err != nil {
				return j, err
			}
		}
	case "poll":
		// Another member of the shared group can publish the last revocation.
		if j.State == "draining" && slices.Contains(p.Retired, j.Old) {
			j.State = "revoking"
			j.Reason = ""
			break
		}
		if !slices.Contains(j.Workers, m.Worker) {
			j.Reason = "instance_changed"
		} else if j.Revision != rev {
			j.Reason = "configuration_changed"
		} else if err = j.consume(ctx, tx, source, m, &p, reports); err != nil {
			return j, err
		}
	case "cancel":
		if j.State != "preparing" && j.State != "publishing" && j.State != "validating" {
			return j, errRotationConflict
		}
		if err = transitionCohort(ctx, tx, source, &j, &p, reports, "discarding", actor); err != nil {
			return j, err
		}
	case "rollback":
		if j.NoRollback || j.State != "draining" || !j.allApplied(reports, p, j.Old, "") {
			return j, errRotationConflict
		}
		j.State = "rolling_back"
		j.Consumers = nil
	case "revalidate":
		if j.State == "completed" || j.State == "cancelled" || j.State == "rolled_back" {
			return j, errRotationConflict
		}
		if m.Expected != rev || len(reports) == 0 || len(reports) != expectedMembers("ROTATION_GATEWAY_REPLICAS") {
			return j, errRotationNotReady
		}
		if err = j.checkConsumers(ctx, tx, source, "", 0, true); err != nil {
			return j, err
		}
		for _, r := range reports {
			if r.Applied != rev || r.Revision != p.Revision {
				return j, errRotationNotReady
			}
		}
		j.Revision = rev
		j.Gateways = roster(reports)
		j.Reason = ""
		j.Consumers = nil
	case "emergency_revoke":
		if j.State != "draining" || !j.allApplied(reports, p, j.New, "") {
			return j, errRotationConflict
		}
		ready, checkErr := retireWithPeers(ctx, tx, source, &j, &p, reports, 0, actor)
		if checkErr != nil {
			return j, checkErr
		}
		if !ready {
			return j, errRotationConflict
		}
		j.NoRollback = true
	default:
		return j, errRotationConflict
	}
	if prior != p.Revision {
		policy, _ := json.Marshal(p)
		if _, err = tx.ExecContext(ctx, `INSERT INTO console_credential_policies(source_id,target,policy) VALUES($1,$2,$3)
 ON CONFLICT(source_id) DO UPDATE SET policy=excluded.policy,updated_at=now()`, source, base, string(policy)); err != nil {
			return j, err
		}
	}
	j.Policy = p.Revision
	doc, _ := json.Marshal(j)
	if before == j.State && m.Action == "poll" {
		var prev rotationJob
		if json.Unmarshal(raw, &prev) == nil {
			original, _ := json.Marshal(prev)
			if string(doc) == string(original) {
				return j, nil
			}
		}
	}
	if err = saveRotation(ctx, tx, source, &j, actor, before != j.State || m.Action != "poll"); err != nil {
		return j, err
	}
	return j, tx.Commit()
}

// Each poll contains the last durable local receipt, never a request to
// advance to an arbitrary phase. A lost HTTP reply is safe to repeat.
func (j *rotationJob) consume(ctx context.Context, tx *sql.Tx, source string, m rotationMessage, p *credentialPolicy, reports []gatewayReceipt) error {
	if m.ID != j.ID || m.Channel != j.Channel {
		return errRotationConflict
	}
	if m.Reason != "" {
		switch m.Reason {
		case "credential_mismatch", "target_changed", "catalog_unavailable", "catalog_changed", "generation_changed", "receipt_unavailable", "validation_failed", "usage_failed", "instance_changed":
			j.Reason = m.Reason
		default:
			j.Reason = "consumer_unavailable"
		}
		return nil
	}
	j.Reason = ""
	switch j.State {
	case "preparing":
		if m.Stage != "prepared" {
			return nil
		}
		if !j.allApplied(reports, *p, j.Old, "") {
			j.Reason = "gateway_not_ready"
			return nil
		}
		if m.Generation < 1 || !p.addVersion(credentialVersion{Binding: j.Channel, Caller: j.Caller, ID: m.Version, Verifier: m.Proof}) {
			return errRotationConflict
		}
		j.New = m.Version
		j.Generation = m.Generation
		j.State = "publishing"
	case "publishing":
		if j.allApplied(reports, *p, j.New, "") && j.allApplied(reports, *p, j.Old, "") {
			j.State = "validating"
		} else {
			j.Reason = "gateway_not_ready"
		}
	case "validating":
		if m.Stage != "validated" {
			return nil
		}
		if m.Version != j.New || m.Generation != j.Generation || !isCredentialHash(m.Catalog) {
			return errRotationConflict
		}
		if !j.allApplied(reports, *p, j.New, "") || !j.allApplied(reports, *p, j.Old, "") {
			j.Reason = "gateway_not_ready"
			return nil
		}
		j.Catalog = m.Catalog
		return transitionCohort(ctx, tx, source, j, p, reports, "switching", "consumer")
	case "switching":
		if m.Stage == "committed" && m.Version == j.New && m.Catalog == j.Catalog && m.Generation == j.Generation+1 {
			j.State = "draining"
			j.Switched = time.Now().UTC()
		}
	case "draining", "rollback_draining":
		current, old := j.New, j.Old
		gen := j.Generation + 1
		if j.State == "rollback_draining" {
			current, old = j.Old, j.New
			gen++
		}
		if m.Stage != "drained" || m.Version != current || m.Generation != gen {
			return nil
		}
		if !j.allApplied(reports, *p, current, "") || !j.allApplied(reports, *p, old, "") {
			j.Reason = "gateway_not_ready"
			return nil
		}
		if err := j.checkConsumers(ctx, tx, source, current, gen, false); err != nil {
			if !errors.Is(err, errRotationNotReady) {
				return err
			}
			j.Reason = "consumer_not_ready"
			return nil
		}
		if !slices.Contains(j.Consumers, m.Worker) {
			j.Consumers = append(j.Consumers, m.Worker)
		}
		if len(j.Consumers) != expectedMembers("ROTATION_CONSUMER_REPLICAS") {
			j.Reason = "consumer_not_ready"
			return nil
		}
		window, _ := time.ParseDuration(os.Getenv("ROTATION_QUIET_WINDOW"))
		if window < 30*time.Second {
			window = 2 * time.Minute
		}
		j.Usage = versionTotals(reports, current)
		j.LastLegacy = versionTotals(reports, old)
		if j.Usage.Rejected > 0 || j.Usage.Failed > 0 && j.Usage.Completed == 0 {
			j.Reason = "usage_failed"
			return nil
		}
		if !quietVersion(reports, old, j.Switched, window) {
			j.Reason = "waiting_for_drain"
			return nil
		}
		if j.State == "rollback_draining" {
			if !p.retire(j.Caller, old) {
				return errRotationConflict
			}
			j.State = "rollback_revoking"
			return nil
		}
		ok, err := retireWithPeers(ctx, tx, source, j, p, reports, window, "consumer")
		if err != nil {
			return err
		}
		if !ok {
			j.Reason = "waiting_for_peers"
		}
	case "rolling_back":
		if m.Stage == "rolled_back" && m.Version == j.Old && m.Generation == j.Generation+2 {
			j.State = "rollback_draining"
			j.Switched = time.Now().UTC()
		}
	case "revoking", "discarding", "rollback_revoking":
		current, old := j.New, j.Old
		if j.State != "revoking" {
			current, old = j.Old, j.New
		}
		if !j.allApplied(reports, *p, current, old) {
			j.Reason = "revocation_pending"
			return nil
		}
		switch j.State {
		case "revoking":
			j.State = "cleanup"
		case "rollback_revoking":
			j.State = "rollback_cleanup"
		default:
			j.State = "discard_cleanup"
		}
	case "cleanup", "rollback_cleanup", "discard_cleanup":
		if m.Stage != "cleaned" {
			return nil
		}
		if j.State == "cleanup" && m.Version == j.New {
			j.State = "completed"
		} else if j.State == "rollback_cleanup" && m.Version == j.Old {
			j.State = "rolled_back"
		} else if j.State == "discard_cleanup" && m.Version == j.Old {
			j.State = "cancelled"
		}
	}
	return nil
}

// A legacy key may have several independent consumers. Enrol the full set in
// one source-locked transaction. Each workload generates its own successor.
func addSharedBindings(ctx context.Context, tx *sql.Tx, source string, root *rotationJob, actor string) error {
	for _, b := range credentialBindings() {
		if b.Caller != root.Caller || b.Channel == root.Channel {
			continue
		}
		if !b.Split || b.Workload == "" {
			return errRotationConflict
		}
		root.NoRollback = true
		peer := *root
		peer.ID = tokenHash(source + "\x00" + root.ID + "\x00" + b.Channel)
		peer.Channel = b.Channel
		if err := peer.checkConsumers(ctx, tx, source, peer.Old, 0, true); err != nil {
			return err
		}
		peer.Updated = time.Now().UTC()
		raw, _ := json.Marshal(peer)
		if _, err := tx.ExecContext(ctx, `INSERT INTO console_credential_rotations(source_id,operation_id,channel_id,caller_id,receipt) VALUES($1,$2,$3,$4,$5)`, source, peer.ID, peer.Channel, peer.Caller, string(raw)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO console_credential_events(source_id,operation_id,state,actor) VALUES($1,$2,$3,$4)`, source, peer.ID, peer.State, actor); err != nil {
			return err
		}
	}
	return nil
}

// The gateway observes one legacy credential. Save the same final sample
// and policy revision for every binding under the existing source lock.
func retireWithPeers(ctx context.Context, tx *sql.Tx, source string, j *rotationJob, p *credentialPolicy, reports []gatewayReceipt, window time.Duration, actor string) (bool, error) {
	members := []*rotationJob{j}
	if j.Old == j.Caller {
		for _, b := range credentialBindings() {
			if b.Caller != j.Caller || b.Channel == j.Channel {
				continue
			}
			var peer rotationJob
			var raw []byte
			err := tx.QueryRowContext(ctx, `SELECT receipt FROM console_credential_rotations WHERE source_id=$1 AND channel_id=$2 AND NOT finished`, source, b.Channel).Scan(&raw)
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			if err = json.Unmarshal(raw, &peer); err != nil {
				return false, err
			}
			if err = peer.checkConsumers(ctx, tx, source, peer.New, peer.Generation+1, false); err != nil {
				if errors.Is(err, errRotationNotReady) {
					return false, nil
				}
				return false, err
			}
			usage := versionTotals(reports, peer.New)
			if usage.Rejected > 0 || usage.Failed > 0 && usage.Completed == 0 {
				return false, nil
			}
			if peer.State != "draining" || peer.Old != j.Old || peer.Caller != j.Caller || peer.New == "" ||
				len(peer.Consumers) != expectedMembers("ROTATION_CONSUMER_REPLICAS") || !peer.allApplied(reports, *p, peer.New, "") ||
				time.Since(peer.Switched) < window || peer.Reason != "" && peer.Reason != "waiting_for_peers" && peer.Reason != "waiting_for_drain" {
				return false, nil
			}
			members = append(members, &peer)
		}
	}
	if !p.retire(j.Caller, j.Old) {
		return false, errRotationConflict
	}
	legacy := versionTotals(reports, j.Old)
	for _, member := range members {
		member.LastLegacy = legacy
		member.Usage = versionTotals(reports, member.New)
		member.Policy = p.Revision
		member.State, member.Reason = "revoking", ""
		if member != j {
			if err := saveRotation(ctx, tx, source, member, actor, true); err != nil {
				return false, err
			}
		}
	}
	return true, nil
}

func saveRotation(ctx context.Context, tx *sql.Tx, source string, j *rotationJob, actor string, event bool) error {
	j.Updated = time.Now().UTC()
	doc, _ := json.Marshal(j)
	done := j.State == "completed" || j.State == "cancelled" || j.State == "rolled_back"
	if _, err := tx.ExecContext(ctx, `INSERT INTO console_credential_rotations(source_id,operation_id,channel_id,caller_id,receipt,finished)
 VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(source_id,operation_id) DO UPDATE SET receipt=excluded.receipt,finished=excluded.finished,updated_at=now() WHERE console_credential_rotations.channel_id=excluded.channel_id AND NOT console_credential_rotations.finished`, source, j.ID, j.Channel, j.Caller, string(doc), done); err != nil {
		return err
	}
	if event {
		if _, err := tx.ExecContext(ctx, `INSERT INTO console_credential_events(source_id,operation_id,state,actor) VALUES($1,$2,$3,$4)`, source, j.ID, j.State, actor); err != nil {
			return err
		}
	}

	return nil
}

// Lock ordering starts with the source. A shared legacy identity can only
// enter the switch (or cancellation) as a unit, after each member has warmed
// its own model catalog. Already independent versions advance on their own.
func transitionCohort(ctx context.Context, tx *sql.Tx, source string, j *rotationJob, p *credentialPolicy, reports []gatewayReceipt, next, actor string) error {
	members := []*rotationJob{j}
	if j.Old == j.Caller {
		for _, b := range credentialBindings() {
			if b.Caller != j.Caller || b.Channel == j.Channel {
				continue
			}
			var peer rotationJob
			var data []byte
			err := tx.QueryRowContext(ctx, `SELECT receipt FROM console_credential_rotations WHERE source_id=$1 AND channel_id=$2 AND NOT finished FOR UPDATE`, source, b.Channel).Scan(&data)
			if err != nil {
				return err
			}
			if json.Unmarshal(data, &peer) != nil || peer.Old != j.Old || peer.Caller != j.Caller {
				return errRotationConflict
			}
			members = append(members, &peer)
		}
	}
	for _, m := range members {
		if next == "discarding" {
			if m.State != "preparing" && m.State != "publishing" && m.State != "validating" {
				return errRotationConflict
			}
			if m.New != "" && !p.retire(m.Caller, m.New) {
				return errRotationConflict
			}
			continue
		}
		if m.State != "validating" || m.Catalog == "" || m.Revision != j.Revision || m.Policy != p.Revision ||
			!m.allApplied(reports, *p, m.New, "") || m.Reason != "" && m.Reason != "waiting_for_peers" {
			j.Reason = "waiting_for_peers"
			return nil
		}
		if err := m.checkConsumers(ctx, tx, source, m.Old, m.Generation, false); err != nil {
			if !errors.Is(err, errRotationNotReady) {
				return err
			}
			j.Reason = "consumer_not_ready"
			return nil
		}
	}
	for _, m := range members {
		m.State, m.Reason, m.Policy = next, "", p.Revision
		if m != j {
			if err := saveRotation(ctx, tx, source, m, actor, true); err != nil {
				return err
			}
		}
	}
	return nil
}
