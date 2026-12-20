package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

func TestManagementCustomChannelsMergeAndFilter(t *testing.T) {
	channel := customChannel{ID: "manual-id", Multiplier: 0.025, Name: "手动渠道", Models: []string{"manual-model"},
		Checks: map[string]customChannelCheck{"manual-model": {Status: "success", CheckedAt: 42}}}
	in := managementQueryInput{CustomChannels: []customChannel{channel}, Imports: []subInstalledChannel{}}
	base := managementQueryFilters{GroupStatus: "all", AccountID: "__unassigned__", Model: "manual-model", Availability: "success"}
	assertRow := func(wantMembers, wantGroups int) managementQueryRow {
		t.Helper()
		rows, err := buildManagementQueryRows(in, base.Model, base.AccountID)
		if err != nil || len(rows) != 1 {
			t.Fatalf("want one merged row, got %d: %v", len(rows), err)
		}
		row := rows[0]
		if row.ID != "custom:manual-id" || row.Target.Name != channel.Name || row.Custom == nil ||
			row.Custom.RouteGroups != wantGroups || len(row.AccountIDs) != 0 || row.Selected == nil ||
			row.Selected.Result == nil || row.Selected.Result.Availability.Status != "success" {
			t.Fatalf("wrong merged row: %s", mustJSON(row))
		}
		members := 0
		if row.Configured != nil {
			members = len(row.Configured.Members)
		}
		if members != wantMembers {
			t.Fatalf("got %d members, want %d", members, wantMembers)
		}
		evidence := managementQueryEvidenceForFilters(in, rows, base, nil)
		for _, filter := range []struct {
			modify func(*managementQueryFilters)
			count  int
		}{
			{func(*managementQueryFilters) {}, 1},
			{func(f *managementQueryFilters) { f.Search = "manual-model" }, 1},
			{func(f *managementQueryFilters) { f.AccountID = "site" }, 0},
			{func(f *managementQueryFilters) { f.MaxRate = "0.025" }, 1},
			{func(f *managementQueryFilters) { f.MaxRate = "0.024" }, 0},
			{func(f *managementQueryFilters) { f.Model = "missing" }, 1},
		} {
			f := base
			filter.modify(&f)
			if got := filterManagementQueryRows(rows, f, evidence); len(got.Rows) != filter.count {
				t.Fatalf("wrong filtered result for %+v: %+v", f, got.Rows)
			}
		}
		return row
	}
	first := assertRow(1, 0)
	if len(managementEligibleRows([]managementQueryRow{first})) != 1 || !slices.Contains(managementPageModelCatalog(in, ""), "manual-model") {
		t.Fatal("unattached channel must be in model directory with a direct batch target")
	}

	extra, err := buildManagementQueryRows(in, "extra", "__unassigned__")
	if err != nil || len(extra) != 1 || extra[0].Selected == nil || extra[0].Selected.State != "idle" || len(channel.Models) != 1 {
		t.Fatal("specific unadvertised model missing or added to catalog")
	}
	facts := []managementGatewayFacts{}
	for i, engine := range []string{"codex", "gpt"} {
		id := fmt.Sprintf("s%d", i)
		p := customProvider(channel.ID)
		in.Channels = append(in.Channels, managementChannel{Engine: engine, subInstalledChannel: subInstalledChannel{
			SourceID: id, SourceName: id, Name: p, Provider: p, Models: []string{"manual-model"},
		}})
		facts = append(facts, managementGatewayFacts{Controls: map[string]any{"routing_digest": "v1"},
			Export: map[string]any{"routing": map[string]any{"groups": map[string]targetRouteGroup{"g": {Channels: []string{p}}}}}})
	}
	indexManagementCustomRoutes(in.CustomChannels, facts)
	assertRow(3, 2)
	copyID := configuredImportName(customProvider(channel.ID), "key1")
	in.Channels = append(in.Channels, managementChannel{subInstalledChannel: subInstalledChannel{SourceID: "s1", Provider: copyID, Models: []string{"manual-model"}}})
	in.Routes = map[string]managementQueryRoutes{"s1": {Data: []channelRoute{{Provider: copyID, OriginProvider: customProvider(channel.ID), KeyID: "key1"}}}}
	if managementRowJoined(assertRow(4, 2), in) != "joined" {
		t.Fatal("caller copy not counted")
	}
}

