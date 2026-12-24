package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
)

const keyPriceSchema = `
CREATE TABLE key_price_overrides (
 source_id text NOT NULL, key_id text NOT NULL, model text NOT NULL,
 document jsonb NOT NULL, PRIMARY KEY(source_id,key_id,model));
CREATE TABLE key_price_history (
 id bigserial PRIMARY KEY, source_id text NOT NULL, key_id text NOT NULL, model text NOT NULL,
 operation_id text UNIQUE NOT NULL, actor text NOT NULL, previous jsonb, document jsonb NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT current_timestamp);
CREATE INDEX key_price_latest ON key_price_history(source_id,key_id,model,id DESC);`

// Keep the original analytics schema checksum stable on existing installations.
func migrateKeyPrices(ctx context.Context, tx *sql.Tx) error {
	const version = "key_prices_1"
	checksum := fmt.Sprintf("%x", sha256.Sum256([]byte(keyPriceSchema)))
	var saved string
	err := tx.QueryRowContext(ctx, "SELECT checksum FROM schema_versions WHERE version=$1", version).Scan(&saved)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err = tx.ExecContext(ctx, keyPriceSchema); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO schema_versions(version,checksum) VALUES($1,$2)", version, checksum)
	} else if err == nil && saved != checksum {
		return errors.New("key price migration checksum changed")
	}
	return err
}

type priceScope struct {
	Source string `json:"source_id"`
	Key    string `json:"key_id"`
}

// Rates move together. A partial JSON object must never turn a missing price
// into a zero rate. Other switches and the percentage inherit independently.
type overrideRates struct {
	Input    *float64 `json:"input"`
	Output   *float64 `json:"output"`
	Read     *float64 `json:"cache_read"`
	Write    *float64 `json:"cache_write"`
	Hour     *float64 `json:"cache_write_1h"`
	Verified *bool    `json:"verified"`
	Origin   string   `json:"origin,omitempty"`
}
type priceOverride struct {
	Rates  *overrideRates `json:"rates,omitempty"`
	Sale   *float64       `json:"sale_percent,omitempty"`
	Charge *bool          `json:"charge_cache_write,omitempty"`
	Long   *bool          `json:"long_context_premium,omitempty"`
}

func (o priceOverride) apply(p Price) (Price, error) {
	if r := o.Rates; r != nil {
		if r.Input == nil || r.Output == nil || r.Read == nil || r.Write == nil || r.Hour == nil || r.Verified == nil || len(r.Origin) > 768 || strings.ContainsAny(r.Origin, "\r\n\x00") {
			return Price{}, errors.New("incomplete model rates")
		}
	}
	p = o.merge(p)
	return p, validatePrice(p)
}

// Only use after validation by apply, including when loading persisted rows.
func (o priceOverride) merge(p Price) Price {
	if r := o.Rates; r != nil {
		p.Input, p.Output, p.CacheRead, p.CacheWrite, p.CacheWrite1h, p.Verified, p.Source = *r.Input, *r.Output, *r.Read, *r.Write, *r.Hour, *r.Verified, "manual"
	}
	if o.Sale != nil {
		p.SalePercent = o.Sale
	}
	if o.Charge != nil {
		p.ChargeCacheWrite = o.Charge
	}
	if o.Long != nil {
		p.LongContextPremium = o.Long
	}
	p.PromptPriceTier = catalogPromptPriceTier(p.Model)
	if p.PromptPriceTier != nil {
		v := false
		p.LongContextPremium = &v
	}
	return p
}

// The previous console stored overrides by upstream family. Keep those fields
// intact as defaults. A requested rule is a separate, sparse override against
// global prices. Even a public ID identical to its upstream can be edited
// without repricing other names routed to the same upstream.
type storedKeyPrice struct {
	priceOverride
	Requested *priceOverride `json:"requested,omitempty"`
}

type priceBook struct {
	requested    map[priceScope]map[string]priceOverride
	longRequests map[string]bool
	global       map[string]Price
	byKey        map[priceScope]map[string]Price
	overrides    map[priceScope]map[string]priceOverride
	tiers        []Price
}

func (b priceBook) prices(scope priceScope) map[string]Price {
	if m := b.byKey[scope]; m != nil {
		return m
	}
	return b.global
}

// requestPrice keeps the actual upstream's token policy and uses the full
// client-facing model as the identity of an explicit price. No prefix match
// is allowed for requested rules, including when upstream_model is absent.
func (b priceBook) requestPrice(scope priceScope, model, upstream string) (string, Price) {
	rule, requested := b.requested[scope][model]
	exact := b.global[model]
	if !requested && exact.Source != "manual-exact" {
		return lookupUsagePrice(b.prices(scope), model, upstream)
	}
	name, p := lookupUsagePrice(b.global, model, upstream)
	if exact.Source == "manual-exact" {
		p = exact
		p.Model = name
	}
	if !requested {
		rule = b.overrides[scope][name]
	}
	return model, rule.merge(p)
}

