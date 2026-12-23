package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type retainedRule struct {
	KeyID    string   `json:"api_key_id"`
	Model    string   `json:"model"`
	Order    []string `json:"order"`
	Disabled []string `json:"disabled"`
}
type retainedChannel struct {
	Definition json.RawMessage `json:"definition,omitempty"`
	Provider   string          `json:"provider"`
	KeyID      string          `json:"api_key_id"`
	Base       string          `json:"base_url"`
	Key        string          `json:"api_key"`
	Models     []string        `json:"models"`
}
type retainedSnapshot struct {
	Routing  json.RawMessage            `json:"routing,omitempty"`
	Settings map[string]json.RawMessage `json:"channel_settings,omitempty"`
	Version  int                        `json:"version"`
	Rules    []retainedRule             `json:"rules"`
	Channels []retainedChannel          `json:"temporary_channels"`
}
type retainedLive struct {
	RoutingDigest     string            `json:"routing_digest"`
	Bootstrap         *bootstrapReceipt `json:"bootstrap_restore,omitempty"`
	DefinitionsDigest string            `json:"channel_definitions_digest"`
	CustomDefinitions bool              `json:"channel_definitions"`
	SettingsSupported bool              `json:"channel_settings"`
	SettingsDigest    string            `json:"channel_settings_digest"`
	Instance          string            `json:"instance_id"`
	Revision          string            `json:"revision"`
	Atomic            bool              `json:"temporary_channel_restore"`
	Rules             []retainedRule    `json:"rules"`
	Channels          []retainedChannel `json:"temporary_channels"`
}
type bootstrapReceipt struct {
	SnapshotID      string `json:"snapshot_id"`
	AppliedRevision string `json:"applied_revision"`
	Unchanged       bool   `json:"unchanged"`
}
type retainedRecord struct {
	Enabled                                                           bool
	Encrypted, Target, Instance, Revision, Restoring, RestoreRevision string
}

// One session lock per source serializes UI writes and recovery across replicas.
// Model-serving traffic never uses this lock or this PostgreSQL connection.
var errControlsBusy = errors.New("source control lock held")
var errControlWaitTimeout = errors.New("渠道配置仍在同步，等待超时；未提交渠道配置")
var errControlLockUnavailable = errors.New("无法取得渠道配置锁；未提交渠道配置")

func controlLockID(source string) int64 {
	sum := sha256.Sum256([]byte("console-controls:" + source))
	return int64(binary.BigEndian.Uint64(sum[:8]))
}

func (s *controlStore) lockControls(ctx context.Context, source string) (func(), error) {
	c, e := s.controlLocks.Conn(ctx)
	if e != nil {
		return nil, e
	}
	id := controlLockID(source)
	var ok bool
	if e = c.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, id).Scan(&ok); e != nil {
		// A canceled query may have acquired the session lock before its
		// response was lost. Discard that session instead of pooling it.
		_ = c.Raw(func(any) error { return driver.ErrBadConn })
		c.Close()
		return nil, e
	}
	if !ok {
		c.Close()
		return nil, errControlsBusy
	}
	return func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := c.ExecContext(cleanup, `SELECT pg_advisory_unlock($1)`, id)
		if err != nil {
			_ = c.Raw(func(any) error { return driver.ErrBadConn })
		}
		c.Close()
	}, nil
}

// Wait only before any write, then reconcile and recheck the caller's revision.
// Release the pool connection between attempts so competing writers can
// acquire locks for other sources while this source is occupied.
func (s *controlStore) waitControls(ctx context.Context, source string) (func(), error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		unlock, err := s.lockControls(ctx, source)
		if ctx.Err() != nil {
			if unlock != nil {
				unlock()
			}
			return nil, ctx.Err()
		}
		if !errors.Is(err, errControlsBusy) {
			return unlock, err
		}
		if !waitStartup(ctx, 100*time.Millisecond) {
			return nil, ctx.Err()
		}
	}
}

