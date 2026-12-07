package main

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"time"
)

const (
	siteProbeInitialConcurrency = 2
	siteProbeMaxConcurrency     = 100
	siteProbeMaxConfiguredRPM   = 480
	siteProbeTuningLifetime     = 24 * time.Hour
	siteProbeScopedRPMEvidence  = 1
)

type siteProbeProfile struct {
	id               string
	concurrency, rpm int
}

func modelProbeProfile(base string, limits subProbeLimits) siteProbeProfile {
	p := siteProbeProfile{
		concurrency: probeCeiling(limits.DeclaredConcurrency, limits.Concurrency, siteProbeMaxConcurrency, siteProbeMaxConcurrency),
		rpm:         probeCeiling(limits.DeclaredRPM, limits.RPM, 0, siteProbeMaxConfiguredRPM),
	}
	p.id = tokenHash(base + "\n" + strconv.Itoa(p.concurrency) + "\n" + strconv.Itoa(p.rpm))
	return p
}

func (p siteProbeProfile) floor() int { return min(siteProbeInitialConcurrency, p.concurrency) }

type siteProbeTuning struct {
	Profile         string
	Batch           string
	Revision        int64
	Current         int
	Stable          int
	Verified        []int
	RPM             int
	RPMLimitedAt    time.Time
	RPMEvidence     int `json:",omitempty"`
	Upper           int
	UpdatedAt       time.Time
	PreviousGoodput float64
	Healthy         map[string]int64
	Window          siteProbeWindow
	LastOtherHTTP   time.Time         `json:",omitzero"`
	Ambiguous429    *siteProbe429Wave `json:",omitempty"`
}

type siteProbeWindow struct {
	Started        time.Time
	Samples        int
	Successes      int
	Peak           int
	Paced          bool
	Backlog        bool
	Comparable     int
	Degraded       int
	DegradedGroups map[int64]bool
	DegradedModels map[string]bool
	Healthy        map[string]int64

	Unauthorized     int `json:",omitempty"`
	UnauthorizedPeak int `json:",omitempty"`
}

func (p siteProbeProfile) apply(t siteProbeTuning, batch string, now time.Time) (siteProbeTuning, bool) {
	if t.Profile != p.id || t.Current < p.floor() || t.UpdatedAt.Before(now.Add(-siteProbeTuningLifetime)) {
		return siteProbeTuning{
			Profile: p.id, Batch: batch, Revision: t.Revision + 1,
			Current: p.floor(), Stable: p.floor(), Upper: p.concurrency, UpdatedAt: now,
		}, true
	}
	changed := false
	if batch != "" && t.Batch != batch {
		t.Batch, t.Current = batch, t.Stable
		t.Revision++
		t.PreviousGoodput, t.Window = 0, siteProbeWindow{}
		changed = true
	}
	// Older releases learned a site-wide RPM from unscoped 429s. Keep
	// verified concurrency and the separate persisted Retry-After, not
	// the ambiguous RPM estimate.
	legacyRPM := t.RPM > 0 && t.RPMEvidence < siteProbeScopedRPMEvidence
	if legacyRPM || t.RPM > 0 && t.RPMLimitedAt.Before(now.Add(-siteProbeTuningLifetime)) {
		t.RPM = 0
		t.RPMLimitedAt = time.Time{}
		t.RPMEvidence = 0
		if legacyRPM {
			// Resume conservatively, rather than jumping straight from a
			// mislearned single-digit RPM to the previous exploration level.
			t.Current = p.floor()
		}
		t.Revision++
		t.Window, t.PreviousGoodput = siteProbeWindow{}, 0
		return t, true
	}
	return t, changed
}

func (p siteProbeProfile) effectiveRPM(t siteProbeTuning) int {
	rpm := p.rpm
	if rpm == 0 {
		rpm = 30 * t.Current
		if t.Current <= siteProbeInitialConcurrency {
			rpm = 30
		}
	}
	if t.RPM > 0 {
		rpm = min(rpm, t.RPM)
	}
	return rpm
}

type siteProbeLimitKind string

const (
	siteProbeCooldownOnly     siteProbeLimitKind = "unscoped"
	siteProbeRateLimit        siteProbeLimitKind = "account_rpm"
	siteProbeConcurrencyLimit siteProbeLimitKind = "account_concurrency"
	siteProbeGroupLimit       siteProbeLimitKind = "group_or_key"
)

func (t *siteProbeTuning) backoff(p siteProbeProfile, kind siteProbeLimitKind, now time.Time) bool {
	if kind != siteProbeRateLimit && kind != siteProbeConcurrencyLimit {
		return false
	}
	t.UpdatedAt = now
	t.Revision++
	t.Window, t.PreviousGoodput = siteProbeWindow{}, 0
	if kind == siteProbeConcurrencyLimit {
		if t.Current <= p.floor() {
			return false
		}
		t.Upper = t.Current - 1
		t.Current = max(p.floor(), t.Current-max(1, (t.Current+3)/4))
		t.retainVerified(p, t.Current)
		return true
	}
	rpm := p.effectiveRPM(*t)
	t.RPM = max(1, rpm-max(1, rpm/4))
	t.RPMLimitedAt = now
	t.RPMEvidence = siteProbeScopedRPMEvidence
	return t.RPM < rpm
}

func (t *siteProbeTuning) retainVerified(p siteProbeProfile, ceiling int) {
	if t.Stable > ceiling {
		t.Stable = p.floor()
	}
	t.Verified = slices.DeleteFunc(t.Verified, func(level int) bool {
		if level > ceiling {
			return true
		}
		t.Stable = max(t.Stable, level)
		return false
	})
}

