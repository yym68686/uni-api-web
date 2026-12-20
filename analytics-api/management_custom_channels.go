package main

// A persisted route group counts even when it has no calling Key assigned.
func indexManagementCustomRoutes(channels []customChannel, facts []managementGatewayFacts) {
	if len(channels) == 0 {
		return
	}
	index := make(map[string]*customChannel, len(channels))
	for i := range channels {
		channel := &channels[i]
		index[customProvider(channel.ID)] = channel
	}
	unknown := false
	for _, source := range facts {
		if _, supportsGroups := source.Controls["routing_digest"].(string); !supportsGroups {
			continue
		}
		if source.Export == nil {
			unknown = true
			continue
		}
		raw := source.Export["routing"]
		if raw == nil {
			continue
		}
		var doc struct {
			Groups map[string]targetRouteGroup `json:"groups"`
		}
		if decodeMap(raw, &doc) != nil || doc.Groups == nil {
			unknown = true
			continue
		}
		for _, group := range doc.Groups {
			for _, provider := range group.Channels {
				if channel := index[provider]; channel != nil {
					channel.RouteGroups++
				}
			}
		}
	}
	if unknown {
		for i := range channels {
			channels[i].RoutesUnknown = true
		}
	}
}

func managementCustomRow(channel *customChannel, row managementQueryRow, model string) managementQueryRow {
	row.ID = "custom:" + channel.ID
	row.Custom = channel
	row.Target.Name = channel.Name
	row.Target.Rate = channel.Multiplier
	row.Target.Billing = &subBilling{Source: "manual", Rate: &channel.Multiplier}
	row.Account = subAccount{Name: "未归属渠道", State: "idle", Targets: []subTarget{}}
	row.Target.Active, row.Target.State = true, "idle"
	row.AccountIDs = []string{}
	if row.Configured != nil {
		row.Configured.Name = channel.Name
	}

	names := append([]string{}, channel.Models...)
	if row.Configured != nil {
		names = append(names, row.Configured.Models...)
	}
	existing := make(map[string]managementQueryCheck, len(row.Checks))
	for _, check := range row.Checks {
		existing[check.Model] = check
		names = append(names, check.Model)
	}
	for name := range channel.Checks {
		names = append(names, name)
	}
	names = managementUnique(names)
	row.Checks = make([]managementQueryCheck, 0, len(names))
	row.Target.Models = []subModelResult{}
	for _, name := range names {
		check, found := existing[name]
		if !found {
			check = managementQueryCheck{subModelResult: subModelResult{Model: name, State: "idle"}}
		}
		if direct, ok := channel.Checks[name]; ok && !managementPending(check.State) && direct.CheckedAt >= managementCheckedAt(check) {
			check = managementQueryCheck{subModelResult: subModelResult{Model: name, State: "done", Message: direct.Message,
				Result: &subResult{Model: name, CheckedAt: direct.CheckedAt, Verdict: direct.Verdict,
					Availability: subProbe{Status: direct.Status, Message: direct.Message, Duration: direct.Duration},
					Quality:      subProbe{Status: "not_applicable"}}}}
		}
		row.Checks = append(row.Checks, check)
		row.Target.Models = append(row.Target.Models, check.subModelResult)
	}
	managementSelect(&row, model)
	return row
}
