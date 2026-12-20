package main

import (
	"bytes"
	"encoding/json"
	"slices"
)

type managementFingerprintRecord struct {
	fingerprintRecord
	UpdatedAt *int64 `json:"updated_at_ms,omitempty"`
}

type managementQueryRoutes struct {
	Data                  []channelRoute             `json:"data"`
	UnavailableKeys       []string                   `json:"unavailable_keys"`
	SnapshotConsistent    *bool                      `json:"snapshot_consistent,omitempty"`
	Revision              string                     `json:"revision,omitempty"`
	Manageable            bool                       `json:"manageable,omitempty"`
	BatchRevisions        bool                       `json:"batch_revisions,omitempty"`
	AtomicBatch           bool                       `json:"atomic_batch,omitempty"`
	OptimizeBatch         bool                       `json:"optimize_batch,omitempty"`
	OptimizeExtended      bool                       `json:"optimize_extended,omitempty"`
	OptimizeProtocolMoves bool                       `json:"optimize_protocol_moves,omitempty"`
	RequestCapabilities   map[string]map[string]bool `json:"request_capabilities,omitempty"`
	LegacyMigration       bool                       `json:"legacy_engine_migration,omitempty"`
}

func seedFingerprintModelOrder() []string {
	decoder := json.NewDecoder(bytes.NewReader(fingerprintModelsJSON))
	if _, err := decoder.Token(); err != nil {
		panic(err)
	}
	models := []string{}
	for decoder.More() {
		name, err := decoder.Token()
		if err != nil {
			panic(err)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			panic(err)
		}
		models = append(models, name.(string))
	}
	return models
}

func managementFingerprintKey(t fingerprintTarget) string {
	return mustJSON([]any{t.Source, t.Provider, t.Account, t.Group, t.Model})
}

func managementFingerprintAt(record managementFingerprintRecord) int64 {
	if record.UpdatedAt != nil {
		return *record.UpdatedAt
	}
	return managementRawAt(record.Result) * 1000
}

func managementSharedFingerprints(in managementQueryInput) map[string]managementFingerprintRecord {
	index := map[string]managementFingerprintRecord{}
	for _, record := range in.Fingerprints {
		index[managementFingerprintKey(record.fingerprintTarget)] = record
	}
	imports := map[string][]subInstalledChannel{}
	for _, channel := range in.Imports {
		if channel.Kind == "configured" || channel.SiteAddressMismatch ||
			slices.Contains(in.UnavailableImports, channel.SourceID) || slices.Contains(in.UnavailableImports, channel.SourceName) {
			continue
		}
		id := qualityChannelID(channel.SourceID, channel.Provider)
		imports[id] = append(imports[id], channel)
	}
	type group struct {
		keys    map[string]bool
		records []managementFingerprintRecord
	}
	groups := map[string]*group{}
	groupOrder := []string{}
	for _, member := range in.Channels {
		if member.ProbeFingerprint == "" || slices.Contains(in.UnavailableSources, member.SourceID) || slices.Contains(in.UnavailableSources, member.SourceName) {
			continue
		}
		copies := imports[qualityChannelID(member.SourceID, member.Provider)]
		identities := map[string]bool{}
		for _, copy := range copies {
			identities[qualityGroupID(copy.AccountID, copy.GroupID)] = true
		}
		if len(identities) > 1 {
			continue
		}
		selected := member
		if len(copies) > 0 {
			selected.subInstalledChannel = copies[0]
		}
		bound := managementBoundGroups(selected)
		unique := []subBoundKey{}
		seen := map[string]bool{}
		for _, key := range bound {
			id := qualityGroupID(key.AccountID, key.GroupID)
			if key.AccountID != "" && key.GroupID > 0 && !seen[id] {
				seen[id] = true
				unique = append(unique, key)
			}
		}
		if len(unique) != 1 {
			continue
		}
		binding := unique[0]
		for _, model := range member.Models {
			if managementUpstream(member, model) != model || len(copies) > 0 && (!slices.Contains(selected.Models, model) || managementUpstream(selected, model) != model) {
				continue
			}
			sourceKey := managementFingerprintKey(fingerprintTarget{Source: member.SourceID, Provider: member.Provider, Model: model})
			groupKey := managementFingerprintKey(fingerprintTarget{Account: binding.AccountID, Group: binding.GroupID, Model: model})
			g := groups[groupKey]
			if g == nil {
				g = &group{keys: map[string]bool{groupKey: true}}
				if site, exists := index[groupKey]; exists {
					g.records = append(g.records, site)
				}
				groups[groupKey] = g
				groupOrder = append(groupOrder, groupKey)
			}
			g.keys[sourceKey] = true
			if record, exists := index[sourceKey]; exists {
				record.fencePrevious(member.ProbeFingerprint)
				index[sourceKey] = record
				if record.State != "done" || record.Revision == member.ProbeFingerprint {
					g.records = append(g.records, record)
				} else {
					delete(index, sourceKey)
				}
			}
		}
	}
	for _, key := range groupOrder {
		g := groups[key]
		if len(g.records) == 0 {
			continue
		}
		latest := g.records[0]
		for _, record := range g.records[1:] {
			if managementPending(record.State) && !managementPending(latest.State) || managementPending(record.State) == managementPending(latest.State) && managementFingerprintAt(record) > managementFingerprintAt(latest) {
				latest = record
			}
		}
		for key := range g.keys {
			index[key] = latest
		}
	}
	return index
}

