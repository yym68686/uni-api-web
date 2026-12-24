package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"
)

func attributionFixture(t *testing.T) (*Service, string, string) {
	s, account, owner := subUsageTestService(t)
	s.engine = stateTestEngine(t)
	_, e := s.control.db.Exec(`INSERT INTO console_sub_key_index(account_id,key_hash,remote_key_id,group_id) VALUES($1,$2,42,7)`, account, tokenHash("business-secret"))
	if e != nil {
		t.Fatal(e)
	}
	return s, account, owner
}
func attributedFact(id, key string, at time.Time) Fact {
	return Fact{Schema: 1, SourceID: "source", InstanceID: "boot", EventID: id, RequestID: id, AttemptID: id + "-r1", Kind: "billing", AtMS: at.UnixMilli(), StartedMS: at.Add(-time.Minute).UnixMilli(), KeyID: key, Provider: "shared", Model: checkModel, UpstreamModel: checkModel, Endpoint: "/v1/responses", Stream: true, UpstreamBase: "https://usage.example", UpstreamKeyHash: tokenHash("business-secret"), BillingRequestIDs: []string{"client:" + id}}
}
func storeAttributedLog(t *testing.T, s *Service, account, id, cost string, n int64) {
	t.Helper()
	_, e := s.control.db.Exec(`INSERT INTO console_sub_spend_logs(account_id,key_id,log_id,at_ms,actual_cost,request_id,model) VALUES($1,42,$2,$3,$4::numeric,$5,$6)`, account, n, time.Now().UnixMilli(), cost, "client:"+id, checkModel)
	if e != nil {
		t.Fatal(e)
	}
}
func TestAttributedSpendSplitsSharedBusinessKeyAndPreservesReferenceMetrics(t *testing.T) {
	s, account, owner := attributionFixture(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	from, to := now.Add(-time.Hour).Unix(), now.Unix()
	facts := []Fact{attributedFact("a1", "caller-a", now.Add(-time.Minute)), attributedFact("a2", "caller-a", now.Add(-time.Minute)), attributedFact("b1", "caller-b", now.Add(-time.Minute)), attributedFact("other-model", "caller-a", now.Add(-time.Minute)), attributedFact("other-source", "caller-a", now.Add(-time.Minute))}
	facts[3].Model = "other-model"
	facts[4].SourceID = "other-source"
	for i, f := range facts {
		storeAttributedLog(t, s, account, f.EventID, []string{"0.1", "0.2", "9", "11", "13"}[i], int64(i+1))
	}
	if e := s.engine.Import(ctx, "receipt-facts", "v1", facts); e != nil {
		t.Fatal(e)
	}
	f := QueryFilter{SourceID: "source", KeyID: "caller-a", Model: checkModel, Endpoint: "/v1/responses", Stream: "true"}
	rows, e := s.attributedChannelSpend(ctx, owner, f, from, to)
	if e != nil {
		t.Fatal(e)
	}
	if len(rows) != 1 || rows[0].Status != "complete" || *rows[0].Amount != .3 || rows[0].Total != 2 || rows[0].Matched != 2 {
		t.Fatal(rows)
	}
	f.KeyID = "caller-b"
	rows, e = s.attributedChannelSpend(ctx, owner, f, from, to)
	if e != nil || len(rows) != 1 || *rows[0].Amount != 9 {
		t.Fatal(rows, e)
	}
	// Billing observations must not add requests/attempts/tokens to analytics.
	result, e := s.engine.Query(ctx, QueryFilter{Range: "all"})
	if e != nil || len(result.Data) != 0 {
		t.Fatal(result, e)
	}
	f.KeyID = "caller-a"
	rows, e = s.attributedChannelSpend(ctx, "foreign-owner", f, from, to)
	if e != nil || len(rows) != 1 || rows[0].Amount != nil {
		t.Fatal("foreign bill leak", rows, e)
	}
}

func TestAttributedSpendProviderFilterKeepsCompetingClaimsOutsideVisibleProvider(t *testing.T) {
	s, account, owner := attributionFixture(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	visible := attributedFact("visible", "caller", now.Add(-time.Minute))
	conflicted := attributedFact("conflicted", "caller", now.Add(-time.Minute))
	competitor := attributedFact("competitor", "another-caller", now.Add(-time.Minute))
	competitor.Provider, competitor.SourceID = "hidden-provider", "other-source"
	competitor.BillingRequestIDs = conflicted.BillingRequestIDs
	storeAttributedLog(t, s, account, "visible", "0.25", 1)
	storeAttributedLog(t, s, account, "conflicted", "9.99", 2)
	if err := s.engine.Import(ctx, "provider-scope", "one", []Fact{visible, conflicted, competitor}); err != nil {
		t.Fatal(err)
	}
	filter := QueryFilter{SourceID: "source", KeyID: "caller", Model: checkModel, Provider: "shared"}
	rows, err := s.attributedChannelSpend(ctx, owner, filter, now.Add(-time.Hour).Unix(), now.Unix())
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	row := rows[0]
	if row.Provider != "shared" || row.Total != 2 || row.Matched != 1 || row.Ambiguous != 1 || row.Amount != nil || row.MatchedAmount != .25 || row.Status != "ambiguous" {
		t.Fatal("provider filtering changed ownership or charged a hidden competitor", row)
	}
}
func TestAttributedSpendOldMissingDuplicateAndUnmatchedReceiptsRemainUnknown(t *testing.T) {
	for _, mode := range []string{"old", "header_missing", "receipt_missing", "duplicate", "duplicate_other_key", "duplicate_bill"} {
		t.Run(mode, func(t *testing.T) {
			s, account, owner := attributionFixture(t)
			ctx := context.Background()
			now := time.Now().Truncate(time.Second)
			fact := attributedFact("one", "caller", now.Add(-time.Minute))
			facts := []Fact{fact}
			storeAttributedLog(t, s, account, "one", "1.2", 1)
			switch mode {
			case "old":
				facts[0].Kind = "attempt"
				facts[0].BillingRequestIDs = nil
			case "header_missing":
				facts[0].BillingRequestIDs = nil
			case "receipt_missing":
				facts[0].BillingRequestIDs = []string{"client:no-such-receipt"}
			case "duplicate", "duplicate_other_key":
				duplicate := fact
				duplicate.EventID = "duplicate"
				if mode == "duplicate_other_key" {
					duplicate.KeyID = "other-caller"
					duplicate.SourceID = "other-source"
				}
				facts = append(facts, duplicate)
			case "duplicate_bill":
				storeAttributedLog(t, s, account, "one", "2.4", 2)
			}
			if e := s.engine.Import(ctx, "facts", "v1", facts); e != nil {
				t.Fatal(e)
			}
			rows, e := s.attributedChannelSpend(ctx, owner, QueryFilter{SourceID: "source", KeyID: "caller", Model: checkModel}, now.Add(-time.Hour).Unix(), now.Unix())
			if e != nil {
				t.Fatal(e)
			}
			if len(rows) != 1 || rows[0].Amount != nil || rows[0].Status == "complete" {
				t.Fatal("unproven zero or total shown", rows)
			}
			if mode == "receipt_missing" && rows[0].Status != "pending" {
				t.Fatal(rows)
			}
		})
	}
}
func TestAttributedSpendFetchesMissingReceiptWithoutAnyInferenceCall(t *testing.T) {
	s, account, owner := attributionFixture(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	fact := attributedFact("fetched", "caller", now.Add(-time.Minute))
	if e := s.engine.Import(ctx, "facts", "v1", []Fact{fact}); e != nil {
		t.Fatal(e)
	}
	f := QueryFilter{SourceID: "source", KeyID: "caller"}
	from, to := now.Add(-time.Hour).Unix(), now.Unix()
	rows, e := s.attributedChannelSpend(ctx, owner, f, from, to)
	if e != nil || rows[0].Status != "pending" {
		t.Fatal(rows, e)
	}
	old := subHTTP
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/usage" || r.URL.Query().Get("api_key_id") != "" {
			t.Error("unexpected or billable request", r.Method, r.URL.Path)
		}
		log := spendLog(1, now.Add(-30*time.Second), "0.37")
		log.RequestID = "client:fetched"
		log.Model = checkModel
		writeJSON(w, 200, map[string]any{"code": 0, "data": subSpendPage{Items: []subSpendLog{log}, Page: 1, Pages: 1}})
	}))
	defer up.Close()
	u, _ := url.Parse(up.URL)
	subHTTP = &http.Client{Transport: subTestTransport{u, http.DefaultTransport}}
	defer func() { subHTTP = old }()
	runSpendBatch(t, s, account)
	rows, e = s.attributedChannelSpend(ctx, owner, f, from, to)
	if e != nil || len(rows) != 1 || rows[0].Status != "complete" || *rows[0].Amount != .37 {
		t.Fatal(rows, e)
	}
	// Replay immutable facts and receipts without multiplying the charge.
	if e = s.engine.Import(ctx, "facts", "v1", []Fact{fact}); e != nil {
		t.Fatal(e)
	}
	rows, e = s.attributedChannelSpend(ctx, owner, f, from, to)
	if e != nil || *rows[0].Amount != .37 {
		t.Fatal(rows, e)
	}
}
func TestBillingFactCheckpointAndLegacyCompanion(t *testing.T) {
	s, account, owner := attributionFixture(t)
	now := time.Now().Truncate(time.Second)
	billing := attributedFact("one", "key", now.Add(-time.Minute))
	completion := billing
	completion.Kind = "attempt"
	completion.EventID = "completion"
	completion.BillingRequestIDs = nil
	completion.AtMS = now.Add(-time.Second).UnixMilli()
	completion.Outcome = "success"
	if e := s.engine.Import(context.Background(), "facts", "v1", []Fact{billing, completion}); e != nil {
		t.Fatal(e)
	}
	storeAttributedLog(t, s, account, "one", "0", 1)
	rows, e := s.attributedChannelSpend(context.Background(), owner, QueryFilter{SourceID: "source"}, now.Add(-time.Hour).Unix(), now.Unix())
	if e != nil || len(rows) != 1 || rows[0].Total != 1 || rows[0].Status != "complete" || *rows[0].Amount != 0 {
		t.Fatal(rows, e)
	}
	// Correlation lists survive export and fresh-engine restore.
	fresh := replicaTestEngine(t, s.engine)
	s.engine = fresh
	rows, e = s.attributedChannelSpend(context.Background(), owner, QueryFilter{SourceID: "source"}, now.Add(-time.Hour).Unix(), now.Unix())
	if e != nil || len(rows) != 1 || rows[0].Amount == nil {
		t.Fatal(rows, e)
	}
}

type channelSpendRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (r *channelSpendRecorder) SetWriteDeadline(deadline time.Time) error {
	r.deadline = deadline
	return nil
}

func TestChannelSpendSlotBudgetsWaitAndReadSeparately(t *testing.T) {
	e := &Engine{analyticalSlots: make(chan struct{}, 1)}
	e.analyticalSlots <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, _, err := e.acquireSpendSlot(ctx, time.Millisecond); err != context.DeadlineExceeded {
		t.Fatalf("unbounded wait: %v", err)
	}
	ready := make(chan time.Time, 1)
	go func() {
		for e.analyticalWaiting.Load() == 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Millisecond):
			}
		}
		ready <- time.Now()
		<-e.analyticalSlots
	}()
	const budget = 2 * time.Second
	read, release, err := e.acquireSpendSlot(ctx, budget)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	start := <-ready
	if d, ok := read.Deadline(); !ok || d.Before(start.Add(budget)) || d.After(time.Now().Add(budget)) {
		t.Fatalf("read deadline %v does not start at admission %v", d, start)
	}
	cancel()
	if read.Err() != context.Canceled {
		t.Fatal("caller cancellation lost")
	}
}

func TestChannelSpendDeferredBeforeSlotAdmission(t *testing.T) {
	s := &Service{engine: &Engine{analyticalSlots: make(chan struct{}, 1)}}
	ctx := context.Background()
	release, err := s.engine.acquireAnalytical(ctx, "analytics_query")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = s.readAttributedChannelSpend(ctx, "owner", QueryFilter{}, 1, 2, nil)
	if !errors.Is(err, errAnalyticsPriority) || len(s.engine.spendCancels) != 0 {
		t.Fatalf("priority deferral failed or leaked registration: %v", err)
	}
}

