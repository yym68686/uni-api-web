package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const siteCatalogMax = 4096

// Public declarations are candidates only. Use the exact provider spelling,
// including case, and never infer group membership from display names.
type declaredModel struct {
	Name string `json:"name"`
}
type plazaGroup struct {
	ID     int64           `json:"id"`
	Models []declaredModel `json:"models"`
}
type siteChannel struct {
	Name      string `json:"name"`
	Platforms []struct {
		Groups []struct {
			ID int64 `json:"id"`
		} `json:"groups"`
		Models []declaredModel `json:"supported_models"`
	} `json:"platforms"`
}

func channelDeclarations(channels []siteChannel) map[int64][]string {
	result := map[int64][]string{}
	for _, c := range channels {
		for _, p := range c.Platforms {
			for _, g := range p.Groups {
				for _, m := range p.Models {
					result[g.ID] = append(result[g.ID], m.Name)
				}
			}
		}
	}
	return result
}
func catalogNames(names []string) ([]string, bool) {
	if len(names) > siteCatalogMax*3 {
		return nil, false
	}
	set := map[string]bool{}
	out := []string{}
	for _, name := range names {
		if !catalogModelValid(name) || strings.ContainsAny(name, "\uFFFD") {
			return nil, false
		}
		if !set[name] {
			set[name] = true
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out, len(out) > 0 && len(out) <= siteCatalogMax
}

func readKeyModels(ctx context.Context, client *http.Client, base, key string) ([]string, error) {
	if key == "" {
		return nil, errors.New("missing test key")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("model list response %d", resp.StatusCode)
	}
	const maxSize = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	var result struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		More  bool            `json:"has_more"`
		Error json.RawMessage `json:"error"`
	}
	if err != nil || len(raw) > maxSize || json.Unmarshal(raw, &result) != nil || result.More || len(result.Error) > 0 && string(result.Error) != "null" {
		return nil, errors.New("incomplete model list")
	}
	var names []string
	for _, m := range result.Data {
		if strings.Contains(m.ID, key) {
			return nil, errors.New("invalid model name")
		}
		names = append(names, m.ID)
	}
	out, ok := catalogNames(names)
	if !ok {
		return nil, errors.New("empty or invalid model list")
	}
	return out, nil
}

type siteDirectoryUpdate struct {
	Group  int64    `json:"group_id"`
	KeyID  int64    `json:"key_id"`
	Names  []string `json:"models"`
	Source string   `json:"source"`
	Failed bool     `json:"failed"`
}

// A failed or empty reply must not erase the last known inventory. First
// discovery establishes a baseline; only subsequent additions are "new".
func storeDirectory(ctx context.Context, tx *sql.Tx, id string, started time.Time, updates []siteDirectoryUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO console_site_model_catalogs AS old
 (account_id,group_id,models,source,refreshed_at,attempted_at,failed)
 SELECT $1,t.group_id,coalesce(u.models,'{}'),u.source,CASE WHEN NOT u.failed THEN $2::timestamptz END,$2,u.failed
 FROM jsonb_to_recordset($3::jsonb) AS u(group_id bigint,key_id bigint,models text[],source text,failed boolean)
 JOIN console_sub_targets t ON t.account_id=$1 AND t.group_id=u.group_id AND t.active AND (u.key_id=0 OR t.remote_key_id=u.key_id)
 ORDER BY t.group_id
 ON CONFLICT(account_id,group_id) DO UPDATE SET
 attempted_at=excluded.attempted_at,failed=excluded.failed,
 refreshed_at=coalesce(excluded.refreshed_at,old.refreshed_at),
 source=CASE WHEN excluded.failed THEN old.source ELSE excluded.source END,
 models=CASE WHEN excluded.failed THEN old.models ELSE excluded.models END,
 added=CASE WHEN excluded.failed THEN old.added WHEN old.refreshed_at IS NULL THEN '{}'::text[]
 ELSE ARRAY(SELECT unnest(excluded.models) EXCEPT SELECT unnest(old.models) ORDER BY 1) END
 WHERE old.attempted_at<excluded.attempted_at`, id, started, mustJSON(updates))
	return err
}

type groupReader struct {
	siteDirectoryUpdate
	encrypted, remote, previous string
}

// Fetch one site's two optional panel views once. These requests do not
// create keys, log in again, mutate group settings or send model prompts.
func (s *Service) sitePanelModels(ctx context.Context, id, base string, channels map[int64][]string) (map[int64][]string, map[int64][]string) {
	token, _ := s.subUsageAuth(ctx, id, base, "")
	if channels == nil {
		var available []siteChannel
		subJSON(ctx, subHTTP, base, "GET", "/api/v1/channels/available", token, nil, &available, "")
		channels = channelDeclarations(available)
	}
	var plaza struct {
		Groups []plazaGroup `json:"groups"`
	}
	groups := map[int64][]string{}
	if subJSON(ctx, subHTTP, base, "GET", "/api/v1/model-plaza", token, nil, &plaza, "") == nil {
		for _, g := range plaza.Groups {
			for _, m := range g.Models {
				groups[g.ID] = append(groups[g.ID], m.Name)
			}
		}
	}
	return channels, groups
}

func (s *Service) discoverDirectory(ctx context.Context, owner, id, job string, group int64, channels map[int64][]string) (int, int, error) {
	var base, kind string
	var started time.Time
	err := s.control.db.QueryRowContext(ctx, `SELECT base,provider_kind,clock_timestamp() FROM console_sub_accounts
 WHERE id=$1 AND (($2<>'' AND owner=$2 AND state NOT IN ('queued','running')) OR ($3<>'' AND job_id=$3))`, id, owner, job).Scan(&base, &kind, &started)
	if err != nil {
		return 0, 0, err
	}
	rows, err := s.control.db.QueryContext(ctx, `SELECT t.group_id,t.remote_key_id,CASE WHEN t.sync_key_state='error' THEN '' ELSE t.encrypted_key END,COALESCE(g.remote_key,''),coalesce(c.source,'')
 FROM console_sub_targets t LEFT JOIN console_site_groups g ON g.account_id=t.account_id AND g.id=t.group_id
 LEFT JOIN console_site_model_catalogs c ON c.account_id=t.account_id AND c.group_id=t.group_id
 WHERE t.account_id=$1 AND t.active AND ($2::bigint=0 OR t.group_id=$2) ORDER BY t.group_id`, id, group)
	if err != nil {
		return 0, 0, err
	}
	var groups []groupReader
	for rows.Next() {
		var g groupReader
		if err = rows.Scan(&g.Group, &g.KeyID, &g.encrypted, &g.remote, &g.previous); err != nil {
			rows.Close()
			return 0, 0, err
		}
		groups = append(groups, g)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, 0, err
	}
	if len(groups) == 0 {
		return 0, 0, sql.ErrNoRows
	}
	var plaza map[int64][]string
	if kind != "newapi" {
		panel, stop := context.WithTimeout(ctx, 5*time.Second)
		channels, plaza = s.sitePanelModels(panel, id, base, channels)
		stop()
	}
	jobs := make(chan int, len(groups))
	for i := range groups {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	for range min(3, len(groups)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				g := &groups[i]
				g.Failed = true
				if ctx.Err() != nil {
					continue
				}
				read, stop := context.WithTimeout(ctx, 5*time.Second)
				var names []string
				if kind == "newapi" {
					if g.remote != "" && s.newAPICall(read, id, base, "GET", "/api/user/models?group="+url.QueryEscape(g.remote), nil, &names) == nil {
						g.Source = "newapi"
					} else {
						names = nil
					}
				} else {
					if g.encrypted != "" {
						if key, e := s.control.decrypt(g.encrypted); e == nil {
							if ids, e := readKeyModels(read, subHTTP, base, key); e == nil {
								names = ids
								g.Source = "key"
							}
						}
					}
					if m, ok := catalogNames(plaza[g.Group]); ok {
						names = append(names, m...)
						g.Source += " plaza"
					} else if m, ok := catalogNames(channels[g.Group]); ok {
						names = append(names, m...)
						g.Source += " channel"
					}
				}
				stop()
				// A partial response must not truncate a previously combined list.
				lostKey := strings.Contains(g.previous, "key") && !strings.Contains(g.Source, "key")
				lostPanel := (strings.Contains(g.previous, "plaza") || strings.Contains(g.previous, "channel")) && !strings.Contains(g.Source, "plaza") && !strings.Contains(g.Source, "channel")
				if m, ok := catalogNames(names); ok && !lostKey && !lostPanel {
					g.Names = m
					g.Failed = false
					g.Source = strings.TrimSpace(g.Source)
				}
			}
		}()
	}
	wg.Wait()
	updates := make([]siteDirectoryUpdate, 0, len(groups))
	failed := 0
	for _, g := range groups {
		if g.Failed {
			failed++
		}
		updates = append(updates, g.siteDirectoryUpdate)
	}
	tx, err := s.control.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	var valid bool
	if err = tx.QueryRowContext(ctx, `SELECT true FROM console_sub_accounts WHERE id=$1 AND base=$2 AND provider_kind=$3
 AND (($4<>'' AND owner=$4 AND state NOT IN ('queued','running')) OR ($5<>'' AND job_id=$5)) FOR UPDATE`, id, base, kind, owner, job).Scan(&valid); err != nil {
		return 0, 0, err
	}
	if err = storeDirectory(ctx, tx, id, started, updates); err != nil {
		return 0, 0, err
	}
	return len(groups) - failed, failed, tx.Commit()
}

func (s *Service) refreshSiteCatalog(w http.ResponseWriter, r *http.Request) {
	owner, e := s.controlUser(r)
	if e != nil {
		http.Error(w, "unauthorized", 401)
		return
	}
	var in struct {
		Group int64 `json:"group_id"`
	}
	if !decodeConfiguration(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	n, f, err := s.discoverDirectory(ctx, owner, r.PathValue("id"), "", in.Group, nil)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "站点或分组不可用，或正在同步检测。请稍后重试。", 409)
		return
	}
	if err != nil {
		log.Printf("event=site_catalog_refresh_failed class=%s", databaseErrorClass(err))
		http.Error(w, "刷新目录未完成，已保留上次结果。可选择单个分组重试。", 503)
		return
	}
	writeJSON(w, 200, map[string]int{"updated": n, "failed": f})
}

func (s *Service) siteCatalog(w http.ResponseWriter, r *http.Request) {
	owner, e := s.controlUser(r)
	if e != nil {
		http.Error(w, "unauthorized", 401)
		return
	}
	disabled, _, err := readDisabledDetection(r.Context(), s.control.db, owner)
	if err != nil {
		http.Error(w, "检测开关读取失败", 503)
		return
	}
	rows, err := s.control.db.QueryContext(r.Context(), `SELECT a.id,a.name,t.group_id,t.name,coalesce(c.source,''),coalesce(c.failed,false),
 COALESCE(extract(epoch FROM c.refreshed_at)::bigint,0),coalesce(to_json(c.models),'[]'),coalesce(to_json(c.added),'[]'),
 (a.state NOT IN ('queued','running') AND (t.encrypted_key<>'' OR a.provider_kind='newapi'))
 FROM console_sub_accounts a JOIN console_sub_targets t ON t.account_id=a.id
 LEFT JOIN console_site_model_catalogs c USING(account_id,group_id)
 WHERE a.owner=$1 AND t.active AND ($2='' OR a.id=$2) ORDER BY a.name,a.id,t.group_id`, owner, r.URL.Query().Get("account_id"))
	if err != nil {
		http.Error(w, "目录加载失败", 503)
		return
	}
	defer rows.Close()
	groups := []map[string]any{}
	for rows.Next() {
		var id, account, name, source string
		var group, at int64
		var failed, ready bool
		var models, added json.RawMessage
		if rows.Scan(&id, &account, &group, &name, &source, &failed, &at, &models, &added, &ready) != nil {
			http.Error(w, "目录不可用", 503)
			return
		}
		groups = append(groups, map[string]any{"account_id": id, "account": account, "group_id": group, "name": name, "source": source, "failed": failed, "refreshed_at": at, "models": models, "added": added, "can_check": ready && !disabled[(detectionTarget{Account: id, Group: group}).scope()]})
	}
	if rows.Err() != nil {
		http.Error(w, "目录加载中断", 503)
		return
	}
	var custom json.RawMessage
	if s.control.db.QueryRowContext(r.Context(), `SELECT coalesce(json_object_agg(model,protocol),'{}') FROM console_site_model_preferences WHERE owner=$1`, owner).Scan(&custom) != nil {
		http.Error(w, "协议读取失败", 503)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"groups": groups, "custom": custom})
}

var nonTextModel = regexp.MustCompile(`(?i)(^|[-_/.])(images?|audio|tts|asr|whisper|dall-e|video|sora|veo|embeddings?|rerank|moderation|imagen|transcribe|realtime|music)([-_/.0-9]|$)`)

func (s *Service) saveSiteModels(w http.ResponseWriter, r *http.Request) {
	owner, e := s.controlUser(r)
	if e != nil {
		http.Error(w, "unauthorized", 401)
		return
	}
	var in struct {
		Models map[string]string `json:"models"`
	}
	if !decodeConfiguration(w, r, &in) {
		return
	}
	if len(in.Models) == 0 || len(in.Models) > 256 {
		http.Error(w, "请提交 1–256 个模型", 400)
		return
	}
	for m, p := range in.Models {
		if !catalogModelValid(m) || subModelAllowed(m) || nonTextModel.MatchString(m) || !slices.Contains([]string{"auto", "messages", "responses", "chat", "gemini"}, p) {
			http.Error(w, "模型 ID 或检测协议无效", 400)
			return
		}
	}
	_, err := s.control.db.ExecContext(r.Context(), `INSERT INTO console_site_model_preferences(owner,model,protocol)
 SELECT $1,key,value FROM jsonb_each_text($2::jsonb) ORDER BY key
 ON CONFLICT(owner,model) DO UPDATE SET protocol=excluded.protocol`, owner, mustJSON(in.Models))
	if err != nil {
		http.Error(w, "检测协议保存失败", 503)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// Validate the same per-group list shown in the confirmation screen. An
// empty slice must never fall back to subSelectionModels' built-in defaults.
func validateDirectoryTarget(ctx context.Context, tx *sql.Tx, mode string, t subSelection) bool {
	if len(t.Models) == 0 || len(t.Models) > siteCatalogMax || t.GroupID <= 0 {
		return false
	}
	for _, name := range t.Models {
		if !catalogModelValid(name) || nonTextModel.MatchString(name) {
			return false
		}
	}
	switch mode {
	case "selected":
		return len(t.Models) <= 256
	case "manual":
		return len(t.Models) == 1
	case "upstream", "added":
		var raw []byte
		err := tx.QueryRowContext(ctx, `SELECT to_json(CASE WHEN $3='added' THEN added ELSE models END) FROM console_site_model_catalogs
      WHERE account_id=$1 AND group_id=$2 AND NOT failed AND refreshed_at IS NOT NULL`, t.AccountID, t.GroupID, mode).Scan(&raw)
		var names []string
		if err != nil || json.Unmarshal(raw, &names) != nil {
			return false
		}
		expected := slices.DeleteFunc(names, nonTextModel.MatchString)
		actual := slices.Clone(t.Models)
		slices.Sort(expected)
		slices.Sort(actual)
		return slices.Equal(expected, actual)
	}
	return false
}

func runSiteModelProbe(ctx context.Context, client *http.Client, base, key, model, protocol string) subResult {
	if subModelAllowed(model) || protocol == "auto" || protocol == "" || protocol == subModelProtocol(model) {
		return subRunProbes(ctx, client, base, key, model)
	}
	var p subProbe
	if protocol == "responses" {
		p = subProbeStream(ctx, client, base, key, "say test", model)
	} else if protocol == "chat" {
		p = probeConfiguredChat(ctx, client, controlSource{sourceView: sourceView{Base: base}, Key: key}, model)
	} else {
		p = subProbeNativeProtocol(ctx, client, base, key, model, protocol)
	}
	return subResult{Model: model, Availability: p, Verdict: "not_applicable", Quality: subProbe{Status: "not_applicable", Message: "该模型不执行降智检测"}, CheckedAt: time.Now().Unix()}
}
