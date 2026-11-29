package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"
)

type newAPITokenCapacityObservation struct {
	Base string `json:"base"`
	User int64  `json:"user"`
	Max  int    `json:"max"`
	Used int    `json:"used"`
}

type newAPITokenCapacity struct {
	limit, reserve int
	fullAt         *int
}

var errNewAPITestKeyCapacity = &subTestKeyError{"token_capacity", "等待令牌名额：站点账号已达到令牌数量上限，请在原站核对"}

func (c newAPITokenCapacity) detectionBlock(used int) error {
	if (c.fullAt != nil && used >= *c.fullAt) || (c.limit > 0 && used >= c.limit) {
		return errNewAPITestKeyCapacity
	}
	if c.limit > 0 && used >= c.limit-c.reserve {
		return &subTestKeyError{"token_capacity", "等待令牌名额：剩余令牌名额已预留给业务渠道，本次未创建测试 key"}
	}
	return nil
}

func (s *Service) readNewAPITokenCapacity(ctx context.Context, account, base string, user int64) (newAPITokenCapacity, error) {
	capacity := newAPITokenCapacity{reserve: 2}
	var raw []byte
	err := s.control.db.QueryRowContext(ctx, `SELECT probe_limits FROM console_sub_accounts
 WHERE id=$1 AND base=$2 AND provider_kind='newapi'`, account, base).Scan(&raw)
	if err != nil {
		return capacity, err
	}
	var saved struct {
		subProbeLimits
		Observed newAPITokenCapacityObservation `json:"newapi_token_capacity"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		return capacity, err
	}
	if saved.RoutingKeyReserve != nil {
		capacity.reserve = *saved.RoutingKeyReserve
	}
	if saved.TokenLimit != nil {
		capacity.limit = *saved.TokenLimit
	} else if saved.Observed.Base == base && saved.Observed.User == user {
		capacity.limit = saved.Observed.Max
		if capacity.limit <= 0 {
			capacity.fullAt = &saved.Observed.Used
		}
	}
	return capacity, nil
}

func (s *Service) rememberNewAPITokenCapacity(ctx context.Context, account, base string, user int64, used int, createErr error) bool {
	var remote *subRemoteError
	if !errors.As(createErr, &remote) || !remote.tokenLimitReached {
		return false
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	observation := newAPITokenCapacityObservation{Base: base, User: user, Max: remote.tokenLimit, Used: used}
	if _, err := s.control.db.ExecContext(saveCtx, `UPDATE console_sub_accounts
 SET probe_limits=jsonb_set(probe_limits,'{newapi_token_capacity}',$3::jsonb)
 WHERE id=$1 AND base=$2 AND provider_kind='newapi'`, account, base, mustJSON(observation)); err != nil {
		log.Printf("event=newapi_token_capacity_save_failed class=%s", databaseErrorClass(err))
	}
	return true
}
