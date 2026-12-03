package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

var errManagementFilters = errors.New("invalid management query filters")

type managementPageResponse struct {
	preparedColumns *managementColumnPage
	currentProof    *managementFreshProof
	Owner           string `json:"owner,omitempty"`
	managementQueryPage
	SelectionToken  string                `json:"selection_token"`
	MetadataVersion string                `json:"metadata_version,omitempty"`
	Accounts        []subAccount          `json:"accounts"`
	Context         managementPageContext `json:"context"`
}

type managementSelectionResponse struct {
	Format        string               `json:"format"`
	Revision      string               `json:"revision"`
	ReadAtMS      int64                `json:"read_at_ms"`
	Total         int                  `json:"total"`
	EligibleCount int                  `json:"eligible_count"`
	Rows          []managementQueryRow `json:"rows"`
	Eligible      []managementQueryRow `json:"eligible"`
	Input         managementQueryInput `json:"input"`
	Prices        []Price              `json:"prices"`
}

type managementCheckSelectionKey struct{}
type managementTierSelectionKey struct{}

type managementCheckSelectionResponse struct {
	Format        string               `json:"format"`
	Revision      string               `json:"revision"`
	ReadAtMS      int64                `json:"read_at_ms"`
	Total         int                  `json:"total"`
	EligibleCount int                  `json:"eligible_count"`
	Eligible      []managementQueryRow `json:"eligible"`
}

// Model checks need target identity and queue state, not the full diagnostic
// history, account inventory and a second copy of the filtered rows.
func managementCheckSelection(page managementQueryPage, rows []managementQueryRow) managementCheckSelectionResponse {
	eligible := managementEligibleRows(rows)
	for i := range eligible {
		row := &eligible[i]
		account, target := row.Account, row.Target
		row.Account = subAccount{ID: account.ID, Name: account.Name, State: account.State, JobKind: account.JobKind, ProviderKind: account.ProviderKind, Targets: []subTarget{}}
		row.Target = subTarget{GroupID: target.GroupID, Name: target.Name, KeyID: target.KeyID, Active: target.Active, State: target.State,
			CompactionState: target.CompactionState, ToolUseState: target.ToolUseState}
		for _, m := range target.Models {
			if managementPending(m.State) {
				row.Target.Models = append(row.Target.Models, subModelResult{Model: m.Model, State: m.State})
			}
		}
		if target.Models != nil && row.Target.Models == nil {
			row.Target.Models = []subModelResult{}
		}
		row.Checks, row.Selected = []managementQueryCheck{}, nil
	}
	return managementCheckSelectionResponse{"management-check-selection-v1", page.Revision, page.ReadAtMS, page.Total, page.EligibleCount, eligible}
}

type managementTierSelectionResponse struct {
	managementCheckSelectionResponse
	Imports []subInstalledChannel `json:"imports"`
	Checks  []configuredCheck     `json:"checks"`
}

func managementTierSelection(page managementQueryPage, rows []managementQueryRow, in managementQueryInput) managementTierSelectionResponse {
	response := managementTierSelectionResponse{managementCheckSelection(page, rows), []subInstalledChannel{}, []configuredCheck{}}
	response.Format = "management-tier-selection-v1"
	groups := make(map[subBoundKey]bool)
	for _, row := range response.Eligible {
		if row.Configured == nil && row.Account.ID != "" {
			groups[subBoundKey{AccountID: row.Account.ID, GroupID: row.Target.GroupID}] = true
		}
	}
	for _, member := range in.Imports {
		if member.Kind != "configured" && member.ServiceTierScope != "" && groups[subBoundKey{AccountID: member.AccountID, GroupID: member.GroupID}] {
			response.Imports = append(response.Imports, subInstalledChannel{
				SourceID: member.SourceID, Provider: member.Provider, Kind: member.Kind, Engine: member.Engine,
				AccountID: member.AccountID, GroupID: member.GroupID, ServiceTierScope: member.ServiceTierScope,
				Models: member.Models, ModelMappings: member.ModelMappings,
			})
		}
	}
	for _, check := range in.Checks {
		if (check.Kind == "fast" || check.Kind == "ultrafast") && managementPending(check.State) {
			response.Checks = append(response.Checks, configuredCheck{Source: check.Source, Provider: check.Provider, Model: check.Model, Kind: check.Kind, State: check.State})
		}
	}
	return response
}

