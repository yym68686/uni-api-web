package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestManagementPagingDirectoryMatchesFullReadAndRejectsChangedEvidence(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	ctx := context.Background()
	for _, model := range []string{"", "gpt-5.5", "extra-model"} {
		f := managementQueryFilters{GroupStatus: "all", Model: model, Sort: "asc"}
		first, err := s.readManagementQuerySnapshot(ctx, "owner", f, "", false)
		if err != nil {
			t.Fatal(err)
		}
		s.rememberManagementPagingPlan("owner", f, first)
		stored := s.managementComputed.pages[managementPagingKey("owner", f)]
		if first.Filtered == nil {
			t.Fatal("snapshot discarded evaluated rows")
		}
		previous := &Service{}
		recomputed := first
		recomputed.Filtered = nil
		previous.rememberManagementPagingPlan("owner", f, recomputed)
		if mustJSON(stored) != mustJSON(previous.managementComputed.pages[managementPagingKey("owner", f)]) {
			t.Fatal("hydrated snapshot changed retained ordering or proof")
		}
		if len(stored.Plan) == 0 || stored.Bytes != len(stored.Plan) {
			t.Fatal("directory not bounded")
		}
		var plan managementPagingPlan
		if err = json.Unmarshal(stored.Plan, &plan); err != nil {
			t.Fatal(err)
		}
		for _, a := range plan.Input.Accounts {
			for _, group := range a.Targets {
				if group.Models != nil {
					t.Fatal("all-model payload retained")
				}
			}
		}
		cursor := first.Page.NextCursor
		for cursor != "" {
			before := time.Now()
			got, ok, err := s.currentManagementPagingPage(ctx, "owner", f, cursor, false)
			elapsed := time.Since(before)
			if err != nil || !ok {
				t.Fatal("fresh directory missed", err)
			}
			before = time.Now()
			full, err := s.readManagementQuerySnapshot(ctx, "owner", f, cursor, false)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("model=%q offset=%d directory=%s full=%s bytes=%d", model, got.Offset, elapsed, time.Since(before), stored.Bytes)
			got.ReadAtMS = full.Page.ReadAtMS
			want := managementPageResponse{Owner: "owner", managementQueryPage: full.Page, Accounts: managementAccountHeaders(full.View.Input.Accounts), Context: managementContextForPage(full.View, full.Page, f.Model), SelectionToken: encodeManagementCursor(s.control.key, "owner", managementPageCursor{Version: 1, Revision: full.Page.Revision, Filter: tokenHash(mustJSON(f))})}
			if mustJSON(got) != mustJSON(want) {
				t.Fatal("page lost complete fields/facets or ordering", model, got.Offset)
			}
			cursor = got.NextCursor
		}
		if _, ok, err := s.currentManagementPagingPage(ctx, "foreign", f, first.Page.NextCursor, false); err != nil || ok {
			t.Fatal("foreign directory exposed")
		}
		// Requests decode their own copy; concurrent hydration cannot mutate the
		// shared directory or leak rows from another page.
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if got, ok, err := s.currentManagementPagingPage(ctx, "owner", f, first.Page.NextCursor, false); err != nil || !ok || got.Offset != 25 {
					t.Error("parallel page", err)
				}
			}()
		}
		wg.Wait()
		if string(s.managementComputed.pages[managementPagingKey("owner", f)].Plan) != string(stored.Plan) {
			t.Fatal("shared plan mutated")
		}
		if _, err = s.control.db.Exec(`UPDATE console_sub_models SET message=message||'changed' WHERE group_id=61 AND model='extra-model'`); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := s.currentManagementPagingPage(ctx, "owner", f, first.Page.NextCursor, false); err != nil || ok {
			t.Fatal("off-page changed evidence reused", err)
		}
	}
}