type siteProbeSample struct {
	group        int64
	model        string
	started      time.Time
	duration     time.Duration
	peak         int
	paced        bool
	backlog      bool
	success      bool
	unauthorized bool
	unavailable  bool
}

func (t *siteProbeTuning) observe(p siteProbeProfile, sample siteProbeSample, now time.Time) {
	t.UpdatedAt = now
	w := &t.Window
	if w.Started.IsZero() || sample.started.Before(w.Started) {
		w.Started = sample.started
	}
	w.Samples++
	if sample.unauthorized {
		w.Unauthorized++
		w.UnauthorizedPeak = max(w.UnauthorizedPeak, sample.peak)
	}
	w.Paced = w.Paced || sample.paced
	w.Backlog = w.Backlog || sample.backlog
	key := strconv.FormatInt(sample.group, 10) + ":" + sample.model
	if baseline := t.Healthy[key]; baseline > 0 && !sample.unauthorized {
		w.Comparable++
		if sample.unavailable || sample.success && sample.duration > max(2*time.Second, 2*time.Duration(baseline)*time.Millisecond) {
			w.Degraded++
			rememberProbeEvidence(&w.DegradedGroups, sample.group, true)
			rememberProbeEvidence(&w.DegradedModels, sample.model, true)
		}
	}
	if sample.success {
		w.Peak = max(w.Peak, sample.peak)
		w.Successes++
		latency := max(1, sample.duration.Milliseconds())
		if prior := w.Healthy[key]; prior > 0 {
			latency = (prior + latency) / 2
		}
		rememberProbeEvidence(&w.Healthy, key, latency)
	}
	if w.Samples < min(50, max(4, t.Current/2)) {
		return
	}
	defer func() { t.Window = siteProbeWindow{} }()
	if t.Current > p.floor() && len(w.DegradedGroups) >= 2 && len(w.DegradedModels) >= 2 && 3*w.Degraded >= w.Comparable {
		t.Upper = t.Current - 1
		t.retainVerified(p, t.Upper)
		t.Current = t.Stable
		t.Revision++
		t.PreviousGoodput = 0
		return
	}
	responses := w.Successes + w.Unauthorized
	if responses < 2 || max(w.Peak, w.UnauthorizedPeak) < t.Current && !w.Paced {
		return
	}
	goodput := float64(responses) / max(0.001, now.Sub(w.Started).Seconds())
	if t.PreviousGoodput > 0 && goodput < 1.05*t.PreviousGoodput {
		return
	}
	// A 401 measures request turnover. Keep stable capacity tied to
	// successful model responses at a saturated level.
	if w.Successes >= 2 && w.Peak >= t.Current {
		t.Stable = max(t.Stable, t.Current)
		if !slices.Contains(t.Verified, t.Current) {
			t.Verified = append(t.Verified, t.Current)
		}
	}
	for key, latency := range w.Healthy {
		rememberProbeEvidence(&t.Healthy, key, latency)
	}
	if t.Current < t.Upper && w.Backlog {
		t.PreviousGoodput = goodput
		t.Current = min(2*t.Current, t.Upper)
	}
}

// Keep per-account tuning small even on sites with very large catalogs.
func rememberProbeEvidence[K comparable, V any](entries *map[K]V, key K, value V) {
	if _, present := (*entries)[key]; !present && len(*entries) >= 64 {
		return
	}
	if *entries == nil {
		*entries = make(map[K]V)
	}
	(*entries)[key] = value
}

// The dispatcher limits locally claimed models. The database remains the
// authority for actual HTTP slots and cooldown across processes.
type siteProbeDispatch struct {
	mu                sync.Mutex
	tuning            siteProbeTuning
	active, remaining int
	changed           chan struct{}
}

func newSiteProbeDispatch(total int, initial siteProbeTuning) *siteProbeDispatch {
	return &siteProbeDispatch{tuning: initial, remaining: total, changed: make(chan struct{})}
}

func (d *siteProbeDispatch) notify() {
	close(d.changed)
	d.changed = make(chan struct{})
}

func (d *siteProbeDispatch) update(tuning siteProbeTuning) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if tuning.Revision > d.tuning.Revision || tuning.Revision == d.tuning.Revision && tuning.Current > d.tuning.Current {
		d.tuning.Revision, d.tuning.Current = tuning.Revision, tuning.Current
		d.notify()
	}
}

func (d *siteProbeDispatch) start(ctx context.Context) bool {
	for ctx.Err() == nil {
		d.mu.Lock()
		if d.active < d.tuning.Current {
			d.active++
			d.mu.Unlock()
			return true
		}
		changed := d.changed
		d.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-changed:
		}
	}
	return false
}

func (d *siteProbeDispatch) take() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.remaining--
}

func (d *siteProbeDispatch) finish() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.active--
	d.notify()
}

type siteProbeObservation struct {
	dispatch *siteProbeDispatch
	group    int64
	model    string
	sample   *siteProbeSample
	slot     siteProbeReservation
}

type siteProbeObservationKey struct{}

func (o *siteProbeObservation) capture(slot siteProbeReservation, started time.Time, unavailable bool) {
	if o == nil || o.sample != nil {
		return
	}
	o.slot = slot
	o.sample = &siteProbeSample{group: o.group, model: o.model, started: started,
		duration: time.Since(started), peak: slot.peak, paced: slot.paced, unavailable: unavailable}
}

func (d *siteProbeDispatch) hasBacklog() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.remaining > 0
}
