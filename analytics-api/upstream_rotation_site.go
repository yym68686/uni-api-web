package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// Require an explicit unlimited allocation for each overlapping version.
// A finite per-key window cannot be cloned without doubling the allowance.
type rotationRemote struct {
	ID, UserID, LastUsed                 int64
	Eligible, CanCreate, Disabled, InUse bool
	Permissions                          string
	Create                               map[string]any
}

// No secret can be delivered by a partially populated response. In particular
// an omitted quota or limit must never decode as "unlimited".
type rotationSubKey struct {
	ID          int64           `json:"id"`
	UserID      int64           `json:"user_id"`
	Group       int64           `json:"group_id"`
	Key         string          `json:"key"`
	Name        string          `json:"name"`
	Status      string          `json:"status"`
	Allow       json.RawMessage `json:"ip_whitelist"`
	Deny        json.RawMessage `json:"ip_blacklist"`
	Limit       *float64        `json:"quota"`
	FiveHours   *float64        `json:"rate_limit_5h"`
	Day         *float64        `json:"rate_limit_1d"`
	Week        *float64        `json:"rate_limit_7d"`
	Expires     json.RawMessage `json:"expires_at"`
	LastUsed    json.RawMessage `json:"last_used_at"`
	Concurrency *int            `json:"current_concurrency"`
}

func remoteLastUsed(raw []byte) (int64, error) {
	if string(raw) == "null" {
		return 0, nil
	}
	var used time.Time
	if json.Unmarshal(raw, &used) != nil || used.IsZero() {
		return 0, errUpstreamUnavailable
	}
	return used.UnixMilli(), nil
}
func unlimited(values ...*float64) bool {
	for _, v := range values {
		if v == nil || *v != 0 {
			return false
		}
	}
	return true
}

func (s *Service) remoteUpstream(ctx context.Context, j *upstreamRotation, id int64, hash string) (rotationRemote, error) {
	var result rotationRemote
	if id <= 0 || j.Account == "" || upstreamSite(j.Site) != j.Site || !isCredentialHash(hash) {
		return result, errUpstreamUnavailable
	}
	if j.Kind == "newapi" {
		return s.readRotationNewAPI(ctx, j, id, hash)
	}
	if j.Kind != "sub2api" {
		return result, errUpstreamUnavailable
	}
	var key rotationSubKey
	if err := s.subUsageGET(ctx, j.Account, j.Site, "/api/v1/keys/"+strconv.FormatInt(id, 10), &key); err != nil {
		return result, err
	}
	if key.ID != id || key.Group != j.Group || key.UserID <= 0 || (j.UserID != 0 && key.UserID != j.UserID) || !validUpstreamKey(key.Key) || tokenHash(key.Key) != hash {
		return result, errUpstreamUnavailable
	}
	result.ID, result.UserID, result.Disabled = id, key.UserID, key.Status == "inactive"
	if result.Disabled {
		return result, nil
	}
	last, err := remoteLastUsed(key.LastUsed)
	if err != nil {
		return result, err
	}
	result.LastUsed = last
	result.InUse = key.Concurrency == nil || *key.Concurrency != 0
	if key.Status != "active" || !unlimited(key.Limit, key.FiveHours, key.Day, key.Week) || string(key.Expires) != "null" {
		return result, nil
	}
	var profile struct {
		ID      int64    `json:"id"`
		Balance *float64 `json:"balance"`
	}
	var allow, deny []string
	if json.Unmarshal(key.Allow, &allow) != nil || json.Unmarshal(key.Deny, &deny) != nil {
		return result, errUpstreamUnavailable
	}
	if err = s.subUsageGET(ctx, j.Account, j.Site, "/api/v1/auth/me", &profile); err != nil || profile.ID != key.UserID || profile.Balance == nil || *profile.Balance <= 0 {
		return result, errUpstreamUnavailable
	}
	var groups []subRemoteGroup
	if err = s.subUsageGET(ctx, j.Account, j.Site, "/api/v1/groups/available", &groups); err != nil {
		return result, err
	}
	var match *subRemoteGroup
	for i, g := range groups {
		if g.ID == j.Group {
			if match != nil || g.Status != "active" || g.Platform == "" || g.Rate <= 0 {
				return result, errUpstreamUnavailable
			}
			match = &groups[i]
		}
	}
	if match == nil {
		return result, errUpstreamUnavailable
	}
	slices.Sort(allow)
	slices.Sort(deny)
	result.Create = map[string]any{"group_id": key.Group, "ip_whitelist": allow, "ip_blacklist": deny, "quota": 0, "rate_limit_5h": 0, "rate_limit_1d": 0, "rate_limit_7d": 0}
	permission, _ := json.Marshal([]any{key.UserID, match, result.Create})
	result.Permissions = tokenHash(string(permission))
	result.Eligible = true
	result.CanCreate = key.Concurrency != nil
	return result, nil
}