// An interactive write waits only before sending anything to the gateway.
// Callers still validate their revision under the lock and never retry writes.
func (s *controlStore) waitControlOperation(ctx context.Context, source string) (func(), error) {
	wait, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	unlock, err := s.waitControls(wait, source)
	switch {
	case err == nil:
		return unlock, nil
	case errors.Is(err, context.DeadlineExceeded):
		return nil, errControlWaitTimeout
	case errors.Is(err, context.Canceled):
		return nil, err
	default:
		return nil, errControlLockUnavailable
	}
}

func writeControlWaitError(w http.ResponseWriter, err error, action string) {
	if errors.Is(err, errControlWaitTimeout) {
		http.Error(w, "渠道配置仍在同步，等待超时；尚未提交"+action+"，请稍后重试", http.StatusConflict)
	} else {
		http.Error(w, "无法取得渠道配置锁；尚未提交"+action+"，请稍后重试", http.StatusServiceUnavailable)
	}
}

func (s *Service) waitControlHTTP(w http.ResponseWriter, ctx context.Context, source, action string) func() {
	unlock, err := s.control.waitControlOperation(ctx, source)
	if err != nil {
		writeControlWaitError(w, err, action)
	}
	return unlock
}

// Used by background recovery and opportunistic status reconciliation. A full
// lock pool must not make those callers queue behind unrelated sources.
func (s *controlStore) tryControlMaintenance(ctx context.Context, source string) (func(), error) {
	wait, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	return s.lockControls(wait, source)
}