func parseManagementQuery(values url.Values) (managementQueryFilters, error) {
	filters := managementQueryFilters{GroupStatus: "available"}
	for key, list := range values {
		if !slices.Contains([]string{"filters", "cursor", "selection", "check_selection", "refresh_cursor", "observe_receipt_plan", "observe_model_read", "receipt_view", "model_view"}, key) || len(list) != 1 || len(list[0]) > 8192 {
			return filters, errManagementFilters
		}
	}
	if values.Has("refresh_cursor") && values.Get("refresh_cursor") != "1" {
		return filters, errManagementFilters
	}
	if values.Has("observe_receipt_plan") && !slices.Contains([]string{"1", "hydrate"}, values.Get("observe_receipt_plan")) {
		return filters, errManagementFilters
	}
	if values.Has("observe_model_read") && values.Get("observe_model_read") != "1" {
		return filters, errManagementFilters
	}
	if values.Has("receipt_view") && values.Get("receipt_view") != "selected" {
		return filters, errManagementFilters
	}
	if values.Has("model_view") && values.Get("model_view") != "selected" {
		return filters, errManagementFilters
	}
	if values.Has("check_selection") && (!slices.Contains([]string{"1", "tier"}, values.Get("check_selection")) || values.Get("selection") == "") {
		return filters, errManagementFilters
	}
	raw := values.Get("filters")
	if raw == "" {
		raw = "{}"
	}
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") {
		return filters, errManagementFilters
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&filters); err != nil {
		return filters, errManagementFilters
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return filters, errManagementFilters
	}
	for _, field := range []string{filters.Search, filters.ExcludeName, filters.AccountID, filters.Model, filters.Platform} {
		if len(field) > 2048 || strings.ContainsRune(field, '\x00') {
			return filters, errManagementFilters
		}
	}
	for _, constraint := range []struct {
		value   string
		allowed []string
	}{
		{filters.Sort, []string{"", "asc", "desc"}},
		{filters.GroupStatus, []string{"available", "all", "unavailable"}},
		{filters.Availability, []string{"", "success", "error", "untested"}},
		{filters.PriceStatus, []string{"", "normal", "abnormal", "unconfirmed", "unconfirmed_match", "unconfirmed_mismatch"}},
		{filters.Compaction, []string{"", "supported", "unsupported", "error", "untested", "not_applicable"}},
		{filters.ToolUse, []string{"", "supported", "unsupported", "error", "untested", "not_applicable"}},
		{filters.Fast, managementTierFilterOptions},
		{filters.Ultrafast, managementTierFilterOptions},
		{filters.Quality, []string{"", "pass", "fail", "inconclusive", "error"}},
		{filters.Joined, []string{"", "joined", "unjoined"}},
		{filters.ModelMatch, []string{"", "match", "mismatch", "missing", "invalid", "unavailable", "legacy", "untested"}},
		{filters.Fingerprint, []string{"", "match", "mismatch", "insufficient", "error", "queued", "running", "interrupted", "untested", "not_applicable"}},
	} {
		if !slices.Contains(constraint.allowed, constraint.value) {
			return filters, errManagementFilters
		}
	}
	if filters.MaxRate != "" && filters.MaxRate != "mismatch" {
		rate, err := strconv.ParseFloat(filters.MaxRate, 64)
		if err != nil || math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 {
			return filters, errManagementFilters
		}
	}
	if filters.MinQuality != "" {
		minimum, err := strconv.Atoi(filters.MinQuality)
		if err != nil || minimum < 0 || minimum > 100 || minimum%10 != 0 {
			return filters, errManagementFilters
		}
	}
	if filters.MinFingerprint != "" {
		minimum, err := strconv.Atoi(filters.MinFingerprint)
		if err != nil || strconv.Itoa(minimum) != filters.MinFingerprint ||
			minimum < 0 || minimum > 99 || (minimum < 90 && minimum%5 != 0) {
			return filters, errManagementFilters
		}
	}
	return filters, nil
}