func (e *Engine) priceBook(ctx context.Context, f QueryFilter) (priceBook, error) {
	prices, err := e.readPrices(ctx, false)
	if err != nil {
		return priceBook{}, err
	}
	b := priceBook{requested: map[priceScope]map[string]priceOverride{}, longRequests: map[string]bool{}, global: map[string]Price{}, byKey: map[priceScope]map[string]Price{}, overrides: map[priceScope]map[string]priceOverride{}, tiers: prices}
	tierSeen := map[string]bool{}
	for _, p := range prices {
		b.global[p.Model] = p
		if p.Source == "manual-exact" && p.chargesLongContextPremium() {
			b.longRequests[p.Model] = true
		}
		if p.Verified && p.promptPriceTier() != nil {
			tierSeen[p.Model] = true
		}
	}
	// The public cost multiple continues to use catalog tiers even when a
	// configured price disables its own long-context premium.
	addTier := func(p Price) {
		if !tierSeen[p.Model] && p.Verified && p.promptPriceTier() != nil {
			b.tiers = append(b.tiers, p)
			tierSeen[p.Model] = true
		}
	}
	for _, p := range officialPriceMap {
		addTier(p)
	}
	where, args := sourceWhere([]string{"true"}, nil, f)
	if f.KeyID != "" && f.KeyID != "all" {
		where = append(where, "key_id=?")
		args = append(args, f.KeyID)
	}
	rows, err := e.DB.QueryContext(ctx, "SELECT source_id,key_id,model,document FROM key_price_overrides WHERE "+strings.Join(where, " AND "), args...)
	if err != nil {
		return b, err
	}
	defer rows.Close()
	for rows.Next() {
		var scope priceScope
		var model string
		var raw []byte
		var o storedKeyPrice
		if err = rows.Scan(&scope.Source, &scope.Key, &model, &raw); err != nil {
			return b, err
		}
		if err = json.Unmarshal(raw, &o); err != nil {
			return b, err
		}
		if b.byKey[scope] == nil {
			m := make(map[string]Price, len(prices))
			for name, p := range b.global {
				m[name] = p
			}
			b.byKey[scope] = m
			b.overrides[scope] = map[string]priceOverride{}
		}
		if o.priceOverride != (priceOverride{}) {
			b.overrides[scope][model] = o.priceOverride
		}
		if o.Requested != nil {
			if _, err = o.Requested.apply(Price{Model: model}); err != nil {
				return b, err
			}
			if b.requested[scope] == nil {
				b.requested[scope] = map[string]priceOverride{}
			}
			b.requested[scope][model] = *o.Requested
			if o.Requested.Long != nil && *o.Requested.Long {
				b.longRequests[model] = true
			}
		}
	}
	if err = rows.Err(); err != nil {
		return b, err
	}
	for scope, overrides := range b.overrides {
		for name, o := range overrides {
			_, p := lookupUsagePrice(b.global, name, "")
			p.Model = name
			if p, err = o.apply(p); err != nil {
				return b, err
			}
			b.byKey[scope][name] = p
			addTier(p)
		}
	}
	return b, nil
}

type priceMutation struct {
	priceScope
	Model     string         `json:"model"`
	Operation string         `json:"operation_id"`
	Version   string         `json:"version"`
	Override  *priceOverride `json:"override"`
}
type modelPriceMutation struct {
	priceMutation
	Exact            bool   `json:"exact,omitempty"`
	Reference        string `json:"reference,omitempty"`
	ReferenceVersion string `json:"reference_version,omitempty"`
}
type keyPriceView struct {
	Requested map[string]priceOverride `json:"requested"`
	Upstreams map[string][]string      `json:"upstreams"`
	priceScope
	Data       []Price                  `json:"data"`
	Base       map[string]Price         `json:"base"`
	Overrides  map[string]priceOverride `json:"overrides"`
	Versions   map[string]string        `json:"versions"`
	Operations map[string]string        `json:"operations"`
	Aliases    map[string][]string      `json:"aliases"`
	ReadOnly   bool                     `json:"read_only"`
}