func controlWriteContext(w http.ResponseWriter, r *http.Request, budget time.Duration) (context.Context, context.CancelFunc) {
	// Leave time to deliver the result after the work deadline. Otherwise the
	// default HTTP write deadline can close the connection after a write landed.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(budget + 5*time.Second))
	return context.WithTimeout(r.Context(), budget)
}
func (s *controlStore) retainedRecord(ctx context.Context, source string) (retainedRecord, error) {
	var r retainedRecord
	_, e := s.db.ExecContext(ctx, `INSERT INTO console_control_snapshots(source_id) VALUES($1) ON CONFLICT DO NOTHING`, source)
	if e != nil {
		return r, e
	}
	e = s.db.QueryRowContext(ctx, `SELECT enabled,encrypted_snapshot,target_hash,instance_id,revision,restoring_instance,restore_revision FROM console_control_snapshots WHERE source_id=$1`, source).Scan(&r.Enabled, &r.Encrypted, &r.Target, &r.Instance, &r.Revision, &r.Restoring, &r.RestoreRevision)
	return r, e
}
func controlTarget(src controlSource) string {
	if src.boundTarget != "" {
		return src.boundTarget
	}
	return tokenHash(src.Base + "\x00" + src.Key)
}
func decodeRetained(raw map[string]any) (retainedLive, error) {
	var l retainedLive
	e := decodeMap(raw, &l)
	if e == nil && (l.Instance == "" || l.Revision == "") {
		e = errors.New("来源未提供实例标识，无法可靠恢复配置")
	}
	return l, e
}
func (s *controlStore) retainedSnapshot(r retainedRecord) (retainedSnapshot, error) {
	var v retainedSnapshot
	raw, e := s.decrypt(r.Encrypted)
	if e != nil {
		return v, e
	}
	e = json.Unmarshal([]byte(raw), &v)
	if e == nil && v.Version != 1 && v.Version != 2 {
		e = errors.New("unsupported snapshot")
	}
	return v, e
}
func (s *Service) captureControls(ctx context.Context, src controlSource, live retainedLive, old retainedRecord) error {
	if !old.Enabled {
		return nil
	}
	if err := s.control.checkControlInstance(ctx, src, live.Instance); err != nil {
		return err
	}
	if old.Encrypted != "" && old.Target == controlTarget(src) && old.Instance != live.Instance {
		return errors.New("来源实例已变化，必须先核对恢复状态；已保存配置未覆盖")
	}
	known := map[string]retainedChannel{}
	if old.Encrypted != "" && old.Target == controlTarget(src) {
		v, e := s.control.retainedSnapshot(old)
		if e != nil {
			return e
		}
		for _, c := range v.Channels {
			known[c.Provider] = c
		}
	}
	// Existing gateways redact channel secrets. Recover only the exact business
	// credentials created by this console, never a test key or another group.
	type credential struct {
		account, base, key string
		group              int64
	}
	var credentials []credential
	credentialsLoaded := false
	loadCredentials := func() error {
		if credentialsLoaded {
			return nil
		}
		credentialsLoaded = true
		rows, e := s.control.db.QueryContext(ctx, `SELECT a.id,a.base,t.group_id,t.encrypted_routing_key FROM console_sub_accounts a JOIN console_sub_targets t ON t.account_id=a.id WHERE t.encrypted_routing_key<>''`)
		if e != nil {
			return e
		}
		for rows.Next() {
			var c credential
			var enc string
			if e = rows.Scan(&c.account, &c.base, &c.group, &enc); e != nil {
				rows.Close()
				return e
			}
			c.key, e = s.control.decrypt(enc)
			if e != nil {
				rows.Close()
				return e
			}
			credentials = append(credentials, c)
		}
		e = rows.Err()
		rows.Close()
		return e
	}
	definitions := map[string]json.RawMessage{}
	snapshot := retainedSnapshot{Version: 1, Rules: append([]retainedRule{}, live.Rules...), Channels: []retainedChannel{}}
	if live.SettingsSupported && (live.SettingsDigest != tokenHash("{}") || live.CustomDefinitions || live.RoutingDigest != "") {
		admin := src
		if admin.ConfigKey != "" {
			admin.Key = admin.ConfigKey
		}
		exported, _, err := s.settingsGateway(ctx, admin, "GET", "/v1/channel-settings/export", nil)
		if err != nil {
			return err
		}
		if exported["revision"] != live.Revision {
			return errors.New("设置读取期间版本变化，请刷新后核对")
		}
		if err = decodeMap(exported["temporary_definitions"], &definitions); err != nil {
			return err
		}
		if err = decodeMap(exported["channel_settings"], &snapshot.Settings); err != nil {
			return err
		}
		if live.RoutingDigest != "" {
			state := exported["routing"]
			if state == nil || tokenHash(canonicalSettings(state)) != live.RoutingDigest {
				return errors.New("路由分组备份版本不一致，保留原备份")
			}
			snapshot.Routing, err = json.Marshal(state)
			if err != nil {
				return err
			}
			snapshot.Version = 2
		} else if old.Encrypted != "" && old.Target == controlTarget(src) {
			prior, err := s.control.retainedSnapshot(old)
			if err != nil || len(prior.Routing) > 0 {
				return errors.New("来源未返回已保存的路由分组，保留原备份")
			}
		}
		if len(snapshot.Settings) > 0 {
			snapshot.Version = 2
		}
	} else if !live.SettingsSupported && old.Encrypted != "" {
		previous, err := s.control.retainedSnapshot(old)
		if err != nil {
			return err
		}
		if len(previous.Settings) > 0 {
			return errors.New("来源不支持已保存的高级设置，保留原版本")
		}
	}

	for _, p := range live.Channels {
		saved, ok := known[p.Provider]
		if raw, exists := definitions[p.Provider]; exists {
			var doc struct {
				Base string `json:"base_url"`
				API  any    `json:"api"`
			}
			if json.Unmarshal(raw, &doc) != nil {
				return errors.New("渠道定义无效")
			}
			keys := providerKeys(doc.API)
			// The complete definition can authenticate with cloud credentials
			// instead of api. This compatibility field only constructs a
			// prototype; the gateway then compiles the original definition.
			if len(keys) == 0 {
				keys = []string{"__full_definition__"}
			}
			saved = retainedChannel{Provider: p.Provider, KeyID: p.KeyID, Base: doc.Base, Key: keys[0], Definition: raw}
			ok = true
			snapshot.Version = 2
		}
		if !ok || saved.KeyID != p.KeyID {
			ok = false
			if err := loadCredentials(); err != nil {
				return err
			}
			for _, c := range credentials {
				if matchesSubProvider(p.Provider, c.account, c.group, p.KeyID) && providerProtocol(p.Provider) == "" {
					saved = retainedChannel{Provider: p.Provider, KeyID: p.KeyID, Base: c.base + "/v1/responses", Key: c.key}
					ok = true
					break
				}
			}
		}
		if !ok || saved.Key == "" {
			return errors.New("有临时渠道缺少可恢复凭据，保留原备份；请勿重启来源")
		}
		saved.Models = append([]string{}, p.Models...)
		snapshot.Channels = append(snapshot.Channels, saved)
	}
	raw, e := json.Marshal(snapshot)
	if e != nil {
		return e
	}
	enc, e := s.control.encrypt(string(raw))
	if e != nil {
		return e
	}
	_, e = s.control.db.ExecContext(ctx, `UPDATE console_control_snapshots SET encrypted_snapshot=$2,target_hash=$3,instance_id=$4,revision=$5,restoring_instance='',restore_revision='',status='saved',message='',saved_at=now(),checked_at=now(),rule_count=$6,channel_count=$7 WHERE source_id=$1 AND enabled`, src.ID, enc, controlTarget(src), live.Instance, live.Revision, len(snapshot.Rules), len(snapshot.Channels))
	return e
}
func controlEquivalent(live retainedLive, saved retainedSnapshot) bool {
	if len(saved.Routing) > 0 {
		var routing any
		if json.Unmarshal(saved.Routing, &routing) != nil || live.RoutingDigest != tokenHash(canonicalSettings(routing)) {
			return false
		}
	} else if live.RoutingDigest != "" {
		return false
	}
	if len(saved.Settings) > 0 {
		if live.SettingsDigest != tokenHash(canonicalSettings(saved.Settings)) {
			return false
		}
	} else if live.SettingsDigest != "" && live.SettingsDigest != tokenHash("{}") {
		return false
	}
	definitions := map[string]json.RawMessage{}
	for _, c := range saved.Channels {
		if len(c.Definition) > 0 {
			definitions[c.Provider] = c.Definition
		}
	}
	if len(definitions) > 0 && live.DefinitionsDigest != tokenHash(canonicalSettings(definitions)) {
		return false
	}
	saved.Settings = nil
	saved.Routing = nil
	saved.Version = 1

	scrub := func(v retainedSnapshot) string {
		for i := range v.Channels {
			v.Channels[i].Key = ""
			v.Channels[i].Base = ""
			v.Channels[i].Definition = nil
			v.Channels[i].Models = append([]string{}, v.Channels[i].Models...)
			sort.Strings(v.Channels[i].Models)
		}
		sort.Slice(v.Channels, func(i, j int) bool { return v.Channels[i].Provider < v.Channels[j].Provider })
		sort.Slice(v.Rules, func(i, j int) bool {
			return v.Rules[i].KeyID+"\x00"+v.Rules[i].Model < v.Rules[j].KeyID+"\x00"+v.Rules[j].Model
		})
		b, _ := json.Marshal(v)
		return string(b)
	}
	// Normalize nil lists as empty, without mutating saved secrets.
	clone := func(v retainedSnapshot) retainedSnapshot {
		b, _ := json.Marshal(v)
		var c retainedSnapshot
		_ = json.Unmarshal(b, &c)
		if c.Rules == nil {
			c.Rules = []retainedRule{}
		}
		if c.Channels == nil {
			c.Channels = []retainedChannel{}
		}
		for i := range c.Rules {
			if c.Rules[i].Order == nil {
				c.Rules[i].Order = []string{}
			}
			if c.Rules[i].Disabled == nil {
				c.Rules[i].Disabled = []string{}
			}
		}
		return c
	}
	return scrub(clone(retainedSnapshot{Version: 1, Rules: live.Rules, Channels: live.Channels})) == scrub(clone(saved))
}