func TestChannelSpendAPIUsesAccountAuthorizationAndExplicitTime(t *testing.T) {
	s, _, owner := attributionFixture(t)
	id := "source" + randomID()[:8]
	_, e := s.control.saveSource(context.Background(), controlSource{sourceView: sourceView{ID: id, Name: id, Base: "https://source.test"}, Key: "test-admin"}, false)
	if e != nil {
		t.Fatal(e)
	}
	defer s.control.db.Exec(`DELETE FROM console_sources WHERE id=$1`, id)
	cookie, _ := s.control.newSession(context.Background(), owner)
	q := url.Values{"source_id": {id}, "from": {strconv.FormatInt(time.Now().Add(-time.Hour).Unix(), 10)}, "to": {strconv.FormatInt(time.Now().Unix(), 10)}}
	for _, auth := range []bool{false, true} {
		r := httptest.NewRequest("GET", "/v1/channel-spend?"+q.Encode(), nil)
		if auth {
			r.AddCookie(&http.Cookie{Name: "uni_console_session", Value: cookie})
		}
		w := &channelSpendRecorder{ResponseRecorder: httptest.NewRecorder()}
		start := time.Now()
		s.Handler().ServeHTTP(w, r)
		want := 401
		if auth {
			want = 200
			if !w.deadline.After(start.Add(2 * channelSpendBudget)) {
				t.Fatal("write deadline truncates queued billing")
			}
		} else if !w.deadline.IsZero() {
			t.Fatal("extended write deadline before authentication")
		}
		if w.Code != want {
			t.Fatal(fmt.Sprintf("status %d: %s", w.Code, w.Body.String()))
		}
	}
}

