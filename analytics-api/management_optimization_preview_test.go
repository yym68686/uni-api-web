package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestManagementOptimizationPreviewReadsTierEvidenceOnConsecutiveRequests(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	ctx := context.Background()
	// A missing legacy projection and an unsupported receipt must read the
	// current typed source without loading other models.
	now := time.Now().Unix()
	if _, err := s.control.db.Exec(`UPDATE console_sub_models
 SET result=jsonb_set(result,'{service_tiers}',jsonb_build_object(
 'fast',jsonb_build_object('status','supported','checked_at',$1::bigint),
 'ultrafast',jsonb_build_object('status','not_honored','checked_at',$1::bigint)))
 WHERE account_id='a' AND group_id=1 AND model='gpt-5.5'`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.control.db.Exec(`UPDATE console_sub_usage SET result='{"Input_Price":2.5,"output_price":3}' WHERE id='a-1-gpt-5.5';
 DELETE FROM console_management_model_signal WHERE group_id=2 AND model='gpt-5.5'`); err != nil {
		t.Fatal(err)
	}
	if _, compact, err := readManagementCompactRevision(ctx, s.control.db, "owner"); err != nil || compact {
		t.Fatal("fixture did not invalidate the global proof", compact, err)
	}
	token, err := s.control.newSession(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)
	handler := s.Handler()
	call := func(filters managementQueryFilters, total int) managementOptimizationResponse {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1/channel-management/optimization-preview?"+url.Values{"filters": {mustJSON(filters)}}.Encode(), nil)
		r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: token})
		r.Header.Set("Accept-Encoding", "br, gzip")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("preview returned %d, encoding=%q: %s\n%s", w.Code, w.Header().Get("Content-Encoding"), w.Body.String(), output.String())
		}
		reader, err := gzip.NewReader(w.Body)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		var preview managementOptimizationResponse
		if err := json.NewDecoder(reader).Decode(&preview); err != nil || preview.Total != total || len(preview.Rows) != total || preview.Filters != filters {
			t.Fatal("preview response was not complete and decodable", err, preview.Total, len(preview.Rows))
		}
		check := preview.Rows[0].Selected
		if check == nil || check.Result == nil || check.Result.ServiceTiers["fast"].Status != "supported" ||
			check.Result.ServiceTiers["ultrafast"].Status != "not_honored" ||
			check.Result.Availability.Usage == nil || check.Result.Availability.Usage.InputPrice == nil ||
			*check.Result.Availability.Usage.InputPrice != 2.5 ||
			preview.Rows[0].Target.SummaryModel != filters.Model {
			t.Fatal("preview omitted selected model or current receipt evidence", check)
		}
		for _, row := range preview.Rows {
			for _, model := range row.Target.Models {
				if model.Model == "extra-model" && model.Result != nil {
					t.Fatal("preview unexpectedly hydrated unrelated model evidence", row.ID)
				}
			}
		}
		return preview
	}
	filters := managementQueryFilters{GroupStatus: "available", Model: "gpt-5.5", Availability: "success"}
	first := call(filters, 61)
	second := call(filters, 61)
	if first.Revision != second.Revision || !reflect.DeepEqual(first.Rows, second.Rows) {
		t.Fatal("second read did not return the same consistent preview")
	}
	filters.Fast, filters.Ultrafast = "supported", "not_honored"
	call(filters, 1)
	logs := output.String()
	if strings.Count(logs, "management_typed_preview directory_models=183 evidence_models=122") != 3 ||
		strings.Contains(logs, "model_scoped=false") || strings.Contains(logs, "management_rows_read stage=page_models ") {
		t.Fatal("preview triggered an owner-wide evidence scan", logs)
	}
}