type rotationNewKey struct {
	newAPIToken
	AllowList  json.RawMessage `json:"allow_ips"`
	ModelFlag  *bool           `json:"model_limits_enabled"`
	AccessTime *int64          `json:"accessed_time"`
	ModelList  string          `json:"model_limits"`
	CrossGroup *bool           `json:"cross_group_retry"`
	QueryQuota *bool           `json:"allow_user_quota_query"`
}

func (s *Service) readRotationNewAPI(ctx context.Context, j *upstreamRotation, id int64, hash string) (rotationRemote, error) {
	var result rotationRemote
	auth, _, err := s.newAPIAuthAt(ctx, j.Account, j.Site)
	if err != nil || auth.UserID <= 0 {
		return result, errUpstreamUnavailable
	}
	var key rotationNewKey
	path := "/api/token/" + strconv.FormatInt(id, 10)
	if err = newAPIJSON(ctx, j.Site, "GET", path, &auth, nil, &key); err != nil {
		return result, err
	}
	if key.ID != id || key.UserID != auth.UserID || (j.UserID != 0 && j.UserID != auth.UserID) || key.Group == "" || key.Group == "auto" {
		return result, errUpstreamUnavailable
	}
	var group string
	if err = s.control.db.QueryRowContext(ctx, `SELECT remote_key FROM console_site_groups WHERE account_id=$1 AND id=$2`, j.Account, j.Group).Scan(&group); err != nil || group != key.Group {
		return result, errUpstreamUnavailable
	}
	secret := newAPIKeyValue(key.Key)
	if secret == "" {
		var reveal struct {
			Key string `json:"key"`
		}
		if err = newAPIJSON(ctx, j.Site, "POST", path+"/key", &auth, nil, &reveal); err != nil {
			return result, err
		}
		secret = newAPIKeyValue(reveal.Key)
	}
	if !validUpstreamKey(secret) || tokenHash(secret) != hash {
		return result, errUpstreamUnavailable
	}
	result.ID, result.UserID, result.Disabled = id, key.UserID, key.Status == 2
	if key.AccessTime != nil {
		result.LastUsed = *key.AccessTime * 1000
	}
	if result.Disabled {
		return result, nil
	}
	var ips string
	if key.AccessTime == nil || key.ModelFlag == nil || json.Unmarshal(key.AllowList, &ips) != nil {
		return result, errUpstreamUnavailable
	}
	if key.Status != 1 || !key.Unlimited || key.Expires != -1 || key.CrossGroup == nil || *key.CrossGroup || key.QueryQuota == nil || (*key.ModelFlag && key.ModelList == "") {
		return result, nil
	}
	var profile newAPIUser
	if err = newAPIJSON(ctx, j.Site, "GET", "/api/user/self", &auth, nil, &profile); err != nil || profile.ID != key.UserID || profile.Quota == nil || *profile.Quota <= 0 {
		return result, errUpstreamUnavailable
	}
	var groups map[string]struct {
		Ratio *float64 `json:"ratio"`
	}
	if err = newAPIJSON(ctx, j.Site, "GET", "/api/user/self/groups", &auth, nil, &groups); err != nil || groups[group].Ratio == nil || *groups[group].Ratio <= 0 {
		return result, errUpstreamUnavailable
	}
	result.Create = map[string]any{"group": group, "unlimited_quota": true, "expired_time": key.Expires, "allow_ips": ips, "model_limits_enabled": *key.ModelFlag,
		"model_limits": key.ModelList, "cross_group_retry": false, "allow_user_quota_query": *key.QueryQuota}
	permissions, _ := json.Marshal([]any{key.UserID, groups[group].Ratio, result.Create})
	result.Permissions = tokenHash(string(permissions))
	result.Eligible = true
	result.CanCreate = true
	return result, nil
}