func TestAttributedSpendUsesCompletionWindowAndRefusesReusedCallerIDs(t *testing.T) {
	s, account, owner := attributionFixture(t)
	now := time.Now().Truncate(time.Second)
	b := attributedFact("boundary", "caller", now.Add(-2*time.Minute))
	a := b
	a.Kind = "attempt"
	a.EventID = "completion"
	a.AtMS = now.Add(-10 * time.Second).UnixMilli()
	a.BillingRequestIDs = nil
	if e := s.engine.Import(context.Background(), "boundary", "v1", []Fact{b, a}); e != nil {
		t.Fatal(e)
	}
	storeAttributedLog(t, s, account, "boundary", "0.4", 1)
	rows, e := s.attributedChannelSpend(context.Background(), owner, QueryFilter{KeyID: "caller"}, now.Add(-time.Minute).Unix(), now.Unix())
	if e != nil || len(rows) != 1 || rows[0].Amount == nil || *rows[0].Amount != .4 {
		t.Fatal(rows, e)
	}
	rows, e = s.attributedChannelSpend(context.Background(), owner, QueryFilter{KeyID: "caller"}, now.Add(-3*time.Minute).Unix(), now.Add(-time.Minute).Unix())
	if e != nil || len(rows) != 0 {
		t.Fatal("billed outside completion window", rows, e)
	}
	a.EventID = "reused-id"
	a.AtMS = now.Add(-5 * time.Second).UnixMilli()
	if e = s.engine.Import(context.Background(), "reuse", "v1", []Fact{a}); e != nil {
		t.Fatal(e)
	}
	rows, e = s.attributedChannelSpend(context.Background(), owner, QueryFilter{KeyID: "caller"}, now.Add(-time.Minute).Unix(), now.Unix())
	if e != nil || len(rows) != 1 || rows[0].Status != "ambiguous" || rows[0].Amount != nil {
		t.Fatal(rows, e)
	}
}
func TestAttributedSpendSurfacesLedgerFailure(t *testing.T) {
	s, account, owner := attributionFixture(t)
	now := time.Now().Truncate(time.Second)
	if e := s.engine.Import(context.Background(), "facts", "v1", []Fact{attributedFact("missing", "caller", now.Add(-time.Minute))}); e != nil {
		t.Fatal(e)
	}
	f := QueryFilter{KeyID: "caller"}
	if _, e := s.attributedChannelSpend(context.Background(), owner, f, now.Add(-time.Hour).Unix(), now.Unix()); e != nil {
		t.Fatal(e)
	}
	if _, e := s.control.db.Exec(`UPDATE console_sub_account_spend_cache SET error='not available' WHERE account_id=$1`, account); e != nil {
		t.Fatal(e)
	}
	rows, e := s.attributedChannelSpend(context.Background(), owner, f, now.Add(-time.Hour).Unix(), now.Unix())
	if e != nil || len(rows) != 1 || rows[0].Status != "error" || rows[0].Amount != nil {
		t.Fatal(rows, e)
	}
}

