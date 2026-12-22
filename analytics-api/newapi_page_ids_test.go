package main

import (
	"context"
	"reflect"
	"testing"
)

func TestNewAPIPageIDsPreserveOrderDuplicatesAndStableIDs(t *testing.T) {
	s, account, _ := newAPITestService(t)
	page := []newAPILog{{Type: 2, Request: "req-a", Key: 1, At: 100, Group: "team"}, {Type: 2, Request: "req-a", Key: 2, At: 100, Group: "team"}, {Type: 2, Request: "req-b", Key: 1, At: 101, Group: "other"}}
	page = append(page, page[0])
	ctx := context.Background()
	first, err := s.newAPIPageIDs(ctx, account, page)
	if err != nil {
		t.Fatal(err)
	}
	if first[0] != first[3] || first[0].group != first[1].group || first[0].receipt == first[1].receipt || first[0].group == first[2].group {
		t.Fatal("page identity lost", first)
	}
	versions := func() string {
		var rows string
		err := s.control.db.QueryRow(`SELECT string_agg(version,',' ORDER BY version) FROM (
 SELECT xmin::text as version FROM console_site_receipt_ids WHERE account_id=$1 UNION ALL
 SELECT xmin::text FROM console_site_groups WHERE account_id=$1) t`, account).Scan(&rows)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	before := versions()
	again, err := s.newAPIPageIDs(ctx, account, page)
	if before != versions() || err != nil || !reflect.DeepEqual(first, again) {
		t.Fatal("replay changed identity", again, err)
	}
}

func TestNewAPIPageIDsConcurrentWriters(t *testing.T) {
	s, account, _ := newAPITestService(t)
	page := []newAPILog{{Type: 2, Request: "r1", Key: 1, At: 100, Group: "first"}, {Type: 2, Request: "r2", Key: 1, At: 101, Group: "second"}}
	ctx := t.Context()
	type result struct {
		ids []newAPIPageID
		err error
	}
	out := make(chan result, 4)
	for i := range 4 {
		go func() {
			input := page
			if i%2 != 0 {
				input = []newAPILog{page[1], page[0]}
			}
			ids, err := s.newAPIPageIDs(ctx, account, input)
			if err == nil && i%2 != 0 {
				ids[0], ids[1] = ids[1], ids[0]
			}
			out <- result{ids, err}
		}()
	}
	var baseline []newAPIPageID
	for range 4 {
		r := <-out
		if r.err != nil || baseline != nil && !reflect.DeepEqual(baseline, r.ids) {
			t.Fatal("identity race", r.err, r.ids, baseline)
		}
		baseline = r.ids
	}
}