func (j upstreamRotation) remoteMatches(record rotationRemote) bool {
	return record.UserID == j.UserID && record.Eligible && j.Permissions != "" && record.Permissions == j.Permissions
}

func (j upstreamRotation) remoteName() string {
	return "rot-" + tokenHash(j.ID + "\n" + j.Nonce)[:24]
}

// The create intent is durable before this function is called. On any ambiguous
// response the worker only reads inventory, it never issues a second POST.
func (s *Service) issueUpstream(ctx context.Context, j upstreamRotation, old rotationRemote, secret string) (int64, string, error) {
	if !j.remoteMatches(old) || !old.CanCreate || j.Stage != "creating" || j.Nonce == "" {
		return 0, "", errUpstreamUnavailable
	}
	args := old.Create
	args["name"] = j.remoteName()
	if j.Kind == "newapi" {
		auth, _, err := s.newAPIAuthAt(ctx, j.Account, j.Site)
		if err != nil || auth.UserID != j.UserID {
			return 0, "", errUpstreamUnavailable
		}
		err = newAPIJSON(ctx, j.Site, "POST", "/api/token/", &auth, args, nil)
		if err != nil {
			return 0, "", err
		}
		return s.findUpstreamCandidate(ctx, j, secret)
	}
	token, err := s.subUsageAuth(ctx, j.Account, j.Site, "")
	if err != nil || !validUpstreamKey(secret) || tokenHash(secret) != j.Candidate {
		return 0, "", errUpstreamUnavailable
	}
	args["custom_key"] = secret
	var key rotationSubKey
	if err = subJSON(ctx, subHTTP, j.Site, "POST", "/api/v1/keys", token, args, &key, "rotate-"+j.Nonce); err != nil {
		return 0, "", err
	}
	if key.ID <= 0 || key.ID == j.PreviousID || key.Name != j.remoteName() || key.Group != j.Group || key.UserID != j.UserID || key.Key != secret {
		return 0, "", errUpstreamUnavailable
	}
	return key.ID, secret, nil
}