func TestAttributedSpendMixedMissingAndPendingBillsKeepsRefreshing(t *testing.T) {
	s, account, owner := attributionFixture(t)
	now := time.Now().Truncate(time.Second)
	legacy := attributedFact("legacy", "caller", now.Add(-time.Hour))
	legacy.Kind = "attempt"
	legacy.BillingRequestIDs = nil
	noHeader := attributedFact("timeout", "caller", now.Add(-time.Minute))
	noHeader.Status = 524
	noHeader.BillingRequestIDs = nil
	unbound := attributedFact("unbound", "caller", now.Add(-time.Minute))
	unbound.UpstreamKeyHash = tokenHash("unbound-secret")
	paid := attributedFact("paid", "caller", now.Add(-time.Minute))
	delayed := attributedFact("delayed", "caller", now.Add(-time.Minute))
	if err := s.engine.Import(context.Background(), "mixed", "v1", []Fact{legacy, noHeader, unbound, paid, delayed}); err != nil {
		t.Fatal(err)
	}
	storeAttributedLog(t, s, account, "paid", "0.25", 1)
	f := QueryFilter{SourceID: "source", KeyID: "caller", Model: checkModel}
	read := func() attributedSpend {
		rows, e := s.attributedChannelSpend(context.Background(), owner, f, now.Add(-2*time.Hour).Unix(), now.Unix())
		if e != nil || len(rows) != 1 {
			t.Fatal(rows, e)
		}
		return rows[0]
	}
	row := read()
	if row.Amount != nil || row.MatchedAmount != .25 || row.Total != 5 || row.Matched != 1 || row.Missing != 3 || row.Pending != 1 || !row.Refreshing || row.LegacyMissing != 1 || row.HeaderMissing != 1 || row.Unbound != 1 || row.MissingStatuses["524"] != 1 {
		t.Fatal(row)
	}
	storeAttributedLog(t, s, account, "delayed", "0.75", 2)
	row = read()
	if row.Amount != nil || row.MatchedAmount != 1 || row.Matched != 2 || row.Pending != 0 || row.Refreshing || row.Missing != 3 {
		t.Fatal(row)
	}
}

func TestAttributedSpendMatchesSearchReceiptsFromExistingCheckpoints(t *testing.T) {
	s, account, owner := attributionFixture(t)
	now := time.Now().Truncate(time.Second)
	fact := attributedFact("search", "caller", now.Add(-time.Minute))
	fact.Endpoint = "/v1/alpha/search"
	fact.UpstreamBase = "https://usage.example/v1/alpha/search"
	if err := s.engine.Import(context.Background(), "search", "v1", []Fact{fact}); err != nil {
		t.Fatal(err)
	}
	var normalized string
	if err := s.engine.DB.QueryRow(`SELECT upstream_base FROM facts WHERE event_id='search'`).Scan(&normalized); err != nil || normalized != "https://usage.example" {
		t.Fatal(normalized, err)
	}
	// Reproduce the existing on-disk shape, which must also work without reimport.
	if _, err := s.engine.DB.Exec(`UPDATE facts SET upstream_base='https://usage.example/v1/alpha/search' WHERE event_id='search'`); err != nil {
		t.Fatal(err)
	}
	storeAttributedLog(t, s, account, "search", "0.0012", 1)
	f := QueryFilter{SourceID: "source", KeyID: "caller", Model: checkModel, Endpoint: "/v1/alpha/search"}
	read := func() attributedSpend {
		rs, e := s.attributedChannelSpend(context.Background(), owner, f, now.Add(-time.Hour).Unix(), now.Unix())
		if e != nil || len(rs) != 1 {
			t.Fatal(rs, e)
		}
		return rs[0]
	}
	row := read()
	if row.Status != "complete" || row.Amount == nil || *row.Amount != .0012 || row.Unbound != 0 {
		t.Fatal(row)
	}
	duplicate := fact
	duplicate.EventID = "duplicate"
	duplicate.KeyID = "other-caller"
	duplicate.SourceID = "other-source"
	duplicate.UpstreamBase = "https://usage.example"
	if err := s.engine.Import(context.Background(), "duplicate", "v1", []Fact{duplicate}); err != nil {
		t.Fatal(err)
	}
	row = read()
	if row.Status != "ambiguous" || row.Amount != nil {
		t.Fatal("canonical site allowed duplicate receipt claims", row)
	}
	if subBindingSite("https://usage.example/tenant/v1/alpha/search") != "https://usage.example/tenant" {
		t.Fatal("tenant prefix lost")
	}
	if subBindingSite("https://usage.example/tenant/unknown/search") != "https://usage.example/tenant/unknown/search" {
		t.Fatal("unknown path silently removed")
	}
}