// The selection is a separate, fresh, owner-authorized read of all matching
// rows. Its signed token fences it to the page the user reviewed; no mutation
// endpoint may mistake the current 25-row page for the complete selection.
func (s *Service) managementQuery(w http.ResponseWriter, r *http.Request) {
	s.managementReaders.Add(1)
	defer s.managementReaders.Add(-1)
	r = r.WithContext(managementTraceContext(r.Context()))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Add("Vary", managementListViewHeader)
	owner, err := s.controlUser(r)
	if err != nil {
		http.Error(w, "请重新登录", http.StatusUnauthorized)
		return
	}
	if len(r.URL.RawQuery) > 16384 {
		http.Error(w, "筛选参数无效", http.StatusBadRequest)
		return
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		http.Error(w, "筛选参数无效", http.StatusBadRequest)
		return
	}
	filters, err := parseManagementQuery(values)
	if err != nil {
		http.Error(w, "筛选参数无效", http.StatusBadRequest)
		return
	}
	cursor, selection := values.Get("cursor"), values.Get("selection")
	if values.Has("receipt_view") && (filters.Model == "" || selection != "") {
		http.Error(w, "单模型页面读取范围无效", http.StatusBadRequest)
		return
	}
	if values.Has("model_view") && (filters.Model == "" || selection != "" || values.Get("receipt_view") != "selected") {
		http.Error(w, "单模型页面读取范围无效", http.StatusBadRequest)
		return
	}
	rebase := values.Get("refresh_cursor") == "1"
	if cursor != "" && selection != "" || rebase && (cursor == "" || selection != "") {
		http.Error(w, "分页与完整选择不可同时读取", http.StatusBadRequest)
		return
	}
	token := cursor
	if selection != "" {
		token = selection
	}
	computedCursor := cursor
	cursorRevision := ""
	if token != "" {
		decoded, err := decodeManagementCursor(s.control.key, owner, token)
		if err != nil || decoded.Filter != tokenHash(mustJSON(filters)) || selection != "" && decoded.Offset != 0 {
			http.Error(w, "读取凭据已失效，请刷新渠道", http.StatusBadRequest)
			return
		}
		cursorRevision = decoded.Revision
		// Returning to page one can use the initial page's key, but the
		// retained response must still match the signed cursor's revision.
		if selection == "" && decoded.Offset == 0 {
			computedCursor = ""
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	checkSelection := values.Get("check_selection") != ""
	tierSelection := values.Get("check_selection") == "tier"
	if checkSelection {
		ctx = context.WithValue(ctx, managementCheckSelectionKey{}, true)
	}
	if tierSelection {
		ctx = context.WithValue(ctx, managementTierSelectionKey{}, true)
	}
	listView := r.Header.Get(managementListViewHeader)
	if selection == "" && r.Header.Get("Accept") == managementPageV3MediaType &&
		(listView == managementListViewV1 || listView == managementOverviewV1 && filters.Model == "") && !values.Has("observe_receipt_plan") && !values.Has("observe_model_read") {
		ctx = context.WithValue(ctx, managementListViewKey{}, true)
		ctx = context.WithValue(ctx, managementProofMissesKey{}, &managementProofMisses{})
		if listView == managementOverviewV1 {
			ctx = context.WithValue(ctx, managementOverviewKey{}, true)
		}
	}
	if values.Get("receipt_view") == "selected" {
		ctx = context.WithValue(ctx, managementSelectedReceiptsKey{}, true)
	}
	if values.Get("model_view") == "selected" {
		ctx = context.WithValue(ctx, managementSelectedModelsKey{}, true)
	}
	if mode := values.Get("observe_receipt_plan"); mode != "" {
		ctx = context.WithValue(ctx, managementReceiptPlanKey{}, &managementReceiptPlanRequest{hydrationOnly: mode == "hydrate"})
	}
	if values.Get("observe_model_read") == "1" {
		ctx = context.WithValue(ctx, managementModelReadKey{}, &managementModelReadRequest{})
	}
	start := time.Now()
	cacheCursor := computedCursor
	if rebase && computedCursor != "" {
		cacheCursor += "\x00refresh"
	}
	computedKey := managementPageComputedKey(ctx, owner, filters, cacheCursor)
	if selection == "" && !filters.hasServiceTiers() {
		page, reused, reuseErr := s.currentComputedManagementPageMode(ctx, owner, computedKey, r.Header.Get("Accept") == managementPageV3MediaType)
		if reuseErr != nil {
			http.Error(w, "渠道数据实时核验失败，请重新读取", http.StatusServiceUnavailable)
			return
		}
		if reused && !rebase && cursorRevision != "" && page.Revision != cursorRevision {
			reused = false
		}
		if reused {
			page.Owner = owner
			err := s.writeAndRememberManagementValidator(w, r, page, computedKey)
			log.Printf("management_current_computation verified=true elapsed_ms=%d rows=%d total=%d failed=%t request_id=%s", time.Since(start).Milliseconds(), len(page.Rows), page.Total, err != nil, consoleRequestID(r.Context()))
			return
		}
		validated, validationErr := s.currentManagementNotModified(ctx, w, r, owner, computedKey, cursorRevision, rebase)
		if validated {
			log.Printf("management_current_validator verified=true elapsed_ms=%d failed=%t request_id=%s", time.Since(start).Milliseconds(), validationErr != nil, consoleRequestID(r.Context()))
			return
		}
		if validationErr != nil {
			http.Error(w, "渠道数据实时核验失败，请重新读取", http.StatusServiceUnavailable)
			return
		}
		page, reused, reuseErr = s.currentManagementPagingPage(ctx, owner, filters, cursor, rebase)
		if reuseErr == nil && reused {
			err := s.writeAndRememberManagementValidator(w, r, page, computedKey)
			log.Printf("management_paging_current verified=true elapsed_ms=%d rows=%d total=%d offset=%d failed=%t request_id=%s", time.Since(start).Milliseconds(), len(page.Rows), page.Total, page.Offset, err != nil, consoleRequestID(r.Context()))
			return
		}
		if reuseErr != nil && !errors.Is(reuseErr, errManagementRevision) && !errors.Is(reuseErr, errManagementCursor) {
			http.Error(w, "渠道数据实时核验失败，请重新读取", http.StatusServiceUnavailable)
			return
		}
	}
	snapshot, err := s.readManagementQuerySnapshotMode(ctx, owner, filters, token, selection != "", rebase)
	if managementListView(ctx) && rebase && errors.Is(err, errManagementSourceRevision) && ctx.Err() == nil {
		// Only an explicitly current, read-only page may reconcile a racing
		// source once, from scratch and within the original deadline. Never
		// retry a selection or convert an authorization/transport error.
		log.Printf("management_page_rebase reason=source_revision request_id=%s", consoleRequestID(ctx))
		snapshot, err = s.readManagementQuerySnapshotMode(ctx, owner, filters, token, false, true)
	}
	readElapsed := time.Since(start)
	view, page, rows, evidence := snapshot.View, snapshot.Page, snapshot.Rows, snapshot.Evidence
	if err == nil {
		err = ctx.Err()
	}
	class := "none"
	if err != nil {
		class = sourceTransportErrorClass(err)
		if class == "" {
			class = databaseErrorClass(err)
		}
		status, message := http.StatusServiceUnavailable, "渠道数据读取失败，请重新读取"
		if errors.Is(err, errManagementSourceRevision) {
			status, message, class = http.StatusConflict, "渠道配置或检测结果已变化，请重新读取", "management_source_revision_changed"
		} else if errors.Is(err, errManagementRevision) {
			status, message, class = http.StatusConflict, "渠道配置或检测结果已变化，请重新读取", "management_revision_changed"
		} else if errors.Is(err, errManagementCursor) {
			status, message, class = http.StatusBadRequest, "分页凭据已失效，请刷新渠道", "management_cursor_invalid"
		} else if errors.Is(err, errManagementSourceContract) {
			class = "management_source_incomplete"
		}
		http.Error(w, message, status)
	} else if tierSelection {
		err = writeManagementJSON(w, r.WithContext(ctx), managementTierSelection(page, snapshot.Filtered.Rows, view.Input))
	} else if checkSelection {
		err = writeManagementJSON(w, r.WithContext(ctx), managementCheckSelection(page, snapshot.Filtered.Rows))
	} else if selection != "" {
		filtered := filterManagementQueryRows(rows, filters, evidence).Rows
		err = writeManagementJSON(w, r, managementSelectionResponse{Format: "management-selection-v1", Revision: page.Revision, ReadAtMS: page.ReadAtMS, Total: page.Total, EligibleCount: page.EligibleCount, Rows: filtered, Eligible: managementEligibleRows(filtered), Input: view.Input, Prices: view.Prices})
	} else {
		headers := managementAccountHeaders(view.Input.Accounts)
		selectionToken := encodeManagementCursor(s.control.key, owner, managementPageCursor{Version: 1, Revision: page.Revision, Filter: tokenHash(mustJSON(filters))})
		response := managementPageResponse{Owner: owner, managementQueryPage: page, SelectionToken: selectionToken, Accounts: headers, Context: managementContextForPage(view, page, filters.Model)}
		proof := snapshot.Proof
		if filters.hasServiceTiers() {
			// A result expires by time alone. A database/gateway revision cannot
			// prove the continued validity of a cached entitlement filter.
			proof = nil
		}
		err = s.writeAndRememberManagementPage(w, r, response, computedKey, proof)
		if err == nil && !filters.hasServiceTiers() {
			s.rememberManagementPagingPlanMode(owner, filters, snapshot, managementListView(ctx))
		}
	}
	if err != nil && class == "none" {
		class = "management_response_write_failed"
	}
	log.Printf("management_query read_ms=%d elapsed_ms=%d rows=%d total=%d selection=%t tier_selection=%t class=%s canceled=%t request_id=%s", readElapsed.Milliseconds(), time.Since(start).Milliseconds(), len(page.Rows), page.Total, selection != "", tierSelection, class, ctx.Err() != nil, consoleRequestID(r.Context()))
}
