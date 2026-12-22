package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

func (s *Service) allowLogin() bool {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if time.Since(s.loginWindow) > time.Minute {
		s.loginWindow = time.Now()
		s.loginAttempts = 0
	}
	s.loginAttempts++
	return s.loginAttempts <= 20
}
func validateSourceURL(raw string) (string, error) {
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("invalid HTTP(S) service address")
	}
	if u.Hostname() == "169.254.169.254" || strings.HasSuffix(u.Hostname(), ".internal") {
		return "", errors.New("metadata endpoints are not allowed")
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && (ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast()) {
		return "", errors.New("invalid address")
	}
	return strings.TrimSuffix(strings.TrimRight(u.String(), "/"), "/v1"), nil
}

var proxyPaths = map[string]bool{"/v1/api-keys": true, "/v1/model-channels": true, "/v1/channel-metrics": true, "/v1/channel-balances": true}

func newSourceHTTP(disableKeepAlives bool) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = disableKeepAlives
	transport.MaxIdleConns = 128
	transport.MaxIdleConnsPerHost = 32
	transport.IdleConnTimeout = 90 * time.Second
	transport.ForceAttemptHTTP2 = true
	return &http.Client{
		Transport:     transport,
		Timeout:       18 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

var sourceHTTP = newSourceHTTP(false)

// Live gauges belong to a single gateway process. A pooled connection may
// still reach a draining pod long after the service switches to its replacement.
var liveMetricsHTTP = newSourceHTTP(true)

func fetchSource(ctx context.Context, src controlSource, path string, q url.Values) (map[string]any, int, error) {
	if !proxyPaths[path] {
		return nil, 400, errors.New("unsupported observation endpoint")
	}
	trace := newManagementGatewayReadTrace(ctx, http.MethodGet, path)
	defer trace.finish()
	u := src.Base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, e := http.NewRequestWithContext(ctx, "GET", u, nil)
	if e != nil {
		return nil, 400, e
	}
	req.Header.Set("Authorization", "Bearer "+src.Key)
	req.Header.Set("Accept", "application/json")
	client := sourceHTTP
	if path == "/v1/channel-metrics" {
		client = liveMetricsHTTP
	}
	resp, e := client.Do(req)
	if e != nil {
		trace.headers(0)
		failure := &sourceTransportError{message: "source unavailable", cause: e}
		managementSourceTransportFailure(ctx, http.MethodGet, path, failure)
		return nil, 502, failure
	}
	trace.headers(resp.StatusCode)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, 502, fmt.Errorf("source returned HTTP %d", resp.StatusCode)
	}
	raw, e := readConfiguration(resp.Body)
	trace.read(len(raw))
	if e != nil {
		return nil, 502, errors.New("invalid source response")
	}
	var body map[string]any
	if e = json.Unmarshal(raw, &body); e != nil {
		trace.decoded(false)
		return nil, 502, errors.New("invalid source JSON")
	}
	trace.decoded(true)
	return body, 200, nil
}
func (s *Service) bootstrapSources(ctx context.Context) error {
	if s.cfg.BootstrapSources == "" {
		return nil
	}
	var sources []controlSource
	if e := json.Unmarshal([]byte(s.cfg.BootstrapSources), &sources); e != nil {
		return errors.New("invalid bootstrap sources JSON")
	}
	for _, src := range sources {
		if src.ID == "" || src.Name == "" || src.Key == "" {
			return errors.New("incomplete bootstrap source")
		}
		base, e := validateSourceURL(src.Base)
		if e != nil {
			return e
		}
		src.Base = base
		if _, e = s.control.saveSource(ctx, src, true); e != nil {
			return e
		}
	}
	return nil
}
func (s *Service) saveSource(w http.ResponseWriter, r *http.Request) {
	var input struct {
		controlSource
		ManagedBootstrap bool `json:"managed_bootstrap"`
	}
	if !decodeConfiguration(w, r, &input) {
		return
	}
	in := input.controlSource
	base, e := validateSourceURL(in.Base)
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	in.Base = base
	in.ID = r.PathValue("id")
	if input.ManagedBootstrap && in.ID != "" {
		http.Error(w, "仅新来源可以使用离线引导", 400)
		return
	}
	if in.ID != "" {
		old, e := s.control.source(r.Context(), in.ID)
		if e != nil {
			http.Error(w, "source not found", 404)
			return
		}
		if old.boundTarget != "" && (in.Base != old.Base || in.Key != "" || in.ConfigKey != "") {
			http.Error(w, "已托管的服务身份请通过部署绑定更新", 409)
			return
		}
		if in.Base != old.Base {
			state, err := s.control.managedState(r.Context(), s.control.db, in.ID, false)
			if err != nil {
				http.Error(w, "source storage unavailable", 503)
				return
			}
			if state.Published != 0 || state.Draft != 0 {
				http.Error(w, "已有托管配置，不能直接更改来源地址", 409)
				return
			}
		}
		if in.Key == "" {
			in.Key = old.Key
		}
		if in.Storage.Bucket == "" {
			in.Storage = old.Storage
		}
		// Keep optional configuration access on the same origin only. It is
		// independent of the observation/bootstrap credential and target hash.
		if in.ConfigKey == "" && in.Base == old.Base {
			if old.configKeyError != nil {
				http.Error(w, "配置读取密钥不可用，请重新填写", 400)
				return
			}
			in.ConfigKey = old.ConfigKey
		}
	}
	if len(in.Name) < 1 || len(in.Name) > 100 || len(in.Key) < 8 || len(in.Key) > 4096 {
		http.Error(w, "invalid source name or platform key", 400)
		return
	}
	if input.ManagedBootstrap {
		if in.ConfigKey != "" && in.ConfigKey != in.Key {
			http.Error(w, "新托管来源请先使用同一管理员密钥", 400)
			return
		}
	} else {
		body, _, e := fetchSource(r.Context(), in, "/v1/api-keys", nil)
		if e != nil || body["can_inspect_all"] != true {
			http.Error(w, "source requires a valid platform administrator key", 400)
			return
		}
		if in.ConfigKey != "" {
			if len(in.ConfigKey) < 8 || len(in.ConfigKey) > 4096 {
				http.Error(w, "配置读取密钥长度无效", 400)
				return
			}
			if _, err := configuredProviders(r.Context(), in); err != nil {
				http.Error(w, "配置读取密钥验证失败，请使用此来源已有的管理员密钥", 400)
				return
			}
		}
	}
	out, e := s.control.saveSource(r.Context(), in, false)
	if e != nil {
		http.Error(w, "source storage unavailable", 503)
		return
	}
	s.observationHealth.reset(out.ID)
	writeJSON(w, 200, out)
}
func (s *Service) deleteSource(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	state, err := s.control.managedState(r.Context(), s.control.db, id, false)
	if err != nil {
		http.Error(w, "source storage unavailable", 503)
		return
	}
	if state.Published != 0 || state.Draft != 0 {
		http.Error(w, "已有托管配置，不能直接删除来源", 409)
		return
	}
	if e := s.control.deleteSource(r.Context(), id); e != nil {
		http.Error(w, "source storage unavailable", 503)
		return
	}
	s.observationHealth.reset(r.PathValue("id"))
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (s *Service) proxySource(w http.ResponseWriter, r *http.Request) {
	path := "/" + r.PathValue("path")
	if !proxyPaths[path] {
		http.Error(w, "unsupported observation endpoint", 400)
		return
	}
	id := r.PathValue("id")
	list, e := s.control.listSources(r.Context())
	if e != nil {
		http.Error(w, "source storage unavailable", 503)
		return
	}
	selected := []sourceView{}
	for _, src := range list {
		if id == "all" || src.ID == id {
			selected = append(selected, src)
		}
	}
	if id != "all" && len(selected) == 0 {
		http.Error(w, "source not found", 404)
		return
	}
	// A key ID is only meaningful in its gateway. The combined directory uses a
	// namespaced selector; never send another source's key to a gateway.
	q := r.URL.Query()
	key := q.Get("api_key_id")
	keySource := ""
	if p := strings.SplitN(key, "::", 2); len(p) == 2 {
		keySource = p[0]
		q.Set("api_key_id", p[1])
	}
	if keySource != "" {
		kept := selected[:0]
		for _, src := range selected {
			if src.ID == keySource {
				kept = append(kept, src)
			}
		}
		selected = kept
	}
	if path == "/v1/channel-balances" && len(selected) != 1 {
		http.Error(w, "select a source for balance queries", 400)
		return
	}
	results := make([]map[string]any, len(selected))
	failures := make([]string, len(selected))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, view := range selected {
		wg.Add(1)
		go func(i int, view sourceView) {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-r.Context().Done():
				failures[i] = view.Name
				return
			}
			defer func() { <-slots }()
			src, e := s.control.source(r.Context(), view.ID)
			if e != nil {
				failures[i] = view.Name
				return
			}
			if s.skipUnavailableObservation(src) {
				failures[i] = view.Name
				return
			}
			body, _, e := fetchSource(r.Context(), src, path, q)
			if e != nil {
				s.observeSourceFailure(r.Context(), src, e)
				failures[i] = view.Name
				return
			}
			if path == "/v1/api-keys" && body["can_inspect_all"] != true {
				failures[i] = view.Name
				return
			}
			if rows, ok := body["data"].([]any); ok {
				for _, v := range rows {
					row, ok := v.(map[string]any)
					if !ok {
						continue
					}
					row["source_id"] = view.ID
					row["source_name"] = view.Name
					row["history_configured"] = view.HasStorage
					if path == "/v1/api-keys" {
						row["key_id"] = view.ID + "::" + fmt.Sprint(row["key_id"])
					}
				}
			}
			body["source_id"] = view.ID
			body["source_name"] = view.Name
			results[i] = body
		}(i, view)
	}
	wg.Wait()
	failed := []string{}
	data := []any{}
	revisions := []string{}
	var out map[string]any
	for i, body := range results {
		if failures[i] != "" {
			failed = append(failed, failures[i])
			continue
		}
		if body == nil {
			continue
		}
		if out == nil {
			out = body
		}
		if rows, ok := body["data"].([]any); ok {
			data = append(data, rows...)
		}
		revisions = append(revisions, selected[i].ID+":"+fmt.Sprint(body["snapshot_revision"]))
	}
	if len(failed) > 0 && out == nil {
		writeJSON(w, 502, map[string]any{"error": "sources unavailable", "unavailable_sources": failed})
		return
	}
	if out == nil {
		out = map[string]any{}
	}
	if path != "/v1/channel-balances" {
		out["data"] = data
		out["snapshot_revision"] = strings.Join(revisions, ";")
	}
	if path == "/v1/api-keys" {
		out["can_inspect_all"] = true
	}
	out["unavailable_sources"] = failed
	writeJSON(w, 200, out)
}

func (s *Service) analyticsSources(r *http.Request) ([]string, error) {
	if s.control == nil {
		return nil, nil
	}
	list, e := s.control.listSources(r.Context())
	if e != nil {
		return nil, e
	}
	requested := r.URL.Query().Get("source_id")
	if requested == "all" {
		requested = ""
	}
	out := []string{}
	for _, v := range list {
		if requested == "" || requested == v.ID {
			out = append(out, v.ID)
		}
	}
	if requested != "" && len(out) == 0 {
		return nil, sql.ErrNoRows
	}
	return out, nil
}