func TestAttributedSpendSeparatesAbsentReceiptFromIncompleteDownload(t *testing.T) {
	s, account, owner := attributionFixture(t)
	now := time.Now().Truncate(time.Second)
	paid := attributedFact("paid", "caller", now.Add(-20*time.Minute))
	rejected := attributedFact("rate-limited", "caller", now.Add(-19*time.Minute))
	rejected.Status = 429
	timedOut := attributedFact("timeout", "caller", now.Add(-18*time.Minute))
	timedOut.Status = 524
	timedOut.BillingRequestIDs = nil
	if e := s.engine.Import(context.Background(), "mixed-download", "v1", []Fact{paid, rejected, timedOut}); e != nil {
		t.Fatal(e)
	}
	storeAttributedLog(t, s, account, "paid", "1.25", 1)
	read := func() attributedSpend {
		rs, e := s.attributedChannelSpend(context.Background(), owner, QueryFilter{KeyID: "caller"}, now.Add(-time.Hour).Unix(), now.Unix())
		if e != nil || len(rs) != 1 {
			t.Fatal(rs, e)
		}
		return rs[0]
	}
	if row := read(); row.Pending != 1 || row.AbsentReceipts != 0 || !row.Refreshing {
		t.Fatal("unsynced receipt misclassified", row)
	}
	// Full scan includes the request start and completion, but no matching bill.
	if _, e := s.control.db.Exec(`UPDATE console_sub_account_spend_cache SET covered_from=$2,covered_to=$3,checked_at=$3,requested=false WHERE account_id=$1`, account, now.Add(-time.Hour).UnixMilli(), now.UnixMilli()); e != nil {
		t.Fatal(e)
	}
	row := read()
	if row.Pending != 0 || row.AbsentReceipts != 1 || row.AbsentStatuses["429"] != 1 || row.HeaderMissing != 1 || row.Refreshing || row.Amount != nil || row.MatchedAmount != 1.25 {
		t.Fatal("absence treated as free or still downloading", row)
	}
	// A posted/amended bill must still be picked up; absence is not a final zero.
	storeAttributedLog(t, s, account, "rate-limited", "0.05", 2)
	row = read()
	if row.AbsentReceipts != 0 || row.Matched != 2 || row.MatchedAmount != 1.30 || row.Amount != nil || row.HeaderMissing != 1 {
		t.Fatal("late bill ignored", row)
	}
}

func TestAttributedSpendCoverageMustIncludeAttemptBeforeReportingAbsent(t *testing.T) {
	for _, mode := range []string{"covers", "before_start", "before_end", "query_failed"} {
		t.Run(mode, func(t *testing.T) {
			s, account, owner := attributionFixture(t)
			now := time.Now().Truncate(time.Second)
			fact := attributedFact("unknown-bill", "caller", now.Add(-time.Minute))
			fact.Status = 400
			if e := s.engine.Import(context.Background(), "fact", "v1", []Fact{fact}); e != nil {
				t.Fatal(e)
			}
			f := QueryFilter{KeyID: "caller"}
			from, to := now.Add(-time.Hour).Unix(), now.Unix()
			if _, e := s.attributedChannelSpend(context.Background(), owner, f, from, to); e != nil {
				t.Fatal(e)
			}
			lower, upper := now.Add(-time.Hour).UnixMilli(), now.UnixMilli()
			failure := ""
			if mode == "before_start" {
				lower = fact.StartedMS + 1
			}
			if mode == "before_end" {
				upper = fact.AtMS
			}
			if mode == "query_failed" {
				failure = "request failed"
			}
			if _, e := s.control.db.Exec(`UPDATE console_sub_account_spend_cache SET covered_from=$2,covered_to=$3,checked_at=$4,error=$5,requested=false WHERE account_id=$1`, account, lower, upper, now.UnixMilli(), failure); e != nil {
				t.Fatal(e)
			}
			rs, e := s.attributedChannelSpend(context.Background(), owner, f, from, to)
			if e != nil || len(rs) != 1 {
				t.Fatal(rs, e)
			}
			row := rs[0]
			if row.Amount != nil {
				t.Fatal("unmatched request declared free", row)
			}
			if mode == "covers" {
				if row.Pending != 0 || row.AbsentReceipts != 1 || row.Status != "unmatched" {
					t.Fatal(row)
				}
			} else if row.Pending != 1 || row.AbsentReceipts != 0 {
				t.Fatal(row)
			}
		})
	}
}