func TestManagementPagingResetWarmRetainsCurrentFirstAndDeepPage(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	ctx := context.Background()
	f := managementResetFilters
	key := managementPageComputedKey(ctx, "owner", f, "")
	if rebuilt, err := s.warmManagementResetPlanIfNeeded(ctx, "owner"); !rebuilt || err != nil {
		t.Fatal("reset warm did not build an initial directory", rebuilt, err)
	}
	first, ok, err := s.currentComputedManagementPage(ctx, "owner", key)
	if err != nil || !ok || first.Offset != 0 || first.SelectionToken == "" || first.Total != 61 {
		t.Fatal("canonical reset page missing", first.Offset, first.Total, ok, err)
	}
	second, ok, err := s.currentManagementPagingPage(ctx, "owner", f, first.NextCursor, true)
	if err != nil || !ok || second.Offset != 25 || second.Total != first.Total || second.Revision != first.Revision {
		t.Fatal("next page did not reuse current warm directory", second.Offset, ok, err)
	}
	third, ok, err := s.currentManagementPagingPage(ctx, "owner", f, second.NextCursor, true)
	if err != nil || !ok || third.Offset != 50 || len(third.Rows) != 11 {
		t.Fatal("last page did not reuse current warm directory", third.Offset, ok, err)
	}
	if rebuilt, err := s.warmManagementResetPlanIfNeeded(ctx, "owner"); rebuilt || err != nil {
		t.Fatal("unchanged reset directory was rebuilt", rebuilt, err)
	}
	if _, err := s.control.db.Exec(`UPDATE console_sub_targets SET state='error' WHERE account_id='a' AND group_id=61`); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.currentComputedManagementPage(ctx, "owner", key); ok || err != nil {
		t.Fatal("stale reset response returned as current", ok, err)
	}
	if rebuilt, err := s.warmManagementResetPlanIfNeeded(ctx, "owner"); !rebuilt || err != nil {
		t.Fatal("changed reset directory was not rebuilt", rebuilt, err)
	}
	now, ok, err := s.currentComputedManagementPage(ctx, "owner", key)
	if err != nil || !ok || now.Revision == first.Revision || now.EligibleCount != first.EligibleCount-1 {
		t.Fatal("warm reset missed committed update", ok, err)
	}
}

func TestManagementListPagingDirectoriesDoNotEvictEachOther(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	ctx := context.WithValue(context.Background(), managementListViewKey{}, true)
	defaultFirst, err := s.readManagementQuerySnapshot(ctx, "owner", managementResetFilters, "", false)
	if err != nil || !s.rememberManagementPagingPlanMode("owner", managementResetFilters, defaultFirst, true) {
		t.Fatal("default list directory not retained", err)
	}
	filter := managementQueryFilters{GroupStatus: "all", Availability: "success"}
	filtered, err := s.readManagementQuerySnapshot(ctx, "owner", filter, "", false)
	if err != nil || !s.rememberManagementPagingPlanMode("owner", filter, filtered, true) {
		t.Fatal("filtered list directory not retained", err)
	}
	if _, ok := s.managementPaging.get(managementPagingKey("owner", managementResetFilters)); !ok {
		t.Fatal("filtered directory evicted the independently budgeted reset directory")
	}
	if _, ok := s.managementPaging.get(managementPagingKey("owner", filter)); !ok {
		t.Fatal("filtered directory was not retained")
	}
	before := s.managementPaging.bytes
	if _, ok := s.managementPaging.get(managementPagingKey("owner", filter)); !ok ||
		s.managementPaging.bytes != before || len(s.managementPaging.data) != 1 {
		t.Fatal("identical directory inputs were not shared")
	}
	page, ok, err := s.currentManagementPagingPage(ctx, "owner", managementResetFilters, defaultFirst.Page.NextCursor, false)
	if err != nil || !ok || page.Offset != managementPageSize {
		t.Fatal("reset page did not remain navigable after filter admission", ok, err)
	}
	if got := managementPagingKey("owner", filter); got == managementPagingKey("owner", managementResetFilters) {
		t.Fatal("distinct filters collided")
	}
}