func (e *Engine) keyPriceView(ctx context.Context, scope priceScope, history bool) (keyPriceView, error) {
	v := keyPriceView{priceScope: scope, Operations: map[string]string{}, Versions: map[string]string{}, Aliases: map[string][]string{}}
	book, err := e.priceBook(ctx, QueryFilter{SourceID: scope.Source, KeyID: scope.Key})
	if err != nil {
		return v, err
	}
	v.Base = book.global
	v.Upstreams = map[string][]string{}
	v.Requested = book.requested[scope]
	if v.Requested == nil {
		v.Requested = map[string]priceOverride{}
	}
	v.Overrides = book.overrides[scope]
	if v.Overrides == nil {
		v.Overrides = map[string]priceOverride{}
	}
	rows, err := e.DB.QueryContext(ctx, `SELECT DISTINCT ON (model) model,operation_id FROM key_price_history WHERE source_id=? AND key_id=? ORDER BY model,id DESC`, scope.Source, scope.Key)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var model, op string
		if err = rows.Scan(&model, &op); err != nil {
			return v, err
		}
		v.Operations[model] = op
	}
	if err = rows.Err(); err != nil {
		return v, err
	}
	prices := book.prices(scope)
	for name, p := range prices {
		v.Data = append(v.Data, p)
		v.Versions[name] = priceVersion(book.global, name, v.Operations[name])
	}
	for model, op := range v.Operations {
		if _, ok := v.Versions[model]; !ok {
			v.Versions[model] = priceVersion(book.global, model, op)
		}
	}
	if history {
		pairs, err := e.DB.QueryContext(ctx, "SELECT DISTINCT model,upstream_model FROM rollups WHERE source_id=? AND key_id=? AND kind IN ('request','attempt') ORDER BY 1,2", scope.Source, scope.Key)
		if err != nil {
			return v, err
		}
		defer pairs.Close()
		for pairs.Next() {
			var alias, upstream string
			if err = pairs.Scan(&alias, &upstream); err != nil {
				return v, err
			}
			if catalogModelValid(alias) {
				target := strings.TrimSpace(upstream)
				if target == "" {
					target = alias
				}
				if catalogModelValid(target) {
					v.Upstreams[alias] = append(v.Upstreams[alias], target)
				}
			}
			model, _ := lookupUsagePrice(prices, alias, upstream)
			if !catalogModelValid(model) {
				continue
			}
			if _, seen := v.Aliases[model]; !seen {
				if _, ok := prices[model]; !ok {
					v.Data = append(v.Data, Price{Model: model, Source: "fact-discovered"})
				}
			}
			list := v.Aliases[model]
			if len(list) == 0 || list[len(list)-1] != alias {
				v.Aliases[model] = append(list, alias)
			}
		}
		if err = pairs.Err(); err != nil {
			return v, err
		}
	}
	sort.Slice(v.Data, func(i, j int) bool { return v.Data[i].Model < v.Data[j].Model })
	return v, nil
}
func priceVersion(global map[string]Price, model, op string) string {
	_, p := lookupUsagePrice(global, model, "")
	if exact, ok := global[model]; ok && exact.Source == "manual-exact" {
		p = exact
	}
	if _, ok := global[p.Model]; !ok && op == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(mustJSON(p)+"|"+op)))
}

func (e *Engine) saveKeyPrice(ctx context.Context, actor string, m priceMutation) (keyPriceView, error) {
	return e.saveModelPrice(ctx, actor, modelPriceMutation{priceMutation: m})
}

func (e *Engine) saveModelPrice(ctx context.Context, actor string, m modelPriceMutation) (keyPriceView, error) {
	var empty keyPriceView
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(8395016)"); err != nil {
		return empty, err
	}
	view := &Engine{DB: &analyticsDB{DB: e.DB.DB, snapshot: tx.Tx}}
	old, err := view.keyPriceView(ctx, m.priceScope, false)
	if err != nil {
		return empty, err
	}
	before := storedKeyPrice{priceOverride: old.Overrides[m.Model]}
	if exact, ok := old.Requested[m.Model]; ok {
		before.Requested = &exact
	}
	after := before
	if m.Exact {
		after.Requested = m.Override
		// An explicit empty rule bypasses any pre-split family settings.
		// Without a legacy default there is no reason to keep a row.
		if *m.Override == (priceOverride{}) && len(old.Overrides) == 0 {
			after.Requested = nil
		}
	} else {
		after.priceOverride = *m.Override
	}
	if old.Operations[m.Model] == m.Operation && mustJSON(before) == mustJSON(after) {
		return old, nil
	}
	var used bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM key_price_history WHERE operation_id=?)", m.Operation).Scan(&used); err != nil {
		return empty, err
	}
	if used || old.Versions[m.Model] != m.Version || (m.Exact && old.Versions[m.Reference] != m.ReferenceVersion) {
		return empty, errPriceConflict
	}
	doc := mustJSON(after)
	var previous any
	if before != (storedKeyPrice{}) {
		previous = mustJSON(before)
	}
	if doc == "{}" {
		_, err = tx.ExecContext(ctx, "DELETE FROM key_price_overrides WHERE source_id=? AND key_id=? AND model=?", m.Source, m.Key, m.Model)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO key_price_overrides(source_id,key_id,model,document) VALUES(?,?,?,?) ON CONFLICT(source_id,key_id,model) DO UPDATE SET document=excluded.document`, m.Source, m.Key, m.Model, doc)
	}
	if err != nil {
		return empty, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO key_price_history(source_id,key_id,model,operation_id,actor,previous,document) VALUES(?,?,?,?,?,?,?)`, m.Source, m.Key, m.Model, m.Operation, actor, previous, doc); err != nil {
		return empty, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE storage_state SET revision=revision+1 WHERE singleton"); err != nil {
		return empty, err
	}
	next, err := view.keyPriceView(ctx, m.priceScope, false)
	if err != nil {
		return empty, err
	}
	return next, tx.Commit()
}