// Caller holds the source lock. A new empty instance must never replace a
// nonempty saved intent. Conflicting live changes stop restoration visibly.
func (s *Service) reconcileControls(ctx context.Context, src controlSource) (map[string]any, error) {
	managed, err := s.control.managedState(ctx, s.control.db, src.ID, false)
	if err != nil {
		return nil, err
	}
	if managed.Published != 0 {
		raw, _, err := subGateway(ctx, src, "GET", "/v1/channel-controls", nil)
		if err == nil {
			revision, _ := raw["managed_config_revision"].(float64)
			if int64(revision) != managed.Published {
				return nil, errors.New("在线来源尚未应用已发布的配置")
			}
		}
		return raw, err
	}
	record, e := s.control.retainedRecord(ctx, src.ID)
	if e != nil {
		return nil, e
	}
	raw, _, e := subGateway(ctx, src, "GET", "/v1/channel-controls", nil)
	if e != nil {
		return nil, e
	}
	if !record.Enabled {
		return raw, nil
	}
	live, e := decodeRetained(raw)
	if e != nil {
		return nil, e
	}
	if e = s.control.checkControlInstance(ctx, src, live.Instance); e != nil {
		return nil, e
	}
	if record.Encrypted == "" || record.Target != controlTarget(src) || record.Instance == live.Instance && record.Restoring == "" {
		if record.Revision != live.Revision || record.Target != controlTarget(src) {
			e = s.captureControls(ctx, src, live, record)
		} else {
			_, e = s.control.db.ExecContext(ctx, `UPDATE console_control_snapshots SET status='saved',message='',checked_at=now() WHERE source_id=$1 AND status<>'saved'`, src.ID)
		}
		return raw, e
	}
	saved, e := s.control.retainedSnapshot(record)
	if e != nil {
		return nil, e
	}
	if controlEquivalent(live, saved) {
		e = s.control.adoptControlInstance(ctx, src, record, live)
		return raw, e
	}
	continuing := record.Restoring == live.Instance && record.RestoreRevision == live.Revision
	if !continuing && (live.Bootstrap != nil || len(live.Rules) > 0 || len(live.Channels) > 0 || live.RoutingDigest != "" || (live.SettingsDigest != "" && live.SettingsDigest != tokenHash("{}"))) {
		if e = s.control.verifyBootstrap(ctx, src, live); e != nil {
			return nil, e
		}
	}
	_, e = s.control.db.ExecContext(ctx, `UPDATE console_control_snapshots SET restoring_instance=$2,restore_revision=$3,status='restoring',message='',checked_at=now() WHERE source_id=$1`, src.ID, live.Instance, live.Revision)
	if e != nil {
		return nil, e
	}
	apply := func(path string, body map[string]any) error {
		body["revision"] = live.Revision
		restoreSource := src
		if saved.Version == 2 && restoreSource.ConfigKey != "" {
			restoreSource.Key = restoreSource.ConfigKey
		}
		next, _, err := subGateway(ctx, restoreSource, "POST", path, body)
		if err != nil {
			return err
		}
		latest, err := decodeRetained(next)
		if err != nil {
			return err
		}
		if latest.Instance != live.Instance {
			return errors.New("恢复期间实例再次变化，等待重新核对")
		}
		live = latest
		raw = next
		_, err = s.control.db.ExecContext(ctx, `UPDATE console_control_snapshots SET restore_revision=$2 WHERE source_id=$1`, src.ID, live.Revision)
		return err
	}
	if live.Atomic {
		if e = apply("/v1/channel-controls/restore", map[string]any{"snapshot": saved}); e != nil {
			return nil, e
		}
	} else {
		// Compatibility path for deployed gateways predating atomic restoration.
		// Each acknowledged step is revision-fenced; retry resumes only our exact state.
		for _, p := range saved.Channels {
			if e = apply("/v1/temporary-channels", map[string]any{"api_key_id": p.KeyID, "provider": p.Provider, "base_url": p.Base, "api_key": p.Key, "models": p.Models, "position": 1}); e != nil {
				return nil, e
			}
		}
		for _, r := range live.Rules {
			found := false
			for _, v := range saved.Rules {
				if v.KeyID == r.KeyID && v.Model == r.Model {
					found = true
					break
				}
			}
			if !found {
				if e = apply("/v1/channel-controls", map[string]any{"action": "set", "api_key_id": r.KeyID, "model": r.Model, "order": []string{}, "disabled": []string{}}); e != nil {
					return nil, e
				}
			}
		}
		for _, r := range saved.Rules {
			if e = apply("/v1/channel-controls", map[string]any{"action": "set", "api_key_id": r.KeyID, "model": r.Model, "order": r.Order, "disabled": r.Disabled}); e != nil {
				return nil, e
			}
		}
	}
	if !controlEquivalent(live, saved) {
		return nil, errors.New("恢复后的配置校验不一致，保留备份并暂停")
	}
	e = s.control.adoptControlInstance(ctx, src, record, live)
	return raw, e
}
func (s *Service) controlRecoveryLoop(ctx context.Context) {
	for ctx.Err() == nil {
		sources, e := s.control.listSources(ctx)
		if e == nil {
			for _, source := range sources {
				func() {
					task, cancel := context.WithTimeout(ctx, 90*time.Second)
					defer cancel()
					unlock, err := s.control.tryControlMaintenance(task, source.ID)
					if err != nil {
						return
					}
					defer unlock()
					src, err := s.control.source(task, source.ID)
					if err != nil {
						return
					}
					live, err := s.reconcileControls(task, src)
					if err == nil {
						s.persistAudioDenials(task, src, live)
					}
					if err != nil {
						_, _ = s.control.db.ExecContext(task, `UPDATE console_control_snapshots SET status='error',message=$2,checked_at=now() WHERE source_id=$1`, src.ID, err.Error())
					}
				}()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}
func (s *Service) controlPersistence(w http.ResponseWriter, r *http.Request) {
	src, e := s.control.source(r.Context(), r.PathValue("id"))
	if e != nil {
		http.Error(w, "来源不存在", 404)
		return
	}
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if r.Method == http.MethodPut {
		if !decodeConfiguration(w, r, &in) {
			return
		}
		if in.Enabled == nil {
			http.Error(w, "enabled required", 400)
			return
		}
		ctx, cancel := controlWriteContext(w, r, 45*time.Second)
		defer cancel()
		r = r.WithContext(ctx)
		unlock := s.waitControlHTTP(w, ctx, src.ID, "修改")
		if unlock == nil {
			return
		}
		defer unlock()
	}
	managed, err := s.control.managedState(r.Context(), s.control.db, src.ID, false)
	if err != nil {
		http.Error(w, "配置存储暂不可用", 503)
		return
	}
	if managed.Published != 0 {
		if r.Method == http.MethodPut {
			http.Error(w, "来源已由完整配置托管，不能关闭旧快照", 409)
			return
		}
		writeJSON(w, 200, map[string]any{"enabled": true, "status": "managed", "message": "来源由完整配置托管"})
		return
	}
	if r.Method == "PUT" {
		before, err := s.control.retainedRecord(r.Context(), src.ID)
		if err != nil {
			http.Error(w, "配置存储暂不可用", 503)
			return
		}
		if before.Enabled && !*in.Enabled && before.Encrypted != "" {
			saved, err := s.control.retainedSnapshot(before)
			if err != nil || len(saved.Routing) > 0 {
				http.Error(w, "已保存的路由分组或 Key 状态需要启动恢复，不能关闭。", 409)
				return
			}
		}
		// Enabling starts with current state, never revives a disabled old snapshot.
		if before.Enabled != *in.Enabled {
			_, err = s.control.db.ExecContext(r.Context(), `UPDATE console_control_snapshots SET enabled=$2,encrypted_snapshot='',instance_id='',revision='',restoring_instance='',restore_revision='',status=CASE WHEN $2 THEN 'pending' ELSE 'disabled' END,message='',rule_count=0,channel_count=0 WHERE source_id=$1`, src.ID, *in.Enabled)
		}
		if err != nil {
			http.Error(w, "设置保存失败", 503)
			return
		}
		if *in.Enabled {
			if _, err = s.reconcileControls(r.Context(), src); err != nil {
				http.Error(w, "已开启，但当前配置保存失败："+err.Error(), 503)
				return
			}
		}
	}
	_, e = s.control.retainedRecord(r.Context(), src.ID)
	if e != nil {
		http.Error(w, "配置存储暂不可用", 503)
		return
	}
	var enabled bool
	var status, message, instance, revision, encrypted string
	var rules, channels int
	var saved, restored, checked sql.NullInt64
	e = s.control.db.QueryRowContext(r.Context(), `SELECT enabled,status,message,rule_count,channel_count,extract(epoch FROM saved_at)::bigint,extract(epoch FROM restored_at)::bigint,extract(epoch FROM checked_at)::bigint,instance_id,revision,encrypted_snapshot FROM console_control_snapshots WHERE source_id=$1`, src.ID).Scan(&enabled, &status, &message, &rules, &channels, &saved, &restored, &checked, &instance, &revision, &encrypted)
	if e != nil {
		http.Error(w, "状态读取失败", 503)
		return
	}
	stamp := func(v sql.NullInt64) any {
		if v.Valid {
			return v.Int64
		}
		return nil
	}
	snapshotID := ""
	if encrypted != "" {
		snapshotID = tokenHash(encrypted)
	}
	writeJSON(w, 200, map[string]any{"enabled": enabled, "status": status, "message": message, "rules": rules, "channels": channels, "saved_at": stamp(saved), "restored_at": stamp(restored), "checked_at": stamp(checked), "saved_instance_id": instance, "saved_revision": revision, "snapshot_id": snapshotID})
}
func (s *Service) saveLiveControls(ctx context.Context, src controlSource, raw map[string]any) error {
	return s.saveLiveControlsWithSnapshot(ctx, src, raw, nil)
}

// saveLiveControlsSnapshot persists a just-restored snapshot directly when the
// gateway's live digests prove exact equivalence, avoiding a redundant full
// /v1/channel-settings/export round trip on every route/import/sort save.
func (s *Service) saveLiveControlsSnapshot(ctx context.Context, src controlSource, raw map[string]any, applied retainedSnapshot) error {
	return s.saveLiveControlsWithSnapshot(ctx, src, raw, &applied)
}

func (s *Service) saveLiveControlsWithSnapshot(ctx context.Context, src controlSource, raw map[string]any, applied *retainedSnapshot) error {
	managed, err := s.control.managedState(ctx, s.control.db, src.ID, false)
	if err != nil || managed.Published != 0 {
		return err
	}
	r, e := s.control.retainedRecord(ctx, src.ID)
	if e != nil || !r.Enabled {
		return e
	}
	live, e := decodeRetained(raw)
	if e != nil {
		return e
	}
	if applied != nil && s.control.checkControlInstance(ctx, src, live.Instance) == nil &&
		(r.Encrypted == "" || r.Target != controlTarget(src) || r.Instance == live.Instance) &&
		controlEquivalent(live, *applied) {
		complete := true
		for _, ch := range applied.Channels {
			if ch.Key == "" {
				complete = false
				break
			}
		}
		if complete {
			encoded, err := json.Marshal(*applied)
			if err == nil {
				enc, err := s.control.encrypt(string(encoded))
				if err != nil {
					return err
				}
				_, err = s.control.db.ExecContext(ctx, `UPDATE console_control_snapshots SET encrypted_snapshot=$2,target_hash=$3,instance_id=$4,revision=$5,restoring_instance='',restore_revision='',status='saved',message='',saved_at=now(),checked_at=now(),rule_count=$6,channel_count=$7 WHERE source_id=$1 AND enabled`, src.ID, enc, controlTarget(src), live.Instance, live.Revision, len(applied.Rules), len(applied.Channels))
				return err
			}
		}
	}
	return s.captureControls(ctx, src, live, r)
}
func retentionFailure(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{
		"code":    "channel_applied_incomplete",
		"message": fmt.Sprintf("修改已应用，但保存恢复配置失败：%s。请勿重启来源，刷新后核对。", err),
	})
}

// Authenticated by the source administrator credential, not a browser session.
// Only the booting source receives its own encrypted-at-rest routing intent.
func (s *Service) bootstrapControls(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.control == nil {
		http.Error(w, "unavailable", 503)
		return
	}
	src, e := s.control.source(r.Context(), r.PathValue("id"))
	if e != nil {
		http.Error(w, "unauthorized", 401)
		return
	}
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") {
		http.Error(w, "unauthorized", 401)
		return
	}
	if !runtimeAuthorization(src, "UNI_API_CONTROL_RESTORE_TOKEN", header, src.Key) {
		http.Error(w, "unauthorized", 401)
		return
	}
	record, e := s.control.retainedRecord(r.Context(), src.ID)
	if e != nil {
		http.Error(w, "configuration storage unavailable", 503)
		return
	}
	if !record.Enabled {
		writeJSON(w, 200, map[string]any{"enabled": false})
		return
	}
	if record.Encrypted == "" || record.Target != controlTarget(src) {
		http.Error(w, "configuration snapshot not ready", 503)
		return
	}
	saved, e := s.control.retainedSnapshot(record)
	if e != nil {
		http.Error(w, "configuration snapshot unavailable", 503)
		return
	}
	if saved.Version > 1 && r.Header.Get("X-Uni-Channel-Settings-Version") != "1" {
		http.Error(w, "saved channel settings require a compatible gateway", 409)
		return
	}
	if len(saved.Routing) > 0 && r.Header.Get("X-Uni-Route-Groups-Version") != "1" {
		http.Error(w, "saved routing groups require a compatible gateway", 409)
		return
	}
	if requiresUpstreamStreamMode([]byte(mustJSON(saved))) && r.Header.Get("X-Uni-Upstream-Stream-Mode") != "1" {
		http.Error(w, "saved stream mode requires a compatible gateway", 409)
		return
	}
	// Preserve legacy restore behavior for 0–3. Values above that require a
	// gateway that explicitly supports the saved count, including on rollback.
	if count, required := savedUnknown400Retry(saved); required {
		all := r.Header.Get("X-Uni-All-Upstream-400-Retries") == "1"
		legacy := r.Header.Get("X-Uni-Unknown-Upstream-400-Retries") == "1"
		limit, _ := strconv.Atoi(r.Header.Get("X-Uni-All-Upstream-400-Retries-Max"))
		if (!all && !legacy) || (count > legacyUnknown400Max && (!all || limit < count)) {
			http.Error(w, "saved 400 retry policy requires a compatible gateway", 409)
			return
		}
	}
	// Keep the exact encrypted version issued at boot. A later saved edit must
	// not erase the evidence needed to recognize an unchanged older bootstrap.
	id := tokenHash(record.Encrypted)
	_, e = s.control.db.ExecContext(r.Context(), `INSERT INTO console_control_bootstraps(source_id,target_hash,snapshot_id,encrypted_snapshot,instance_id,revision) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, src.ID, record.Target, id, record.Encrypted, record.Instance, record.Revision)
	if e != nil {
		http.Error(w, "configuration receipt unavailable", 503)
		return
	}
	writeJSON(w, 200, map[string]any{"enabled": true, "snapshot_id": id, "snapshot": saved})
}

// Reject restoration into gateways that would silently ignore transport intent.
// The retained snapshot stays authoritative and is never rewritten here.
func requiresUpstreamStreamMode(raw []byte) bool {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return false
	}
	var visit func(any) bool
	visit = func(v any) bool {
		switch v := v.(type) {
		case map[string]any:
			if prefs, ok := v["preferences"].(map[string]any); ok {
				if _, exists := prefs["upstream_stream_mode"]; exists {
					return true
				}
			}
			// Settings overlays store JSON pointers rather than full definitions.
			for k, child := range v {
				if k == "/preferences/upstream_stream_mode" || strings.HasPrefix(k, "/preferences/upstream_stream_mode/") {
					return true
				}
				if visit(child) {
					return true
				}
			}
		case []any:
			for _, child := range v {
				if visit(child) {
					return true
				}
			}
		}
		return false
	}
	return visit(value)
}