func TestManagementCustomChannelEpochPagingAndOwnerScope(t *testing.T) {
	s := managementHydrationFixture(t)
	db := s.control.db
	ctx := context.WithValue(context.Background(), managementListViewKey{}, true)
	prepareManagementRevisionsForTest(t, db)
	f := managementQueryFilters{GroupStatus: "all"}
	before, _, err := s.managementReadProof(ctx, db, "owner")
	if err != nil || before.Epochs["console_custom_channels"] == "" {
		t.Fatalf("manual channel epoch unavailable: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO console_custom_channels(owner,id,name,models,encrypted_definition)
		SELECT CASE WHEN i=27 THEN 'foreign' ELSE 'owner' END,'manual-'||i,'Manual '||i,'["model-manual"]','test-only'
		FROM generate_series(1,27) i`); err != nil {
		t.Fatal(err)
	}
	snapshot, err := s.readManagementQuerySnapshot(ctx, "owner", f, "", false)
	if err != nil || snapshot.Page.Total != 87 || snapshot.Page.Rows[0].Custom == nil || snapshot.Page.EligibleCount != 87 ||
		snapshot.Proof.Epochs["console_custom_channels"] == before.Epochs["console_custom_channels"] {
		t.Fatalf("manual channels missing from fresh page or batch count: total=%d eligible=%d err=%v", snapshot.Page.Total, snapshot.Page.EligibleCount, err)
	}
	if first := snapshot.Page.Rows[0]; first.Target.Billing == nil || first.Target.Billing.Source != "manual" || first.Target.Billing.Rate == nil || *first.Target.Billing.Rate != 1 || first.Custom.Multiplier != 1 {
		t.Fatal("manual rows must report the default rate")
	}
	if !s.rememberManagementPagingPlanMode("owner", f, snapshot, true) {
		t.Fatal("page directory was not retained")
	}
	next, retained, err := s.currentManagementPagingPage(ctx, "owner", f, snapshot.Page.NextCursor, false)
	if err != nil || !retained || len(next.Rows) != 25 || next.Rows[0].Custom == nil || next.Rows[1].Custom != nil {
		t.Fatalf("manual channel missing from retained second page: retained=%t err=%v", retained, err)
	}
	wire, err := encodeManagementColumnPage(next)
	raw, marshalErr := json.Marshal(wire)
	if err != nil || marshalErr != nil || !json.Valid(raw) || wire.Rows[0].Custom == nil {
		t.Fatalf("manual channel did not survive column encoding: %v, %v", err, marshalErr)
	}
	if _, err := db.Exec(`UPDATE console_custom_channels SET checks='{"model-manual":{"status":"error","checked_at":42}}' WHERE owner='owner'`); err != nil {
		t.Fatal(err)
	}
	after, _, err := s.managementReadProof(ctx, db, "owner")
	if err != nil || after.Epochs["console_custom_channels"] == snapshot.Proof.Epochs["console_custom_channels"] {
		t.Fatalf("updated detection results did not invalidate the previous page: %v", err)
	}
	if _, err := db.Exec(`UPDATE console_custom_channels SET multiplier=0.15 WHERE id='manual-1'`); err != nil {
		t.Fatal(err)
	}
	updated, _, err := s.managementReadProof(ctx, db, "owner")
	if err != nil || updated.Epochs["console_custom_channels"] == after.Epochs["console_custom_channels"] {
		t.Fatal("editing a multiplier must invalidate cached pages")
	}
	fast, err := s.readManagementQuerySnapshot(ctx, "owner", managementQueryFilters{GroupStatus: "all", Sort: "asc"}, "", false)
	if err != nil || fast.Page.Rows[0].Custom == nil || fast.Page.Rows[0].Custom.ID != "manual-1" || fast.Page.Rows[0].Custom.Multiplier != 0.15 || !slices.Contains(fast.Page.Rates, 0.15) {
		t.Fatalf("manual rate missing from sorted page or filter: %v", err)
	}
	foreign, err := s.readManagementQuerySnapshot(ctx, "foreign", f, "", false)
	if err != nil || foreign.Page.Total != 1 || foreign.Page.Rows[0].Custom == nil || foreign.Page.Rows[0].Custom.ID != "manual-27" {
		t.Fatalf("wrong owner scope: total=%d err=%v", foreign.Page.Total, err)
	}
}
