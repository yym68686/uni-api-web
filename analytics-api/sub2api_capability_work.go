package main

import (
	"context"
	"sync"
	"sync/atomic"
)

// All capability requests for a job share a bounded worker pool. Transport
// admission still enforces the live account RPM, cooldown and HTTP slots,
// including when another job (e.g. fingerprinting) also uses the account.
type siteCapabilityPool struct {
	limit int
	jobs  chan func()
	wg    sync.WaitGroup
}

func (s *Service) siteCapabilityWorkers(ctx context.Context, id string) (*siteCapabilityPool, error) {
	budget, err := s.readSiteModelBudget(ctx, id, 0)
	if err != nil {
		return nil, err
	}
	// Like the capability transport, consume existing tuning without starting
	// a new learning batch or resetting the current concurrency.
	budget.batch = ""
	tuning, err := s.siteProbeInitialTuning(ctx, budget)
	if err != nil {
		return nil, err
	}
	return newSiteCapabilityPool(max(1, min(budget.concurrency, tuning.Current))), nil
}

func newSiteCapabilityPool(limit int) *siteCapabilityPool {
	p := &siteCapabilityPool{limit: limit, jobs: make(chan func())}
	for range limit {
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			for run := range p.jobs {
				run()
			}
		}()
	}
	return p
}

func (p *siteCapabilityPool) close() {
	close(p.jobs)
	p.wg.Wait()
}

// The producer waits for a free worker, not for a whole batch. A group-wide
// compaction search keeps one candidate in flight so it can short-circuit
// without paying for siblings. Independent model checks can use all slots.
func (p *siteCapabilityPool) probe(ctx context.Context, count int, parallel bool, run func(int) bool) {
	var done sync.WaitGroup
	var stopped atomic.Bool
	for i := range count {
		if stopped.Load() || ctx.Err() != nil {
			break
		}
		done.Add(1)
		select {
		case p.jobs <- func() {
			defer done.Done()
			if ctx.Err() == nil && !stopped.Load() && !run(i) {
				stopped.Store(true)
			}
		}:
		case <-ctx.Done():
			done.Done()
		}
		if !parallel {
			done.Wait()
		}
	}
	done.Wait()
}

func runSiteWork[T any](ctx context.Context, limit int, work []T, run func(T) error) error {
	jobs := make(chan T)
	var workers sync.WaitGroup
	var once sync.Once
	var first error
	for range min(limit, len(work)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for item := range jobs {
				if ctx.Err() == nil {
					if err := run(item); err != nil {
						once.Do(func() { first = err })
					}
				}
			}
		}()
	}
send:
	for _, item := range work {
		select {
		case jobs <- item:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	workers.Wait()
	if first != nil {
		return first
	}
	return ctx.Err()
}

func (s *Service) subRunCapabilities(ctx context.Context, id, base, job, kind, run string) error {
	pool, err := s.siteCapabilityWorkers(ctx, id)
	if err != nil {
		return err
	}
	defer pool.close()
	compaction := func() error {
		return s.subTestCompactions(ctx, id, base, job, pool)
	}
	toolUse := func() error {
		return s.subTestAllModelTools(ctx, id, base, job, pool)
	}
	tiers := func() error {
		return s.subTestSiteTiers(ctx, id, base, job, run, pool)
	}
	switch kind {
	case "compaction":
		return compaction()
	case "tool_use":
		return toolUse()
	case "check", "sync":
		return runSiteWork(ctx, 3, []func() error{compaction, toolUse, tiers}, func(run func() error) error { return run() })
	default:
		return nil
	}
}