func TestManagementListPagingStoreSeparatesResetMaintenanceEviction(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	ctx := context.WithValue(context.Background(), managementListViewKey{}, true)
	reset, err := s.readManagementQuerySnapshot(ctx, "owner", managementResetFilters, "", false)
	if err != nil || !s.rememberManagementPagingPlanMode("owner", managementResetFilters, reset, true) {
		t.Fatal("reset directory not retained", err)
	}
	for i := range managementPagingEntries {
		owner := fmt.Sprintf("owner-%d", i)
		entry := managementComputedPage{ListPlan: &managementListPagingPlan{page: reset.Page, rows: []managementPagingRow{{ID: owner}}}, Bytes: 1024}
		if stored, _ := s.managementPaging.put(managementPagingKey(owner, managementQueryFilters{GroupStatus: "all"}), owner, &managementFreshProof{Stamp: owner}, entry, []byte("{}"), false); !stored {
			t.Fatal("interactive directory admission failed", i)
		}
	}
	if _, exists := s.managementPaging.get(managementPagingKey("owner", managementResetFilters)); exists {
		t.Fatal("interactive directories should take priority")
	}
	if _, err := s.warmManagementResetPlanIfNeeded(ctx, "owner"); err != nil {
		t.Fatal("reset warmer could not read its separate directory", err)
	}
	for i := range managementPagingEntries {
		if _, ok := s.managementPaging.get(managementPagingKey(fmt.Sprintf("owner-%d", i), managementQueryFilters{GroupStatus: "all"})); !ok {
			t.Fatal("warming reset evicted a user filter directory", i)
		}
	}
}

