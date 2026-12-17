package main

import (
	"context"
	"errors"
	"fmt"
)

type newSyncKeyGroup struct {
	group   subRemoteGroup
	remote  string
	savedID int64
	saved   string
	rotated bool
	routeID int64
	route   string
	key     subRemoteKey
	token   newAPIToken
}

// List token metadata once before creation and once after it, rather than
// scanning every page twice for each missing group. The second read is the
// authority even when a create response is lost. Only exact owned bindings
// may be adopted or passed to either reveal endpoint.
func (s *Service) subSyncNewAPIKeys(ctx context.Context, account, base, job string, groups []subRemoteGroup, rates map[string]float64, ratesKnown, manual bool) error {
	failures := map[string]int{}
	if len(groups) == 0 {
		if manual {
			return nil
		}
		return s.subFinishSyncKeys(ctx, account, job, failures)
	}
	index := make(map[int64]*newSyncKeyGroup, len(groups))
	for _, group := range groups {
		index[group.ID] = &newSyncKeyGroup{group: group}
	}
	rows, err := s.control.db.QueryContext(ctx, `SELECT t.group_id,g.remote_key,t.remote_key_id,t.encrypted_key,t.routing_key_id,t.encrypted_routing_key,
 EXISTS(SELECT 1 FROM console_upstream_history h WHERE h.account_id=t.account_id AND h.group_id=t.group_id AND h.remote_key_id=t.routing_key_id AND h.site=$2)
 FROM console_sub_targets t JOIN console_site_groups g ON g.account_id=t.account_id AND g.id=t.group_id
 WHERE t.account_id=$1 AND t.active`, account, base)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, savedID, routeID int64
		var remote, saved, route string
		var rotated bool
		if err = rows.Scan(&id, &remote, &savedID, &saved, &routeID, &route, &rotated); err != nil {
			rows.Close()
			return err
		}
		if entry := index[id]; entry != nil {
			entry.remote, entry.savedID, entry.saved = remote, savedID, saved
			entry.routeID, entry.route = routeID, route
			entry.rotated = rotated && savedID == routeID
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}

	auth, _, err := s.newAPIAuthAt(ctx, account, base)
	if err != nil {
		return err
	}
	var listedIDs map[int64]bool
	read := func() (map[string][]newAPIToken, int, error) {
		tokens, e := s.newAPIReadTokenInventory(ctx, account, base, true)
		if e != nil {
			return nil, 0, e
		}
		byName := map[string][]newAPIToken{}
		listedIDs = make(map[int64]bool, len(tokens))
		for _, token := range tokens {
			byName[token.Name] = append(byName[token.Name], token)
			listedIDs[token.ID] = true
		}
		return byName, len(tokens), nil
	}
	tokens, used, err := read()
	if err != nil {
		return err
	}
	var missing, reveal []*newSyncKeyGroup
	fail := func(g *newSyncKeyGroup, e error) error {
		failures[subTestKeyFailureKind(e)]++
		if manual {
			return s.subNewAPIManualKeyFailed(ctx, account, job, g.group.ID, e.Error())
		}
		return s.subSyncKeyFailed(ctx, account, job, g.group.ID, e.Error())
	}
	save := func(g *newSyncKeyGroup) error {
		if err := s.subSaveSyncKey(ctx, account, job, g.group.ID, g.key, syncGroupBilling(g.group, rates, ratesKnown), manual); err != nil {
			return err
		}
		s.rememberNewAPIGroupKey(ctx, account, base, job, g.group.ID, g.token, auth.UserID)
		return nil
	}
	adopt := func(g *newSyncKeyGroup, token newAPIToken) error {
		if token.Group == "" {
			key, err := s.newAPINormalizeKey(ctx, account, base, token, false)
			if err != nil {
				return fail(g, err)
			}
			if key.GroupID != g.group.ID {
				return fail(g, errors.New("分组 Key 的默认分组不匹配"))
			}
		}
		g.token = token
		g.key = newAPIKeyMetadata(token, g.group.ID, newAPIKeyValue(token.Key), auth.QuotaPerUnit)
		if err := subTestKeyStateError(g.key); err != nil {
			return fail(g, err)
		}
		cached := ""
		if g.routeID == token.ID {
			cached = g.route
		}
		if cached == "" && g.savedID == token.ID {
			cached = g.saved
		}
		if g.key.Key == "" && cached != "" {
			plain, e := s.control.decrypt(cached)
			if e != nil {
				return fail(g, errors.New("已保存测试密钥无法解密"))
			}
			g.key.Key = newAPIKeyValue(plain)
		}
		if g.key.Key != "" {
			return save(g)
		}
		reveal = append(reveal, g)
		return nil
	}
	protected := make(map[string]bool, len(groups))
	pick := func(g *newSyncKeyGroup) (newAPIToken, error) {
		if g.remote == "" {
			return newAPIToken{}, errors.New("分组不存在")
		}
		if g.rotated {
			secret, e := s.control.decrypt(g.route)
			if e != nil {
				return newAPIToken{}, e
			}
			return verifiedRotationToken(tokens, g.remote, auth.UserID, g.routeID, secret)
		}
		return pickNewAPIGroupKey(tokens, account, g.group.ID, g.remote, auth.UserID, g.routeID)
	}
	for _, group := range groups {
		g := index[group.ID]
		protected[g.remote] = true
		token, e := pick(g)
		if e != nil {
			if err := fail(g, e); err != nil {
				return err
			}
			continue
		}
		if token.ID == 0 {
			missing = append(missing, g)
			continue
		}
		if err := adopt(g, token); err != nil {
			return err
		}
	}
	var createPause *subSyncPause
	rejections := map[int64]error{}
	if len(missing) > 0 {
		var profile newAPIUser
		if err := s.newAPICall(ctx, account, base, "GET", "/api/user/self", nil, &profile); err != nil {
			return err
		}
		if profile.ID != auth.UserID {
			return errors.New("站点会话身份变化，无法创建测试密钥")
		}
		var capacityRejection error
		attempted := false
		for _, g := range missing {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := subKeyName(account, g.group.ID)
			if capacityRejection != nil {
				rejections[g.group.ID] = capacityRejection
				continue
			}
			if _, err := s.newAPIGroupKeyCreateReady(ctx, account, base, job, g.group.ID, g.savedID, g.routeID, listedIDs); err != nil {
				if errors.Is(err, errNewAPIKeyCreatePending) {
					rejections[g.group.ID] = err
					continue
				}
				return err
			}
			e := s.newAPIProvisionGroupKey(ctx, account, base, job, name, g.remote, auth.UserID, used, protected)
			attempted = true
			if createPause = syncRatePause(e, waitingKeyCreate); createPause != nil {
				break
			}
			var remote *subRemoteError
			if errors.Is(e, errNewAPIGroupKeyCapacity) || (errors.As(e, &remote) && remote.tokenLimitReached) {
				capacityRejection = &subTestKeyError{"token_capacity", e.Error()}
				rejections[g.group.ID] = capacityRejection
				continue
			}
			if errors.As(e, &remote) && remote.Status >= 400 && remote.Status < 500 {
				rejections[g.group.ID] = &subTestKeyError{"create_failed", "创建分组 Key 失败：" + e.Error()}
				if remote.Status == 401 || remote.Status == 403 {
					return e
				}
			} else if e != nil && !errors.Is(e, errNewAPIKeyCreatePending) && !errors.Is(e, errNewAPIKeyCreateUnconfirmed) {
				return e
			} else {
				used++
			}
		}
		if attempted {
			tokens, _, err = read()
			if err != nil {
				return err
			}
		}
		for _, g := range missing {
			token, e := pick(g)
			if e != nil {
				if err := fail(g, e); err != nil {
					return err
				}
				continue
			}
			if token.ID == 0 {
				e := rejections[g.group.ID]
				if e == nil && createPause != nil {
					continue
				}
				if e == nil {
					e = &subTestKeyError{"create_failed", errNewAPIKeyCreateUnconfirmed.Error()}
				}
				if err := fail(g, e); err != nil {
					return err
				}
				continue
			}
			if err := adopt(g, token); err != nil {
				return err
			}
		}
	}
	var unsupported bool
	for offset := 0; offset < len(reveal); offset += 100 {
		chunk := reveal[offset:min(offset+100, len(reveal))]
		var decoded struct {
			Keys map[int64]string `json:"keys"`
		}
		if !unsupported {
			ids := make([]int64, 0, len(chunk))
			for _, g := range chunk {
				ids = append(ids, g.key.ID)
			}
			e := s.newAPICall(ctx, account, base, "POST", newAPIBatchKeyPath, map[string]any{"ids": ids}, &decoded)
			var remote *subRemoteError
			switch {
			case e == nil && decoded.Keys == nil:
				return errors.New("批量密钥响应无效")
			case e == nil:
			case errors.As(e, &remote) && (remote.Status == 404 || remote.Status == 405 || remote.Status == 501):
				unsupported = true
			default:
				return e
			}
		}
		for _, g := range chunk {
			if unsupported {
				var data struct {
					Key string `json:"key"`
				}
				e := s.newAPICall(ctx, account, base, "POST", fmt.Sprintf("/api/token/%d/key", g.key.ID), nil, &data)
				if e != nil {
					if pause := syncRatePause(e, "waiting_keys"); pause != nil {
						return pause
					}
					if err := fail(g, e); err != nil {
						return err
					}
					continue
				}
				g.key.Key = newAPIKeyValue(data.Key)
			} else {
				g.key.Key = newAPIKeyValue(decoded.Keys[g.key.ID])
			}
			if g.key.Key == "" {
				if err := fail(g, errors.New("站点未返回该组完整测试密钥")); err != nil {
					return err
				}
				continue
			}
			if err := save(g); err != nil {
				return err
			}
		}
	}
	if createPause != nil {
		return createPause
	}
	if manual {
		if message := subTestKeyFailureSummary(failures); message != "" {
			_, err := s.control.db.ExecContext(ctx, `UPDATE console_sub_accounts SET message=$3 WHERE id=$1 AND job_id=$2`, account, job, message)
			return err
		}
		return nil
	}
	return s.subFinishSyncKeys(ctx, account, job, failures)
}