type managementFingerprintEntry struct {
	Target fingerprintTarget            `json:"target"`
	Record *managementFingerprintRecord `json:"record,omitempty"`
}

func managementRowFingerprints(entries []managementFingerprintEntry) []string {
	statuses := []string{}
	for _, entry := range entries {
		status := "untested"
		if record := entry.Record; record != nil {
			status = record.State
			if status == "done" {
				var result struct {
					Status string `json:"status"`
				}
				_ = json.Unmarshal(record.Result, &result)
				status = result.Status
				if status == "" {
					status = "error"
				}
			}
		}
		statuses = append(statuses, status)
	}
	return statuses
}

// Use the completed or retained verdict shown in the probability column.
// On a multi-model summary, any model in the row can satisfy the minimum.
func managementFingerprintProbability(record *managementFingerprintRecord) (float64, bool) {
	if record == nil {
		return 0, false
	}
	type verdict struct {
		Status      string   `json:"status"`
		Probability *float64 `json:"probability"`
	}
	var result verdict
	if record.State != "done" || json.Unmarshal(record.Result, &result) != nil ||
		(result.Status != "match" && result.Status != "mismatch") {
		result = verdict{}
		if json.Unmarshal(record.PreviousResult, &result) != nil {
			return 0, false
		}
	}
	if (result.Status != "match" && result.Status != "mismatch") || result.Probability == nil || *result.Probability < 0 || *result.Probability > 1 {
		return 0, false
	}
	return *result.Probability, true
}

func managementRowFingerprintEntries(row managementQueryRow, index map[string]managementFingerprintRecord, model string) []managementFingerprintEntry {
	catalog := currentFingerprintCatalog()
	models := catalog.names
	if model != "" {
		models = []string{model}
	}
	entries := []managementFingerprintEntry{}
	for _, name := range models {
		if _, ok := catalog.models[name]; !ok {
			continue
		}
		target := fingerprintTarget{Model: name}
		if row.Account.ID != "" {
			target.Account, target.Group = row.Account.ID, row.Target.GroupID
		} else if row.Configured != nil && len(row.Configured.Members) > 0 {
			member := row.Configured.Members[0]
			for _, candidate := range row.Configured.Members {
				if slices.Contains(candidate.Models, name) {
					member = candidate
					break
				}
			}
			target.Source, target.Provider = member.SourceID, member.Provider
		} else {
			continue
		}
		key := managementFingerprintKey(target)
		record, exists := index[key]
		if exists && target.Source != "" && managementFingerprintKey(record.fingerprintTarget) == key && row.Configured != nil {
			for _, member := range row.Configured.Members {
				if member.SourceID == target.Source && member.Provider == target.Provider {
					record.fencePrevious(member.ProbeFingerprint)
					if record.State == "done" && member.ProbeFingerprint != record.Revision {
						exists = false
					}
				}
			}
		}
		entry := managementFingerprintEntry{Target: target}
		if exists {
			entry.Record = &record
		}
		entries = append(entries, entry)
	}
	return entries
}