func TestManagementOptimizationPreviewKeepsSelectedProjectionAcrossLargeDirectory(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	// Match a full-site preview, not a 25-row display page: the directory is
	// compact when dictionary-packed, but exceeds the 8 MiB expanded SQL input
	// budget when all groups are hydrated together.
	if _, err := s.control.db.Exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,remote_key_id,active,state)
 SELECT 'a',g,'G'||g,'openai',g,true,'done' FROM generate_series(62,842) g;
 INSERT INTO console_sub_models(account_id,group_id,model,state,message,result)
 SELECT 'a',g,m,'done','model message',jsonb_build_object('model',m,'checked_at',g,
 'availability',jsonb_build_object('status','success','protocol','responses','model_match','match','response_model',m,'ttft_ms',123))
 FROM generate_series(1,842) g CROSS JOIN unnest(ARRAY['gpt-6.2-sol','gpt-6-astra']) m
 ON CONFLICT(account_id,group_id,model) DO NOTHING;
 INSERT INTO console_sub_models(account_id,group_id,model,state,message,result)
 SELECT 'a',g,'off-scope-'||m,'done','model message','{"availability":{"status":"success","ttft_ms":456}}'::jsonb
 FROM generate_series(1,842) g CROSS JOIN generate_series(1,240) m`); err != nil {
		t.Fatal(err)
	}
	session, err := s.control.newSession(context.Background(), "owner")
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)
	filters := managementQueryFilters{GroupStatus: "available", Model: "gpt-6.2-sol", Sort: "asc"}
	r := httptest.NewRequest(http.MethodGet, "/v1/channel-management/optimization-preview?"+url.Values{"filters": {mustJSON(filters)}}.Encode(), nil)
	r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: session})
	handler := s.Handler()
	var legacyBytes int
	call := func() managementOptimizationResponse {
		t.Helper()
		output.Reset()
		w := httptest.NewRecorder()
		started := time.Now()
		handler.ServeHTTP(w, r.Clone(r.Context()))
		var preview managementOptimizationResponse
		if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil || w.Code != 200 {
			t.Fatal("large preview failed", w.Code, err, output.String())
		}
		if len(preview.Rows) != 842 || preview.Total != 842 || preview.Filters != filters {
			t.Fatal("preview truncated or changed its scope", preview.Total, len(preview.Rows))
		}
		for _, row := range preview.Rows {
			if row.Selected == nil || row.Selected.Result == nil || row.Selected.Result.Availability.TTFT == nil || *row.Selected.Result.Availability.TTFT != 123 || row.Target.SummaryModel != filters.Model || len(row.Target.Models) < 242 {
				t.Fatal("selected evidence or complete metadata missing", row.ID)
			}
			for _, model := range row.Target.Models {
				if model.Model != filters.Model && model.Model != checkModel && model.Result != nil {
					t.Fatal("large preview fell back to off-scope model results", row.ID, model.Model)
				}
			}
		}
		t.Logf("large preview: groups=%d models>=%d bytes=%d elapsed=%s", len(preview.Rows), 842*242, w.Body.Len(), time.Since(started))
		legacyBytes = w.Body.Len()
		return preview
	}
	call()
	if strings.Contains(output.String(), "management_rows_read stage=page_models ") || strings.Count(output.String(), "management_selected_models ") != 34 {
		t.Fatal("large preview lost bounded selected-model reads", output.String())
	}
	if _, err := s.control.db.Exec(`UPDATE console_sub_models SET result=jsonb_set(result,'{service_tiers}',
 '{"fast":{"status":"supported","checked_at":1}}') WHERE group_id<=204 AND model='gpt-6.2-sol';
 UPDATE console_management_model_signal SET valid=false, service_tiers=NULL WHERE group_id<=204 AND model='gpt-6.2-sol'`); err != nil {
		t.Fatal(err)
	}
	preview := call()
	if strings.Contains(output.String(), "model_scoped=false") ||
		strings.Contains(output.String(), "management_rows_read stage=page_models ") ||
		strings.Count(output.String(), "management_rows_read stage=preview_selected_models ") != 34 ||
		!strings.Contains(output.String(), "evidence_models=1684 ") {
		t.Fatal("large preview lost bounded typed evidence reads", output.String())
	}
	if preview.Rows[0].Selected.Result.ServiceTiers["fast"].Status != "supported" {
		t.Fatal("large preview lost service-tier evidence")
	}
	compact := r.Clone(r.Context())
	compact.Header.Set(managementOptimizationViewHeader, managementOptimizationCompactView)
	wCompact := httptest.NewRecorder()
	compactAt := time.Now()
	handler.ServeHTTP(wCompact, compact)
	var slim managementOptimizationCompactResponse
	if err := json.Unmarshal(wCompact.Body.Bytes(), &slim); err != nil || wCompact.Code != 200 ||
		slim.Format != "management-optimization-preview-v2" || slim.Total != len(preview.Rows) ||
		slim.Revision != preview.Revision || slim.Owner != preview.Owner || slim.Filters != filters ||
		len(slim.Rows) != len(preview.Rows) || wCompact.Body.Len() >= legacyBytes/10 {
		t.Fatalf("compact preview lost data or failed size budget: status=%d bytes=%d total=%d err=%v", wCompact.Code, wCompact.Body.Len(), slim.Total, err)
	}
	for i, row := range slim.Rows {
		baseline := preview.Rows[i]
		if row.ID != baseline.ID || row.Account.ID != baseline.Account.ID || row.Target.GroupID != baseline.Target.GroupID {
			t.Fatal("compact preview lost ordered scope", row.ID)
		}
	}
	t.Logf("large compact preview: groups=%d bytes=%d legacy_bytes=%d elapsed=%s", slim.Total, wCompact.Body.Len(), legacyBytes, time.Since(compactAt))
	allModels := managementQueryFilters{GroupStatus: "available"}
	all := httptest.NewRequest(http.MethodGet, "/v1/channel-management/optimization-preview?"+url.Values{"filters": {mustJSON(allModels)}}.Encode(), nil)
	all.AddCookie(&http.Cookie{Name: "uni_console_session", Value: session})
	all.Header.Set(managementOptimizationViewHeader, managementOptimizationCompactView)
	output.Reset()
	wAll := httptest.NewRecorder()
	handler.ServeHTTP(wAll, all)
	var allPreview managementOptimizationCompactResponse
	if err := json.Unmarshal(wAll.Body.Bytes(), &allPreview); err != nil || wAll.Code != http.StatusOK || allPreview.Total != 842 ||
		allPreview.Filters != allModels || strings.Contains(output.String(), "stage=hydrate_models ") {
		t.Fatalf("all-model preview hydrated unbound groups or lost scope: status=%d total=%d err=%v", wAll.Code, allPreview.Total, err)
	}
	repairAt := time.Now()
	if n, err := repairManagementTierSignals(context.Background(), s.control.db); err != nil || n != 204 {
		t.Fatal("could not recover legacy tier rows at production cardinality", n, err)
	}
	t.Logf("large directory tier projection repair: rows=204 elapsed=%s", time.Since(repairAt))
	filtered := managementQueryFilters{GroupStatus: "all", Availability: "success"}
	refresh := httptest.NewRequest(http.MethodGet, "/v1/channel-management/query?"+url.Values{"filters": {mustJSON(filtered)}}.Encode(), nil)
	refresh.Header.Set("Accept", managementPageV3MediaType)
	refresh.Header.Set(managementListViewHeader, managementListViewV1)
	refresh.Header.Set("X-Console-Read-Trigger", "mount")
	refresh.AddCookie(&http.Cookie{Name: "uni_console_session", Value: session})
	output.Reset()
	w := httptest.NewRecorder()
	refreshAt := time.Now()
	handler.ServeHTTP(w, refresh)
	if logs := output.String(); w.Code != http.StatusOK ||
		!strings.Contains(logs, "compact_revision=true catalog_only=true ") ||
		!strings.Contains(logs, "stage=database_availability_groups ") ||
		!strings.Contains(logs, "rows=25 total=842 ") ||
		strings.Contains(logs, "stage=account_receipts query_ready") || strings.Contains(logs, "stage=receipt_signal_rows query_ready") {
		t.Fatalf("large cold list did not match the filtered groups via the fast path: %d\n%s", w.Code, logs)
	}
	t.Logf("large cold availability page: groups=842 models>=%d elapsed=%s", 842*242, time.Since(refreshAt))
}

func TestManagementCompactOptimizationHydratesBoundGroupsOnly(t *testing.T) {
	s := managementHydrationFixture(t)
	ctx := context.Background()
	view, err := s.readManagementDatabaseViewFrom(ctx, s.control.db, "owner", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	view.Input.Imports = []subInstalledChannel{{AccountID: "a", GroupID: 1}}
	view.Prices = []Price{{Model: "gpt-5.5", Input: 2, Output: 4, Verified: true}}
	rows := []managementQueryRow{
		{ID: "a:1", Account: subAccount{ID: "a"}, Target: subTarget{GroupID: 1}},
		{ID: "a:2", Account: subAccount{ID: "a"}, Target: subTarget{GroupID: 2}},
	}
	page := managementQueryPage{Rows: rows}
	compact := context.WithValue(ctx, managementCompactOptimizationKey{}, true)
	if err := s.hydrateManagementPageFrom(compact, s.control.db, "owner", &view, &page, managementQueryFilters{}); err != nil {
		t.Fatal(err)
	}
	preview := compactManagementOptimization(managementOptimizationResponse{managementSelectionResponse: managementSelectionResponse{Rows: page.Rows, Input: view.Input}})
	if preview.Total != 2 || len(preview.Input.Accounts[0].Targets) != 1 {
		t.Fatal("compact all-model preview lost scope or returned unrelated diagnostics")
	}
	checks := preview.Input.Accounts[0].Targets[0].Models
	if len(checks) != 3 {
		t.Fatal("bound group lost its custom model evidence", len(checks))
	}
	for _, check := range checks {
		if check.Result == nil || check.Result.Availability.TTFT == nil || *check.Result.Availability.TTFT != 123 {
			t.Fatal("bound group lost fresh diagnostics", check.Model)
		}
		usage := check.Result.Availability.Usage
		if check.Model == "gpt-5.5" && (usage == nil || usage.InputPrice == nil || *usage.InputPrice != 2) ||
			check.Model != "gpt-5.5" && usage != nil || check.Result.Quality.Usage != nil {
			t.Fatal("preview did not restrict receipt lookups to comparable availability checks", check.Model)
		}
	}
}

func TestManagementOptimizationPriceProbesPreserveComparisonFilters(t *testing.T) {
	result := func(id string) *subResult {
		return &subResult{Availability: subProbe{ID: id}, Quality: subProbe{ID: id + "-quality"}}
	}
	accounts := []subAccount{{Targets: []subTarget{
		{Result: result("legacy-astra"), Models: []subModelResult{
			{Model: "gpt-5.5-alias", Result: result("alias")},
			{Model: "unconfirmed", Result: result("unconfirmed")},
			{Model: "unpriced", Result: result("unpriced")},
		}},
		{Result: result("superseded-astra"), Models: []subModelResult{{Model: checkModel, State: "idle"}}},
	}}}
	prices := []Price{
		{Model: "gpt-5.5", Input: 2, Output: 4, Verified: true},
		{Model: checkModel, Input: 2, Output: 4, Verified: true},
		{Model: "unconfirmed", Source: "manual"},
		{Model: "unpriced", Source: "fact-discovered"},
	}
	for _, filter := range []string{"", "normal", "abnormal", "unconfirmed", "unconfirmed_match", "unconfirmed_mismatch"} {
		probes := managementOptimizationPriceProbes(accounts, prices, filter)
		unverified := filter == "unconfirmed_match" || filter == "unconfirmed_mismatch"
		want := 2
		if unverified {
			want++
		}
		if len(probes) != want || len(probes["alias"]) != 1 || len(probes["legacy-astra"]) != 1 || (len(probes["unconfirmed"]) != 0) != unverified {
			t.Fatalf("incorrect receipt scope for filter %q: %v", filter, probes)
		}
	}
}

func TestCompactManagementOptimizationKeepsAllBoundAndFingerprintGroups(t *testing.T) {
	targets := []subTarget{}
	for i := int64(1); i <= 6; i++ {
		targets = append(targets, subTarget{GroupID: i, Name: "group", Models: []subModelResult{{Model: "m", State: "done", Result: &subResult{CheckedAt: i}}}})
	}
	imported := subInstalledChannel{AccountID: "a", GroupID: 1}
	native := managementChannel{subInstalledChannel: subInstalledChannel{Kind: "configured", BindingStatus: "matched",
		BoundKeys: []subBoundKey{{AccountID: "a", GroupID: 2}, {AccountID: "a", GroupID: 3}}}}
	rowMember := managementChannel{subInstalledChannel: subInstalledChannel{AccountID: "a", GroupID: 4}}
	in := managementQueryInput{
		Accounts: []subAccount{{ID: "a", Name: "Site", Targets: targets}}, Channels: []managementChannel{native},
		Imports:      []subInstalledChannel{imported},
		Fingerprints: []managementFingerprintRecord{{fingerprintRecord: fingerprintRecord{fingerprintTarget: fingerprintTarget{Account: "a", Group: 5}}}},
	}
	preview := compactManagementOptimization(managementOptimizationResponse{managementSelectionResponse: managementSelectionResponse{
		Input: in, Rows: []managementQueryRow{
			{ID: "a:1", Account: in.Accounts[0], Target: targets[0]},
			{ID: "native", Configured: &managementQueryChannel{Members: []managementChannel{rowMember}}},
		},
	}})
	want := append(append([]subTarget{}, targets[:4]...), subTarget{GroupID: 5, Name: "group"})
	if !reflect.DeepEqual(preview.Input.Accounts[0].Targets, want) || len(in.Accounts[0].Targets) != 6 {
		t.Fatal("compact preview lost bound evidence, fingerprint labels, or mutated its snapshot")
	}
	if preview.Rows[0].Account.ID != "a" || preview.Rows[0].Target.GroupID != 1 ||
		!reflect.DeepEqual(preview.Rows[1].Configured.Members, []managementChannel{rowMember}) {
		t.Fatal("compact preview lost a site or configured row")
	}
}

func TestCompactOptimizationKeepsSelectedModelEvidenceAndUpstreamAliases(t *testing.T) {
	models := []subModelResult{{Model: "selected"}, {Model: "native-alias"}, {Model: "caller-alias"}, {Model: checkModel}, {Model: "unrelated"}}
	member := managementChannel{subInstalledChannel: subInstalledChannel{AccountID: "a", GroupID: 1, ModelMappings: map[string]string{"selected": "native-alias"}}}
	in := managementQueryInput{
		Accounts: []subAccount{{ID: "a", Targets: []subTarget{{GroupID: 1, Models: models}}}},
		Channels: []managementChannel{member},
		Routes: map[string]managementQueryRoutes{"source": {Data: []channelRoute{
			{Model: "selected", Upstream: "caller-alias"},
			{Model: "different", Upstream: "unrelated"},
		}}},
	}
	preview := compactManagementOptimization(managementOptimizationResponse{
		Filters:                     managementQueryFilters{Model: "selected"},
		managementSelectionResponse: managementSelectionResponse{Input: in},
	})
	if got := preview.Input.Accounts[0].Targets[0].Models; !reflect.DeepEqual(got, models[:4]) || models[4].Model != "unrelated" {
		t.Fatal("compact preview lost scoped evidence or changed the source snapshot", got)
	}
}

func TestManagementOptimizationPreviewDoesNotFallBackForUnrelatedLegacyEvidence(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	ctx := context.Background()
	// Model metadata and state remain in the directory, but this invalid
	// off-scope projection must not cause a global scan of full results.
	if _, err := s.control.db.Exec(`UPDATE console_management_model_signal SET valid=false WHERE model='extra-model'`); err != nil {
		t.Fatal(err)
	}
	if _, compact, err := readManagementCompactRevision(ctx, s.control.db, "owner"); err != nil || compact {
		t.Fatal("fixture did not disable the global compact proof", compact, err)
	}
	filters := managementQueryFilters{GroupStatus: "available", Model: "gpt-5.5", Availability: "success"}
	token, err := s.control.newSession(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)
	r := httptest.NewRequest(http.MethodGet, "/v1/channel-management/optimization-preview?"+url.Values{"filters": {mustJSON(filters)}}.Encode(), nil)
	r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: token})
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	var preview managementOptimizationResponse
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil || w.Code != 200 || len(preview.Rows) != 61 {
		t.Fatal("scoped preview failed", w.Code, err, len(preview.Rows), output.String())
	}
	logs := output.String()
	if !strings.Contains(logs, "compact_revision=false catalog_only=false model_scoped=true models=183 receipt_ids=244") || strings.Contains(logs, "model_scoped=false") {
		t.Fatal("preview fell back to an owner-wide evidence scan", logs)
	}
	for _, row := range preview.Rows {
		if row.Target.SummaryModel != filters.Model || row.Selected == nil || row.Selected.Result == nil ||
			row.Selected.Result.Availability.Usage == nil || row.Selected.Result.Availability.Usage.InputPrice == nil ||
			*row.Selected.Result.Availability.Usage.InputPrice != 2 {
			t.Fatal("preview lost selected receipt or full model metadata", row.ID)
		}
	}
}

func TestManagementOptimizationPreviewReadsFreshCompleteFilteredSnapshotWithoutExecuting(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	ctx := context.Background()
	filters := managementQueryFilters{GroupStatus: "available", Model: "gpt-5.5", Sort: "asc"}
	old, err := s.readManagementQuerySnapshot(ctx, "owner", filters, "", false)
	if err != nil {
		t.Fatal(err)
	}
	token := encodeManagementCursor(s.control.key, "owner", managementPageCursor{Version: 1, Revision: old.Page.Revision, Filter: tokenHash(mustJSON(filters))})
	if _, err := s.control.db.Exec(`UPDATE console_sub_models SET result=jsonb_set(result,'{availability,ttft_ms}','987') WHERE group_id=61 AND model='gpt-5.5';
 INSERT INTO console_sub_accounts(id,owner,name,base,email,encrypted_auth) VALUES('foreign','foreign','PRIVATE-SITE','https://foreign.test','private@example.test','');
 INSERT INTO console_sub_targets(account_id,group_id,name,platform,remote_key_id,active,state) VALUES('foreign',1,'PRIVATE-TARGET','openai',1,true,'done')`); err != nil {
		t.Fatal(err)
	}
	ownerToken, err := s.control.newSession(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	handler := s.Handler()
	call := func(path, session string, params url.Values) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1/channel-management/"+path+"?"+params.Encode(), nil)
		if session != "" {
			r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: session})
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("ETag") != "" {
			t.Fatal("preview acquired cache validators")
		}
		return w
	}
	params := url.Values{"filters": {mustJSON(filters)}}
	if got := call("optimization-preview", "", params); got.Code != http.StatusUnauthorized {
		t.Fatal("anonymous preview accepted", got.Code)
	}
	stale := url.Values{"filters": {mustJSON(filters)}, "selection": {token}}
	if got := call("query", ownerToken, stale); got.Code != http.StatusConflict {
		t.Fatal("batch detection's old selection fence weakened", got.Code)
	}
	response := call("optimization-preview", ownerToken, params)
	var preview managementOptimizationResponse
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil || response.Code != 200 {
		t.Fatal("fresh preview rejected after old page changed", response.Code, err, response.Body.String())
	}
	if preview.Format != "management-optimization-preview-v1" || preview.Owner != "owner" || preview.Filters != filters || preview.Revision == old.Page.Revision || preview.Total != 61 || len(preview.Rows) != 61 || len(preview.Eligible) != 61 {
		t.Fatal("preview did not read complete current filter scope", preview.Total, len(preview.Rows))
	}
	if strings.Contains(response.Body.String(), "PRIVATE") || strings.Contains(response.Body.String(), "private@example") || strings.Contains(response.Body.String(), "selection_token") {
		t.Fatal("preview exposed foreign data or execution permission")
	}
	full, err := s.readManagementQuerySnapshot(ctx, "owner", filters, "", true)
	if err != nil || len(full.Rows) != len(preview.Rows) {
		t.Fatal("complete evidence read failed", err)
	}
	for i, row := range preview.Rows {
		// Selected-model summaries intentionally omit other models' results.
		// The selected model and group-level capabilities must remain exact.
		other := full.Rows[i]
		if row.ID != other.ID || mustJSON(row.Selected) != mustJSON(other.Selected) || !reflect.DeepEqual(row.Target.ToolUse, other.Target.ToolUse) || !reflect.DeepEqual(row.Target.Compaction, other.Target.Compaction) || !reflect.DeepEqual(row.Target.QualityCheck, other.Target.QualityCheck) {
			t.Fatal("preview changed selected model or capability evidence", row.ID)
		}
	}
	found := false
	for _, row := range preview.Rows {
		if row.Target.GroupID == 61 {
			found = row.Selected != nil && row.Selected.Result != nil && row.Selected.Result.Availability.TTFT != nil && *row.Selected.Result.Availability.TTFT == 987
		}
	}
	if !found {
		t.Fatal("preview reused stale off-page model evidence")
	}
	filtered := filters
	filtered.Search = "G61"
	response = call("optimization-preview", ownerToken, url.Values{"filters": {mustJSON(filtered)}})
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil || response.Code != 200 || preview.Total != 1 || len(preview.Rows) != 1 || preview.Rows[0].Target.GroupID != 61 || preview.Filters != filtered {
		t.Fatal("preview lost requested filters", response.Code, err)
	}
	for _, invalid := range []url.Values{nil, {"filters": {"{}"}, "selection": {token}}, {"filters": {"{}"}, "cursor": {token}}, {"filters": {"{}", "{}"}}, {"filters": {`{"unknown":"x"}`}}} {
		if got := call("optimization-preview", ownerToken, invalid); got.Code != 400 {
			t.Fatal("preview accepted an execution token or invalid filter", got.Code)
		}
	}
	var count int
	if err := s.control.db.QueryRow(`SELECT (SELECT count(*) FROM console_sub_check_queue)+(SELECT count(*) FROM console_quality_group_links)+(SELECT count(*) FROM console_configured_channels)+(SELECT count(*) FROM console_control_snapshots)`).Scan(&count); err != nil || count != 0 {
		t.Fatal("preview persisted a job, route or derived state", count, err)
	}
}

func TestManagementOptimizationPreviewWithoutModelKeepsAllModelEvidence(t *testing.T) {
	s := managementHydrationFixture(t)
	ctx := context.Background()
	filters := managementQueryFilters{GroupStatus: "available"}
	preview, err := s.readManagementQuerySnapshotWithPreview(ctx, "owner", filters, "", false, false, true)
	if err != nil {
		t.Fatal(err)
	}
	full, err := s.readManagementQuerySnapshot(ctx, "owner", filters, "", true)
	if err != nil || preview.Page.Revision != full.Page.Revision || !reflect.DeepEqual(preview.Rows, full.Rows) || len(preview.Rows) != 61 {
		t.Fatal("all-model optimization preview lost off-page model evidence", err)
	}
}

func TestOptimizationRuleProjection(t *testing.T) {
	preview := managementOptimizationResponse{}
	preview.Input = managementQueryInput{
		Routes:       map[string]managementQueryRoutes{"s": {Data: []channelRoute{{Provider: "copy", OriginProvider: "native"}}, RequestCapabilities: map[string]map[string]bool{"copy": {"tool": true}}}},
		Imports:      []subInstalledChannel{{Kind: "configured", BindingStatus: "matched", SourceID: "s", Provider: "native", BoundKeys: []subBoundKey{{AccountID: "a", GroupID: 1}, {AccountID: "a", GroupID: 2}}}},
		Accounts:     []subAccount{{ID: "a", Targets: []subTarget{{GroupID: 1}, {GroupID: 2}, {GroupID: 3}}}},
		Checks:       []configuredCheck{{Source: "s", Provider: "native", Kind: "model"}, {Source: "s", Provider: "copy", Kind: "tool-use"}, {Source: "other", Provider: "native", Kind: "model"}, {Source: "other", Kind: "fast"}, {Source: directSource, Kind: "compaction"}},
		Fingerprints: []managementFingerprintRecord{{}},
	}
	preview.Prices = []Price{{}}
	got := optimizationRuleProjection(preview)
	if len(got.Input.Accounts) != 1 || len(got.Input.Accounts[0].Targets) != 2 || len(got.Input.Checks) != 4 || len(got.Prices) != 0 || len(got.Input.Fingerprints) != 0 {
		t.Fatal("rule scope")
	}
	preview.Filters.MinFingerprint = "80"
	preview.Filters.PriceStatus = "normal"
	got = optimizationRuleProjection(preview)
	if len(got.Input.Fingerprints) != 1 || len(got.Prices) != 1 || len(preview.Input.Accounts[0].Targets) != 3 {
		t.Fatal("lost filter evidence or modified snapshot")
	}
}