func (s *Service) findUpstreamCandidate(ctx context.Context, j upstreamRotation, secret string) (int64, string, error) {
	name := j.remoteName()
	if j.Kind == "newapi" {
		tokens, err := s.newAPIReadTokenInventory(ctx, j.Account, j.Site, true)
		if err != nil {
			return 0, "", err
		}
		var id int64
		for _, item := range tokens {
			if item.Name != name {
				continue
			}
			if id != 0 || item.UserID != j.UserID || item.ID <= 0 || item.ID == j.PreviousID || item.Created < j.Started/1000-5 || item.Used != 0 || item.Status != 1 {
				return 0, "", errUpstreamUnavailable
			}
			id = item.ID
		}
		if id == 0 {
			return 0, "", errUpstreamUnavailable
		}
		auth, _, err := s.newAPIAuthAt(ctx, j.Account, j.Site)
		if err != nil || auth.UserID != j.UserID {
			return 0, "", errUpstreamUnavailable
		}
		var reveal struct {
			Key string `json:"key"`
		}
		if err = newAPIJSON(ctx, j.Site, "POST", fmt.Sprintf("/api/token/%d/key", id), &auth, nil, &reveal); err != nil {
			return 0, "", err
		}
		secret = newAPIKeyValue(reveal.Key)
		if !validUpstreamKey(secret) {
			return 0, "", errUpstreamUnavailable
		}
		return id, secret, nil
	}
	var listing struct {
		Items []rotationSubKey `json:"items"`
		Total *int             `json:"total"`
	}
	if err := s.subUsageGET(ctx, j.Account, j.Site, "/api/v1/keys?search="+url.QueryEscape(name)+"&page_size=100&page=1", &listing); err != nil {
		return 0, "", err
	}
	if listing.Total == nil || *listing.Total != 1 || len(listing.Items) != 1 {
		return 0, "", errUpstreamUnavailable
	}
	key := listing.Items[0]
	if key.ID <= 0 || key.ID == j.PreviousID || key.Group != j.Group || key.Name != name || key.UserID != j.UserID || key.Key != secret || tokenHash(secret) != j.Candidate {
		return 0, "", errUpstreamUnavailable
	}
	return key.ID, secret, nil
}

// Retirement is status-only. Never use delete, broad token updates, names,
// retries after an ambiguous write, or a 404 as retirement evidence.
func (s *Service) disableUpstream(ctx context.Context, j upstreamRotation) error {
	if !j.Sealed || j.Stage != "revoking" || !j.Exclusive || j.PreviousID <= 0 || j.CandidateID == j.PreviousID {
		return errUpstreamUnavailable
	}
	if j.Kind == "newapi" {
		auth, _, err := s.newAPIAuthAt(ctx, j.Account, j.Site)
		if err != nil || auth.UserID != j.UserID {
			return errUpstreamUnavailable
		}
		return newAPIJSON(ctx, j.Site, "PUT", "/api/token/?status_only=true", &auth, map[string]any{"id": j.PreviousID, "status": 2}, nil)
	}
	if j.Kind != "sub2api" {
		return errUpstreamUnavailable
	}
	token, err := s.subUsageAuth(ctx, j.Account, j.Site, "")
	if err != nil {
		return err
	}
	return subJSON(ctx, subHTTP, j.Site, "PUT", "/api/v1/keys/"+strconv.FormatInt(j.PreviousID, 10), token, map[string]any{"status": "inactive"}, nil, "")
}

type rotatedProbe struct {
	id   int64
	hash string
}

func (s *Service) rotatedProbeKeys(ctx context.Context, account, base string) (map[int64]rotatedProbe, error) {
	rows, err := s.control.db.QueryContext(ctx, `SELECT t.group_id,t.remote_key_id,h.key_hash FROM console_sub_targets t
 JOIN console_upstream_history h ON h.account_id=t.account_id AND h.group_id=t.group_id AND h.remote_key_id=t.remote_key_id
 WHERE t.account_id=$1 AND h.site=$2 AND t.remote_key_id=t.routing_key_id`, account, base)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bindings := map[int64]rotatedProbe{}
	for rows.Next() {
		var ref rotatedProbe
		var group int64
		if err = rows.Scan(&group, &ref.id, &ref.hash); err != nil {
			return nil, err
		}
		bindings[group] = ref
	}
	return bindings, rows.Err()
}

func (b rotatedProbe) read(call subPanelCall, group int64) (subRemoteKey, error) {
	var key subRemoteKey
	if err := call("GET", "/api/v1/keys/"+strconv.FormatInt(b.id, 10), nil, &key, ""); err != nil {
		return subRemoteKey{}, err
	}
	if key.ID != b.id || key.GroupID != group || key.Key == "" || tokenHash(key.Key) != b.hash {
		return subRemoteKey{}, &subTestKeyError{"unavailable", "无法核对轮换后的检测密钥"}
	}
	return key, subTestKeyStateError(key)
}
