package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"golang.org/x/sync/errgroup"
)

type optimizationFirstImport struct {
	Account string            `json:"account_id"`
	Group   int64             `json:"group_id"`
	Models  map[string]string `json:"models"` // Model to detected protocol.
}

type skippedOptimizationImport struct {
	Account string `json:"account_id"`
	Group   int64  `json:"group_id"`
	Reason  string `json:"reason"`
}

func (in *channelBatchInput) validateFirstImports(source string) error {
	var err error
	in.FirstImportKey, err = subRawKey(source, in.FirstImportKey)
	if err != nil || in.Part != "optimize" || len(in.FirstImports) == 0 {
		return errors.New("首次接入的目标 Key 无效")
	}
	groups := map[string]bool{}
	for _, item := range in.FirstImports {
		id := qualityGroupID(item.Account, item.Group)
		if item.Account == "" || item.Group <= 0 || groups[id] || len(item.Models) == 0 {
			return errors.New("首次接入分组无效或重复")
		}
		groups[id] = true
		for model, protocol := range item.Models {
			if _, ok := protocolSpec(protocol); !ok || !validProbeModel(model) || !validPublicModel(model) {
				return errors.New("首次接入的模型或协议无效")
			}
		}
	}
	return nil
}

// Account leases serialize first imports across sources, regular site imports,
// credential refresh and model detection. Acquire all leases before checking
// live bindings so a second import cannot slip between the check and restore.
func (s *Service) prepareOptimizationFirstImports(ctx context.Context, src controlSource, owner string, in channelBatchInput, snapshot retainedSnapshot) ([]retainedChannel, []skippedOptimizationImport, func(), error) {
	accounts := map[string]siteRoutingAccount{}
	release := func() {
		var group errgroup.Group
		group.SetLimit(4)
		for _, account := range accounts {
			group.Go(func() error { s.releaseSiteRoutingAccount(account); return nil })
		}
		_ = group.Wait()
	}
	accountIDs := []string{}
	for _, item := range in.FirstImports {
		accountIDs = append(accountIDs, item.Account)
	}
	slices.Sort(accountIDs)
	for _, id := range slices.Compact(accountIDs) {
		account, err := s.claimSiteRoutingAccount(ctx, owner, id, 125*time.Second)
		if err != nil {
			return nil, nil, release, errors.New("首次接入的站点账号不可读取或正在执行任务，请重新预览")
		}
		accounts[id] = account
	}
	if err := s.validateOptimizationFirstImports(ctx, src, owner, in, accounts); err != nil {
		return nil, nil, release, err
	}
	usedProviders := map[string]bool{}
	for _, channel := range snapshot.Channels {
		usedProviders[channel.Provider] = true
	}
	for _, item := range in.FirstImports {
		for _, name := range subProviderNames(item.Account, item.Group, in.FirstImportKey) {
			if usedProviders[name] {
				return nil, nil, release, errors.New("首次接入的渠道标识已存在，请重新预览")
			}
		}
	}
	// A site's key API can rotate its login token. Run different accounts in
	// parallel but keep every group of the same account sequential.
	indices := map[string][]int{}
	for i, item := range in.FirstImports {
		indices[item.Account] = append(indices[item.Account], i)
	}
	parts := make([][]retainedChannel, len(in.FirstImports))
	rateLimited := make([]bool, len(in.FirstImports))
	group, child := errgroup.WithContext(ctx)
	group.SetLimit(4)
	for id, indexes := range indices {
		group.Go(func() error {
			account := accounts[id]
			for _, i := range indexes {
				item := in.FirstImports[i]
				g, err := s.readSiteRoutingGroup(child, id, item.Group)
				if err != nil || !g.active {
					return fmt.Errorf("%s · 分组 %d 已不可用，请重新预览", account.name, item.Group)
				}
				key, _, err := s.prepareSiteRoutingKey(child, src, account, item.Group, g, item.Models)
				// A typed site 429 is local to credential preparation. The site
				// client still owns cooldowns; never retry this group in the batch.
				if subPlanRateLimit(err) {
					rateLimited[i] = true
					continue
				}
				if err != nil {
					return fmt.Errorf("%s · 分组 %d：%w", account.name, item.Group, err)
				}
				parts[i], err = firstImportChannels(item, in.FirstImportKey, account.base, key)
				if err != nil {
					return err
				}
				// A refresh may have persisted a different credential in the
				// account lease while provisioning the previous group.
				if i != indexes[len(indexes)-1] {
					if err := s.control.db.QueryRowContext(child, `SELECT encrypted_auth FROM console_sub_accounts WHERE id=$1 AND job_id=$2`, id, account.job).Scan(&account.auth); err != nil {
						return errors.New("账号状态已变化，请重新预览")
					}
				}
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, nil, release, err
	}
	channels := []retainedChannel{}
	skipped := []skippedOptimizationImport{}
	for i, batch := range parts {
		if rateLimited[i] {
			item := in.FirstImports[i]
			skipped = append(skipped, skippedOptimizationImport{item.Account, item.Group, "rate_limited"})
		}
		channels = append(channels, batch...)
	}
	for _, a := range accounts {
		var job string
		if err := s.control.db.QueryRowContext(ctx, `SELECT job_id FROM console_sub_accounts WHERE id=$1 AND owner=$2`, a.id, owner).Scan(&job); err != nil || job != a.job {
			return nil, nil, release, errors.New("首次接入已停止，请重新预览")
		}
	}
	return channels, skipped, release, nil
}

func (s *Service) validateOptimizationFirstImports(ctx context.Context, src controlSource, owner string, in channelBatchInput, accounts map[string]siteRoutingAccount) error {
	sources, err := s.readManagementSources(ctx)
	if err != nil {
		return errors.New("无法确认已有渠道接入，请重新预览")
	}
	facts := make([]managementGatewayFacts, len(sources))
	group, child := errgroup.WithContext(ctx)
	group.SetLimit(4)
	for i, source := range sources {
		group.Go(func() error {
			var err error
			facts[i], err = readManagementGatewayWithParts(child, source)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return errors.New("无法确认已有渠道接入，请重新预览")
	}
	keyFound := false
	for _, source := range facts {
		if source.Source.ID != src.ID {
			continue
		}
		if source.Revision != in.Revision || managementSourceIdentity(source.Source) != managementSourceIdentity(src) {
			return errors.New("目标来源配置已变化，请重新预览")
		}
		keyFound = slices.ContainsFunc(source.Keys, func(key managementGatewayKey) bool { return key.ID == in.FirstImportKey })
	}
	if !keyFound {
		return errors.New("目标 Key 已不可用，请重新预览")
	}
	tx, err := s.control.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return errors.New("无法核对最新检测结果，请重新预览")
	}
	defer tx.Rollback()
	bindings, err := s.managementBindingsFrom(ctx, tx, owner, facts)
	if err != nil {
		return errors.New("无法核对已有渠道接入，请重新预览")
	}
	refs, err := s.control.subChannelRefsForAccountFrom(ctx, tx, owner, "")
	if err != nil {
		return errors.New("无法核对已有渠道接入，请重新预览")
	}
	joined, err := optimizationJoinedGroups(managementQueryInput{Imports: bindings}, refs, facts)
	if err != nil {
		return err
	}
	prices, err := s.readManagementPricesFrom(ctx, tx)
	if err != nil {
		return errors.New("无法核对模型参考单价，请重新预览")
	}
	quality := map[string]sharedQuality{}
	for _, item := range in.FirstImports {
		name := accounts[item.Account].name
		if joined[qualityGroupID(item.Account, item.Group)] {
			return fmt.Errorf("%s · 分组 %d 已接入，请重新预览", name, item.Group)
		}
		shared, ok := quality[item.Account]
		if !ok {
			// The preview reads existing quality links. The account detail entry
			// point may backfill links, which is incompatible with this snapshot.
			shared, err = readSharedQualityProjectionFrom(ctx, tx, owner, item.Account, nil)
			if err != nil {
				log.Printf("optimization_first_import_quality_read_failed class=%s request_id=%s", databaseErrorClass(err), consoleRequestID(ctx))
				return fmt.Errorf("%s 的降智检测记录暂不可读，请重新预览", name)
			}
			quality[item.Account] = shared
		}
		if err := s.validateFirstImportEvidence(ctx, tx, owner, item, name, prices, shared); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return errors.New("无法核对最新检测结果，请重新预览")
	}
	return nil
}

func (s *Service) validateFirstImportEvidence(ctx context.Context, tx *sql.Tx, owner string, item optimizationFirstImport, name string, prices []Price, shared sharedQuality) error {
	account := []subAccount{{ID: item.Account}}
	readUsage := func(accounts []subAccount) error {
		probes := managementOptimizationPriceProbes(accounts, prices, "")
		return s.attachManagementSummaryProbesFrom(ctx, tx, owner, probes, nil)
	}
	if err := s.readSubAccountDetailsWithReadersFrom(ctx, tx, owner, item.Account, item.Group, "", true, true, account, nil, shared, nil, nil, true, readUsage); err != nil {
		log.Printf("optimization_first_import_evidence_read_failed class=%s request_id=%s", databaseErrorClass(err), consoleRequestID(ctx))
		return fmt.Errorf("%s · 分组 %d 的检测结果暂不可读，请重新预览", name, item.Group)
	}
	if len(account[0].Targets) != 1 {
		return fmt.Errorf("%s · 分组 %d 已不存在，请重新预览", name, item.Group)
	}
	target := &account[0].Targets[0]
	if !target.Active || target.KeyID == 0 {
		return fmt.Errorf("%s · %s 的分组或检测 Key 已不可用，请重新预览", name, target.Name)
	}
	if account[0].State == "queued" {
		return fmt.Errorf("%s · %s 正在等待检测，请重新预览", name, target.Name)
	}
	fps, err := s.control.readScopedManagementFingerprintsFrom(ctx, tx, owner, fingerprintTarget{Account: item.Account, Group: item.Group})
	if err != nil {
		return errors.New("无法核对模型指纹，请重新预览")
	}
	for model, protocol := range item.Models {
		if !firstImportModelHealthy(target, model, protocol, prices, fps) {
			return fmt.Errorf("%s · %s 的 %s 检测已变化或不满足首次接入条件，请重新预览", name, target.Name, model)
		}
	}
	return nil
}

func firstImportModelHealthy(target *subTarget, model, protocol string, prices []Price, fps []fingerprintRecord) bool {
	for _, check := range managementModelChecks(target) {
		if check.Model != model {
			continue
		}
		if check.State != "done" || check.Result == nil || !usableProtocolMoveEvidence(check.Result.Availability) ||
			check.Result.Availability.Protocol != protocol || (model == checkModel && managementQuality(target) == "fail") {
			return false
		}
		status, _ := managementPriceAssessment(check, prices)
		if status == "abnormal" {
			return false
		}
		if subToolUseSupportedModel(model) {
			if managementPending(target.ToolUseState) {
				return false
			}
			for _, tool := range managementToolModels(target.ToolUse) {
				if tool.Model == model && (managementPending(tool.State) || tool.Result != nil && (tool.Result.Status == "error" || tool.Result.Status == "unsupported")) {
					return false
				}
			}
		}
		if subCapabilityModel(model) {
			if c := target.Compaction; c != nil && c.Model == model && c.Status == "unsupported" && !managementPending(target.CompactionState) {
				return false
			}
		}
		for _, fingerprint := range fps {
			if fingerprint.Model != model || fingerprint.State != "done" {
				continue
			}
			var result struct {
				Status, Decision string
				Reference        string `json:"reference_commit"`
				UsedOutputs      int    `json:"used_outputs"`
			}
			if json.Unmarshal(fingerprint.Result, &result) == nil &&
				result.Reference == currentFingerprintCatalog().commit && result.Status == "mismatch" && result.Decision != "not_model" && result.UsedOutputs >= 3 {
				return false
			}
		}
		return true
	}
	return false
}

func firstImportChannels(item optimizationFirstImport, key, base string, routingKey siteRoutingKey) ([]retainedChannel, error) {
	models := make(map[string]string, len(item.Models))
	for model := range item.Models {
		models[model] = model
	}
	parts, err := partitionChannelModels(models, item.Models)
	if err != nil {
		return nil, err
	}
	root := subProviderName(item.Account, item.Group, key)
	document := routingKey.document(base)
	document["exclude_request_types"] = []string{}
	channels := make([]retainedChannel, 0, len(parts))
	for i, part := range parts {
		name := root
		if i > 0 {
			name = protocolProvider(root, part.Protocol)
		}
		channel, err := protocolChannel(retainedChannel{KeyID: key, Key: routingKey.secret}, document, name, part)
		if err != nil {
			return nil, err
		}
		channels = append(channels, channel)
	}
	return channels, nil
}

func appendFirstImportRoutes(snapshot *retainedSnapshot, key string, catalogs map[string][]batchCatalogRow, moves map[string][]routeMove, channels []retainedChannel) error {
	used := map[string]bool{}
	for _, channel := range snapshot.Channels {
		used[channel.Provider] = true
	}
	counts := map[string]int{}
	seen := map[string]bool{}
	for _, row := range catalogs[key] {
		used[row.Provider] = true
		id := row.Model + "\n" + row.Provider
		if !seen[id] {
			seen[id] = true
			counts[row.Model]++
		}
	}
	for _, channel := range channels {
		if used[channel.Provider] || channel.KeyID != key {
			return errors.New("首次接入的渠道已存在或 Key 已变化，请重新预览")
		}
		used[channel.Provider] = true
		snapshot.Channels = append(snapshot.Channels, channel)
		if channel.Base == subBindingSite(channel.Base)+"/v1/responses" {
			if snapshot.Settings == nil {
				snapshot.Settings = map[string]json.RawMessage{}
			}
			snapshot.Settings[channel.Provider] = json.RawMessage(`{"set":{"/preferences/service_tier_disabled/fast":true,"/preferences/service_tier_disabled/ultrafast":true}}`)
		}
		for _, model := range channel.Models {
			counts[model]++
			catalogs[key] = append(catalogs[key], batchCatalogRow{Provider: channel.Provider, Model: model, Upstream: model})
			moves[key] = append(moves[key], routeMove{Provider: channel.Provider, Model: model, Position: counts[model]})
		}
	}
	return nil
}