func (s *Service) priceSource(r *http.Request, source string) (controlSource, string, error) {
	if source == "" || source == "all" {
		return controlSource{}, "", sql.ErrNoRows
	}
	if s.control != nil {
		actor, err := s.controlUser(r)
		if err != nil {
			return controlSource{}, "", err
		}
		src, err := s.control.source(r.Context(), source)
		return src, actor, err
	}
	if source != s.cfg.SourceID {
		return controlSource{}, "", sql.ErrNoRows
	}
	return controlSource{sourceView: sourceView{Base: s.cfg.Upstream}, Key: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")}, "admin", nil
}

func (s *Service) keyPrices(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var m modelPriceMutation
	writing := r.Method == http.MethodPut
	if writing {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&m) != nil || dec.Decode(new(any)) != io.EOF || m.Override == nil ||
			!catalogModelValid(m.Model) || (!m.Exact && canonicalPriceModel(m.Model) != m.Model) ||
			(m.Reference != "" && !catalogModelValid(m.Reference)) ||
			len(m.Operation) < 8 || len(m.Operation) > 100 || strings.ContainsAny(m.Operation, "\r\n\x00") {
			http.Error(w, "invalid key price", 400)
			return
		}
		if _, err := m.Override.apply(Price{Model: m.Model}); err != nil {
			http.Error(w, "invalid price", 400)
			return
		}
	} else {
		m.Source = r.URL.Query().Get("source_id")
		m.Key = r.URL.Query().Get("key_id")
	}
	if m.Key == "" || m.Key == "all" || len(m.Key) > 256 || strings.ContainsAny(m.Key, "\x00\r\n") {
		http.Error(w, "invalid scope", 400)
		return
	}
	src, actor, err := s.priceSource(r, m.Source)
	if err != nil {
		http.Error(w, "unknown price source", 403)
		return
	}
	keys, status, err := fetchImportKeys(ctx, src)
	if err != nil {
		http.Error(w, "key directory unavailable", status)
		return
	}
	live := false
	for _, k := range keys {
		if k.ID == m.Key {
			live = true
			break
		}
	}
	if !live {
		var saved bool
		if writing || s.engine.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM key_price_overrides WHERE source_id=? AND key_id=?)", m.Source, m.Key).Scan(&saved) != nil || !saved {
			http.Error(w, "key unavailable", 403)
			return
		}
	}
	var v keyPriceView
	if writing {
		v, err = s.engine.saveModelPrice(ctx, actor, m)
	} else {
		var tx *analyticsTx
		tx, err = s.engine.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err == nil {
			defer tx.Rollback()
			view := &Engine{DB: &analyticsDB{DB: s.engine.DB.DB, snapshot: tx.Tx}}
			v, err = view.keyPriceView(ctx, m.priceScope, true)
			v.ReadOnly = !live
		}
	}
	if errors.Is(err, errPriceConflict) {
		http.Error(w, "price changed", 409)
		return
	}
	if err != nil {
		http.Error(w, "key pricing unavailable", 503)
		return
	}
	writeJSON(w, 200, v)
}

type savedPriceScope struct {
	priceScope
	Count int `json:"count"`
}

func (s *Service) savedPriceScopes(r *http.Request) ([]savedPriceScope, error) {
	ids, err := s.analyticsSources(r)
	if err != nil {
		return nil, err
	}
	if s.control == nil {
		ids = []string{s.cfg.SourceID}
	}
	where, args := sourceWhere([]string{"true"}, nil, QueryFilter{SourceIDs: ids})
	rows, err := s.engine.DB.QueryContext(r.Context(), "SELECT source_id,key_id,count(*) FILTER(WHERE document <> '{\"requested\":{}}'::jsonb) FROM key_price_overrides WHERE "+strings.Join(where, " AND ")+" GROUP BY source_id,key_id ORDER BY source_id,key_id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	scopes := []savedPriceScope{}
	for rows.Next() {
		var item savedPriceScope
		if err = rows.Scan(&item.Source, &item.Key, &item.Count); err != nil {
			return nil, err
		}
		scopes = append(scopes, item)
	}
	return scopes, rows.Err()
}