func TestAttributedSpendSelectsReceiptNamespaceFromBoundSite(t *testing.T) {
	s, account, owner := attributionFixture(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	if _, e := s.control.db.Exec(`UPDATE console_sub_accounts SET provider_kind='newapi' WHERE id=$1`, account); e != nil {
		t.Fatal(e)
	}
	fact := attributedFact("newapi-attempt", "caller", now.Add(-time.Minute))
	fact.BillingRequestIDs = []string{"client:upstream-other", "newapi:direct"}
	if e := s.engine.Import(ctx, "newapi-receipt", "v1", []Fact{fact}); e != nil {
		t.Fatal(e)
	}
	for i, item := range []struct{ id, cost string }{{"client:upstream-other", "99"}, {"newapi:direct", "0.25"}} {
		if _, e := s.control.db.Exec(`INSERT INTO console_sub_spend_logs(account_id,key_id,log_id,at_ms,actual_cost,request_id,model) VALUES($1,42,$2,$3,$4::numeric,$5,$6)`, account, i+1, now.UnixMilli(), item.cost, item.id, checkModel); e != nil {
			t.Fatal(e)
		}
	}
	rows, e := s.attributedChannelSpend(ctx, owner, QueryFilter{SourceID: "source", KeyID: "caller", Model: checkModel}, now.Add(-time.Hour).Unix(), now.Unix())
	if e != nil || len(rows) != 1 || rows[0].Amount == nil || *rows[0].Amount != 0.25 || rows[0].Matched != 1 {
		t.Fatal("mixed receipt namespaces", rows, e)
	}
}

func TestAttributedSpendBatchesMoreThanFiftyThousandFactsWithoutDroppingOrDoubleCharging(t *testing.T) {
	s, account, owner := attributionFixture(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	// Keep this isolated ledger cold through the first read. A background
	// auto-analyze used to make this regression intermittent.
	if _, err := s.control.db.Exec("ALTER TABLE console_sub_spend_logs SET (autovacuum_enabled=false)"); err != nil {
		t.Fatal(err)
	}
	const count = 50002
	facts := make([]Fact, 0, count+3)
	for i := 0; i < count; i++ {
		fact := attributedFact(fmt.Sprintf("large-%06d", i), "caller", now.Add(-time.Hour))
		if i >= count/2 {
			fact.Model = "second-model"
			fact.UpstreamModel = "second-model"
		}
		facts = append(facts, fact)
	}
	// Duplicate claims straddle batch boundaries. Both must remain unassigned.
	facts[0].BillingRequestIDs = []string{"client:duplicate"}
	facts[5000].BillingRequestIDs = []string{"client:duplicate"}
	outside := attributedFact("outside-caller", "another-key", now.Add(-time.Hour))
	outside.BillingRequestIDs = []string{"client:large-010000"}
	facts = append(facts, outside)
	// A matched billing observation with a completion outside the requested range
	// must not enter either the page count or sums.
	billing := attributedFact("finished-after-cutoff", "caller", now.Add(-time.Hour))
	completion := billing
	completion.Kind = "attempt"
	completion.EventID = "late-completion"
	completion.AtMS = now.Add(time.Second).UnixMilli()
	facts = append(facts, billing, completion)
	if err := s.engine.Import(ctx, "large-billing-facts", "v1", facts); err != nil {
		t.Fatal(err)
	}
	_, err := s.control.db.Exec(`INSERT INTO console_sub_spend_logs(account_id,key_id,log_id,at_ms,actual_cost,request_id,model) SELECT $1,42,n+1,$2,0.01,'client:large-'||lpad(n::text,6,'0'),$3 FROM generate_series(0,$4::int-1) n`, account, now.UnixMilli(), checkModel, count)
	if err != nil {
		t.Fatal(err)
	}
	storeAttributedLog(t, s, account, "duplicate", "99", count+10)
	filter := QueryFilter{SourceID: "source", KeyID: "caller"}
	from, to := now.Add(-24*time.Hour).Unix(), now.Unix()
	start := time.Now()
	rows, err := s.attributedChannelSpend(ctx, owner, filter, from, to)
	if err != nil {
		t.Fatal(err)
	}
	total, matched, ambiguous := 0, 0, 0
	amount := 0.0
	for _, row := range rows {
		total += row.Total
		matched += row.Matched
		ambiguous += row.Ambiguous
		amount += row.MatchedAmount
	}
	if total != count || matched != count-3 || ambiguous != 3 || amount != 499.99 {
		t.Fatalf("incomplete/multiplied total=%d matched=%d ambiguous=%d amount=%.8f", total, matched, ambiguous, amount)
	}
	if len(rows) != 2 {
		t.Fatal("model groups lost", rows)
	}
	t.Logf("facts=%d batches=%d duration=%s", count, (count+billingFactBatchSize-1)/billingFactBatchSize, time.Since(start))
	if _, err := s.control.db.Exec("ANALYZE console_sub_spend_logs"); err != nil {
		t.Fatal(err)
	}
	// The temp relation must be rolled back and reusable, and model scope isolated.
	filter.Model = "second-model"
	rows, err = s.attributedChannelSpend(ctx, owner, filter, from, to)
	if err != nil || len(rows) != 1 || rows[0].Amount == nil || *rows[0].Amount != 250.01 {
		t.Fatal("model scoped total", rows, err)
	}
}

func TestAttributedSpendMatchesExactAccountKeyAndReceiptTuple(t *testing.T) {
	s, account, owner := attributionFixture(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	facts := []Fact{attributedFact("exact-a", "caller", now.Add(-time.Minute)), attributedFact("exact-b", "caller", now.Add(-time.Minute))}
	// Multiple headers can identify one receipt; never multiply its charge.
	facts[0].BillingRequestIDs = []string{"client:exact-a", "client:exact-a"}
	if err := s.engine.Import(ctx, "exact-tuples", "1", facts); err != nil {
		t.Fatal(err)
	}
	storeAttributedLog(t, s, account, "exact-a", "0.10", 1)
	storeAttributedLog(t, s, account, "exact-b", "0.20", 2)
	// Another upstream key may reuse the same request ID. It is neither this
	// request's cost nor evidence that this request has two receipts.
	_, err := s.control.db.Exec(`INSERT INTO console_sub_spend_logs(account_id,key_id,log_id,at_ms,actual_cost,request_id,model) VALUES($1,999,3,$2,99,'client:exact-a',$3),($1,999,4,$2,88,'client:exact-b',$3)`, account, now.UnixMilli(), checkModel)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.attributedChannelSpend(ctx, owner, QueryFilter{SourceID: "source", KeyID: "caller"}, now.Add(-time.Hour).Unix(), now.Unix())
	if err != nil || len(rows) != 1 || rows[0].Amount == nil || *rows[0].Amount != 0.30 || rows[0].Matched != 2 || rows[0].Ambiguous != 0 {
		t.Fatal(rows, err)
	}
}

func TestUnmatched2xxRequiresOneFailedCompletionWithoutUsage(t *testing.T) {
	s, account, owner := attributionFixture(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	at := now.Add(-10 * time.Minute)
	var facts []Fact
	for _, id := range []string{"failed", "no-header", "paid-failure", "no-terminal", "success", "with-usage", "ambiguous", "non-2xx"} {
		b := attributedFact(id, "caller", at)
		b.Status = 200
		if id == "no-header" {
			b.BillingRequestIDs = nil
			b.Status = 206
		}
		if id == "non-2xx" {
			b.Status = 403
		}
		facts = append(facts, b)
		if id == "no-terminal" {
			continue
		}
		a := b
		a.Kind, a.EventID, a.AtMS = "attempt", "end-"+id, b.AtMS+10
		a.Status, a.Outcome = 400, "failed/upstream_response_failed"
		if id == "success" {
			a.Status, a.Outcome = 200, "success"
		}
		if id == "with-usage" {
			n := int64(5)
			a.InputTokens = &n
		}
		facts = append(facts, a)
		if id == "ambiguous" {
			a.EventID += "-again"
			facts = append(facts, a)
		}
	}
	if err := s.engine.Import(ctx, "response-failures", "v1", facts); err != nil {
		t.Fatal(err)
	}
	storeAttributedLog(t, s, account, "paid-failure", "0.25", 1)
	if err := s.queueAccountSpendWindow(ctx, account, now.Add(-time.Hour).UnixMilli(), now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.control.db.Exec(`UPDATE console_sub_account_spend_cache SET covered_from=$2,covered_to=$3,checked_at=$3 WHERE account_id=$1`, account, now.Add(-time.Hour).UnixMilli(), now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	read := func(window time.Duration) attributedSpend {
		t.Helper()
		rows, err := s.readAttributedChannelSpend(ctx, owner, QueryFilter{KeyID: "caller"}, now.Add(-window).Unix(), now.Unix(), nil)
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		return rows[0]
	}
	// Seek, full projection and raw history must produce identical evidence.
	for _, window := range []time.Duration{time.Hour, 2 * time.Hour} {
		row := read(window)
		if row.Failed2xxNoUsage != 2 || row.MissingStatuses["206"] != 1 || row.AbsentStatuses["200"] != 4 || row.AbsentStatuses["403"] != 1 ||
			row.Matched != 1 || row.MatchedAmount != .25 || row.Ambiguous != 1 || row.ConfirmedUnbilled != 0 || row.Amount != nil {
			t.Fatalf("wrong coverage for %v: %+v", window, row)
		}
	}
	if _, err := s.engine.DB.Exec("UPDATE meta SET value='false' WHERE name='billing_projection_complete'"); err != nil {
		t.Fatal(err)
	}
	if row := read(time.Hour); row.Failed2xxNoUsage != 2 {
		t.Fatal(row)
	}
	storeAttributedLog(t, s, account, "failed", "0.05", 2)
	if row := read(time.Hour); row.Failed2xxNoUsage != 1 || row.MatchedAmount != .30 || row.AbsentStatuses["200"] != 3 {
		t.Fatal("late charge lost", row)
	}
}