func managementRowJoined(row managementQueryRow, in managementQueryInput) string {
	if row.Custom != nil {
		unknown := row.Custom.RoutesUnknown || len(in.UnavailableImports) > 0 || len(in.UnavailableSources) > 0
		for _, routes := range in.Routes {
			for _, r := range routes.Data {
				if r.KeyID != "" && (r.OriginProvider == customProvider(row.Custom.ID) || r.Provider == customProvider(row.Custom.ID)) {
					return "joined"
				}
			}
			unknown = unknown || len(routes.UnavailableKeys) > 0 || routes.SnapshotConsistent != nil && !*routes.SnapshotConsistent
		}
		if unknown || row.Custom.RouteGroups > 0 {
			return "unknown"
		}
		return "unjoined"
	}
	if in.Imports == nil {
		return "unknown"
	}
	members := []managementChannel{}
	if row.Configured != nil {
		members = row.Configured.Members
	} else {
		for _, channel := range in.Imports {
			member := managementChannel{subInstalledChannel: channel}
			for _, group := range managementBoundGroups(member) {
				if group.AccountID == row.Account.ID && group.GroupID == row.Target.GroupID {
					members = append(members, member)
					break
				}
			}
		}
	}
	for _, member := range members {
		if member.Kind != "configured" && member.KeyID != "" && len(member.Models) > 0 {
			return "joined"
		}
	}
	unknown := len(in.UnavailableImports) > 0
	for _, member := range members {
		if member.SourceID == directSource {
			continue
		}
		routes, exists := in.Routes[member.SourceID]
		for _, route := range routes.Data {
			if route.KeyID != "" && (route.Provider == member.Provider || route.OriginProvider == member.Provider) {
				return "joined"
			}
		}
		unknown = unknown || !exists || len(routes.UnavailableKeys) > 0 || routes.SnapshotConsistent != nil && !*routes.SnapshotConsistent
	}
	if unknown {
		return "unknown"
	}
	return "unjoined"
}

func managementQueryEvidence(in managementQueryInput, rows []managementQueryRow, model string, prices []Price) managementFilterEvidence {
	return managementQueryEvidenceForFilters(in, rows, managementQueryFilters{Model: model}, prices)
}

func managementQueryEvidenceForFilters(in managementQueryInput, rows []managementQueryRow, filters managementQueryFilters, prices []Price) managementFilterEvidence {
	index := managementSharedFingerprints(in)
	evidence := managementFilterEvidence{Prices: prices, FingerprintReady: in.FingerprintReady, Fingerprints: map[string][]string{}, Joined: map[string]string{}}
	if in.FingerprintReady && filters.MinFingerprint != "" {
		evidence.FingerprintProbability = make(map[string]float64)
	}
	for _, row := range rows {
		entries := managementRowFingerprintEntries(row, index, filters.Model)
		evidence.Fingerprints[row.ID] = managementRowFingerprints(entries)
		if evidence.FingerprintProbability != nil {
			for _, entry := range entries {
				if probability, ok := managementFingerprintProbability(entry.Record); ok && probability >= evidence.FingerprintProbability[row.ID] {
					evidence.FingerprintProbability[row.ID] = probability
				}
			}
		}
		evidence.Joined[row.ID] = managementRowJoined(row, in)
	}
	return evidence
}