func TestManagementListPagingRehydratesConfiguredRowsFromCurrentInput(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	ctx := context.WithValue(context.Background(), managementListViewKey{}, true)
	view := managementDatabaseView{ProjectedModels: true, Input: managementQueryInput{
		Accounts: []subAccount{{ID: "a", Targets: []subTarget{{GroupID: 1, Name: "site", Platform: "openai", Models: []subModelResult{}}}}},
		Channels: []managementChannel{{subInstalledChannel: subInstalledChannel{SourceID: "source", Provider: "provider", Kind: "configured", AccountID: "a", GroupID: 1, Models: []string{"alias"}, ModelMappings: map[string]string{"alias": "gpt-5.5"}}, Engine: "gpt", AccountIDs: []string{"a"}}},
	}}
	f := managementQueryFilters{GroupStatus: "all"}
	rows, err := buildManagementQueryRows(view.Input, f.Model, f.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	filtered := filterManagementQueryRows(rows, f, managementQueryEvidence(view.Input, rows, f.Model, nil))
	page, err := buildManagementQueryPageFromRows(view.Input, rows, f, managementQueryEvidence(view.Input, rows, f.Model, nil), "owner", s.control.key, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	snapshot := managementQuerySnapshot{View: view, Page: page, Rows: rows, Filtered: &filtered, Proof: &managementFreshProof{}}
	// Reuse the fully fenced fixture proof after the custom public row is added.
	proof, _, err := s.managementReadProof(ctx, s.control.db, "owner")
	if err != nil {
		t.Fatal(err)
	}
	snapshot.Proof = &proof
	if !s.rememberManagementPagingPlanMode("owner", f, snapshot, true) {
		t.Fatal("configured page not retained")
	}
	recovered, ok, err := s.currentManagementPagingPage(ctx, "owner", f, "", false)
	if err != nil || !ok || len(recovered.Rows) != 2 || recovered.Rows[1].Configured == nil || recovered.Rows[1].ID != "configured:source:provider" {
		t.Fatal("configured row lost on a retained page", ok, err)
	}
}

func TestManagementPagingResetDirectorySurvivesFirstPageTimeout(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	ctx := context.Background()
	snapshot, err := s.readManagementResetDirectory(ctx, "owner")
	if err != nil || len(snapshot.Page.Rows) != 25 || snapshot.Page.NextCursor == "" {
		t.Fatal("reset directory could not be evaluated", err)
	}
	rebuilt, err := s.retainAndWarmManagementResetDirectory(ctx, "owner", snapshot,
		func(context.Context, string, managementQueryFilters, string, bool) (managementPageResponse, bool, error) {
			return managementPageResponse{}, false, context.DeadlineExceeded
		})
	if !rebuilt || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("optional timeout lost the verified directory", rebuilt, err)
	}
	key := managementPageComputedKey(ctx, "owner", managementResetFilters, "")
	if _, exists := s.managementComputed.get(key); exists {
		t.Fatal("incomplete first page entered the response cache")
	}
	second, ok, err := s.currentManagementPagingPage(ctx, "owner", managementResetFilters, snapshot.Page.NextCursor, false)
	if err != nil || !ok || second.Offset != 25 || second.Revision != snapshot.Page.Revision {
		t.Fatal("deep page could not use the retained directory", ok, err)
	}
	if rebuilt, err = s.warmManagementResetPlanIfNeeded(ctx, "owner"); rebuilt || err != nil {
		t.Fatal("retry should hydrate only the missing first page", rebuilt, err)
	}
	if _, exists := s.managementComputed.get(key); !exists {
		t.Fatal("optional first page was not retained when it recovered")
	}
}

func TestManagementDisplayWarmYieldsToForeground(t *testing.T) {
	s := &Service{}
	ctx, cancel := s.interruptibleManagementWarm(context.Background(), time.Second)
	defer cancel()
	s.managementReaders.Add(1)
	select {
	case <-ctx.Done():
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatal("warm ran until deadline", ctx.Err())
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("warm did not yield")
	}
}

func TestManagementPagingCanonicalizesCursorForFirstPage(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	ctx := context.Background()
	filters := managementQueryFilters{GroupStatus: "all", Model: "gpt-5.5", Sort: "asc"}
	first, err := s.readManagementQuerySnapshot(ctx, "owner", filters, "", false)
	if err != nil {
		t.Fatal(err)
	}
	s.rememberManagementPagingPlan("owner", filters, first)
	firstCursor := encodeManagementCursor(s.control.key, "owner", managementPageCursor{
		Version:  1,
		Offset:   0,
		Revision: first.Page.Revision,
		Filter:   tokenHash(mustJSON(filters)),
	})
	page, ok, err := s.currentManagementPagingPage(ctx, "owner", filters, firstCursor, false)
	if err != nil || !ok || page.Offset != 0 {
		t.Fatal("first page cursor was not accepted", err, ok, page.Offset)
	}
	canonical := managementComputedKey("owner", filters, "")
	if _, ok, err := s.currentComputedManagementPage(ctx, "owner", canonical); err != nil || !ok {
		t.Fatal("cursor-first page was not retained under the initial-page key", err, ok)
	}
	refreshKey := managementComputedKey("owner", filters, firstCursor+"\x00refresh")
	if _, ok, _ := s.currentComputedManagementPage(ctx, "owner", refreshKey); ok {
		t.Fatal("normal cursor unexpectedly populated the refresh generation")
	}
}

func TestManagementPagingHTTPReusesCanonicalFirstPageCursor(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	ctx := context.Background()
	session, err := s.control.newSession(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	filters := `{"groupStatus":"all","model":"gpt-5.5","sort":"asc"}`
	request := func(cursor string, rebase bool) *httptest.ResponseRecorder {
		t.Helper()
		query := url.Values{"filters": {filters}}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		if rebase {
			query.Set("refresh_cursor", "1")
		}
		r := httptest.NewRequest(http.MethodGet, "/v1/channel-management/query?"+query.Encode(), nil)
		r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: session})
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	call := func(cursor string, rebase bool) managementPageResponse {
		t.Helper()
		w := request(cursor, rebase)
		if w.Code != http.StatusOK {
			t.Fatalf("query failed: %d %s", w.Code, w.Body.String())
		}
		var page managementPageResponse
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	first := call("", false)
	if first.NextCursor == "" {
		t.Fatal("fixture did not produce a next cursor")
	}
	second := call(first.NextCursor, true)
	if second.PreviousCursor == "" {
		t.Fatal("fixture did not produce a previous cursor")
	}
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)
	for _, rebase := range []bool{false, true} {
		logs.Reset()
		back := call(second.PreviousCursor, rebase)
		if back.Offset != 0 || mustJSON(back.Rows) != mustJSON(first.Rows) {
			t.Fatal("cursor first page changed public values", rebase)
		}
		if !strings.Contains(logs.String(), "management_current_computation verified=true") || strings.Contains(logs.String(), "management_paging_current verified=true") {
			t.Fatal("cursor first page was rehydrated instead of reusing its verified computation", rebase, logs.String())
		}
	}
	if _, err := s.control.db.Exec(`UPDATE console_sub_targets SET name='new committed name' WHERE group_id=1`); err != nil {
		t.Fatal(err)
	}
	current := call("", false)
	if current.Revision == first.Revision {
		t.Fatal("fixture did not change the current revision")
	}
	if w := request(second.PreviousCursor, false); w.Code != http.StatusConflict {
		t.Fatalf("old first-page cursor bypassed the revision fence: %d %s", w.Code, w.Body.String())
	}
	logs.Reset()
	if rebased := call(second.PreviousCursor, true); rebased.Revision != current.Revision || mustJSON(rebased.Rows) != mustJSON(current.Rows) {
		t.Fatal("refresh first-page cursor did not return current values")
	}
	if !strings.Contains(logs.String(), "management_current_computation verified=true") {
		t.Fatal("refresh cursor did not reuse the current canonical first page", logs.String())
	}
}

func TestManagementRefreshCursorKeepsPositionButNeverRebasesFullSelection(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	ctx := context.Background()
	f := managementQueryFilters{GroupStatus: "all"}
	first, err := s.readManagementQuerySnapshot(ctx, "owner", f, "", false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.readManagementQuerySnapshot(ctx, "owner", f, first.Page.NextCursor, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.control.db.Exec(`UPDATE console_sub_targets SET name='edited' WHERE group_id=30`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.readManagementQuerySnapshot(ctx, "owner", f, first.Page.NextCursor, false); !errors.Is(err, errManagementRevision) {
		t.Fatal("legacy cursor became unfenced", err)
	}
	fresh, err := s.readManagementQuerySnapshotMode(ctx, "owner", f, first.Page.NextCursor, false, true)
	if err != nil || fresh.Page.Offset != 25 || fresh.Page.Revision == first.Page.Revision {
		t.Fatal("rebase lost page", err)
	}
	s.rememberManagementPagingPlan("owner", f, fresh)
	got, ok, err := s.currentManagementPagingPage(ctx, "owner", f, first.Page.NextCursor, true)
	if err != nil || !ok || got.Offset != 25 || got.Revision != fresh.Page.Revision {
		t.Fatal("directory rebase", err)
	}
	if _, _, err = s.currentManagementPagingPage(ctx, "owner", f, first.Page.NextCursor, false); !errors.Is(err, errManagementRevision) {
		t.Fatal("rebase weakened legacy cursor", err)
	}
	// Removing the final page clamps to the last existing page, not page one.
	if _, err = s.control.db.Exec(`DELETE FROM console_sub_targets WHERE group_id>49`); err != nil {
		t.Fatal(err)
	}
	last, err := s.readManagementQuerySnapshotMode(ctx, "owner", f, second.Page.NextCursor, false, true)
	if err != nil || last.Page.Offset != 25 || last.Page.Total != 49 || len(last.Page.Rows) != 24 {
		t.Fatal("last-page removal", err, last.Page.Offset, last.Page.Total)
	}
	ownerToken, err := s.control.newSession(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	call := func(values url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/v1/channel-management/query?"+values.Encode(), nil)
		r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: ownerToken})
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	for _, values := range []url.Values{
		{"refresh_cursor": {"1"}},
		{"cursor": {first.Page.NextCursor}, "refresh_cursor": {"invalid"}},
		{"selection": {first.Page.NextCursor}, "refresh_cursor": {"1"}},
		{"cursor": {"forged"}, "refresh_cursor": {"1"}},
	} {
		if w := call(values); w.Code != 400 {
			t.Fatal("invalid position accepted", w.Code)
		}
	}
	w := call(url.Values{"filters": {mustJSON(f)}, "cursor": {first.Page.NextCursor}, "refresh_cursor": {"1"}})
	var p managementPageResponse
	if json.Unmarshal(w.Body.Bytes(), &p) != nil || w.Code != 200 || p.Offset != 25 {
		t.Fatal("HTTP same-page refresh", w.Code, w.Body.String())
	}
	// A strict client must not consume the response stored for a rebase request.
	w = call(url.Values{"filters": {mustJSON(f)}, "cursor": {first.Page.NextCursor}})
	if w.Code != 409 {
		t.Fatal("rebase computation reused for strict client", w.Code)
	}
}

func TestManagementHydratedPagingResponseIsRetainedWithCurrentProof(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	ctx := context.Background()
	f := managementQueryFilters{GroupStatus: "all", Model: "gpt-5.5"}
	first, err := s.readManagementQuerySnapshot(ctx, "owner", f, "", false)
	if err != nil {
		t.Fatal(err)
	}
	s.rememberManagementPagingPlan("owner", f, first)
	for _, rebase := range []bool{false, true} {
		cursor := first.Page.NextCursor
		page, ok, err := s.currentManagementPagingPage(ctx, "owner", f, cursor, rebase)
		if err != nil || !ok || page.Offset != managementPageSize {
			t.Fatal("paging fixture failed", err)
		}
		if page.preparedColumns == nil {
			t.Fatal("hydrated pagination discarded its already encoded columns")
		}
		if rebase {
			cursor += "\x00refresh"
		}
		key := managementComputedKey("owner", f, cursor)
		cached, ok, err := s.currentComputedManagementPage(ctx, "owner", key)
		if err != nil || !ok {
			t.Fatal("completed pagination not retained", err)
		}
		cached.ReadAtMS = page.ReadAtMS
		if mustJSON(cached) != mustJSON(page) {
			t.Fatal("retained page differs from fully hydrated response")
		}
		if _, ok, err = s.currentComputedManagementPage(ctx, "foreign", managementComputedKey("foreign", f, cursor)); err != nil || ok {
			t.Fatal("foreign paging response exposed", err)
		}
	}
	if _, err := s.control.db.Exec(`UPDATE console_sub_models SET message='new evidence' WHERE group_id=61`); err != nil {
		t.Fatal(err)
	}
	for _, cursor := range []string{first.Page.NextCursor, first.Page.NextCursor + "\x00refresh"} {
		if _, ok, err := s.currentComputedManagementPage(ctx, "owner", managementComputedKey("owner", f, cursor)); err != nil || ok {
			t.Fatal("retained pagination accepted changed off-page evidence", err)
		}
	}
}

func TestManagementListPagingPackedDirectory(t *testing.T) {
	s := managementHydrationFixture(t)
	prepareManagementRevisionsForTest(t, s.control.db)
	ctx := context.WithValue(context.Background(), managementListViewKey{}, true)
	first, err := s.readManagementQuerySnapshot(ctx, "owner", managementResetFilters, "", false)
	if err != nil {
		t.Fatal(err)
	}
	first.View.Input.UnavailableSources = []string{strings.Repeat("x", 9<<20)}
	if !s.rememberManagementPagingPlanMode("owner", managementResetFilters, first, true) || s.managementPaging.bytes > 4<<20 {
		t.Fatal("packed admission", s.managementPaging.bytes)
	}
	page, ok, err := s.currentManagementPagingPage(ctx, "owner", managementResetFilters, first.Page.NextCursor, false)
	if err != nil || !ok || page.Offset != managementPageSize {
		t.Fatal("packed read", ok, err)
	}
	for _, shared := range s.managementPaging.data {
		if shared.list.packed == nil || shared.list.site != nil {
			t.Fatal("retained expanded list")
		}
		shared.list.packed[0] ^= 1
	}
	if _, ok, _ = s.currentManagementPagingPage(ctx, "owner", managementResetFilters, first.Page.NextCursor, false); ok {
		t.Fatal("used damaged directory")
	}
}
