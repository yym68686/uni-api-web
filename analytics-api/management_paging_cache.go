package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"slices"
	"sync"
)

const managementPagingBytes = 24 << 20
const managementPagingEntries = 12
const managementPagingExpandedLimit = 16 << 20

// Small inputs keep the fast decoded path. Large directories are never kept
// as object graphs. Account for the actual retained allocation independently
// of the transient decode limit.
func (d *managementListPagingData) index(body []byte) bool {
	if json.Unmarshal(body, &d.data) != nil {
		return false
	}
	d.site = make(map[string]subTarget)
	for _, a := range d.data.Input.Accounts {
		for _, t := range a.Targets {
			d.site[qualityGroupID(a.ID, t.GroupID)] = t
		}
	}
	d.headers = managementAccountHeaders(d.data.Input.Accounts)
	return true
}
func (d *managementListPagingData) expand(ctx context.Context) (*managementListPagingData, bool) {
	body, ok := unpackManagementData(ctx, d.packed, d.expanded, managementPagingExpandedLimit)
	if !ok {
		return nil, false
	}
	out := new(managementListPagingData)
	return out, out.index(body) && ctx.Err() == nil
}

type managementPagingDirectories struct {
	mu      sync.Mutex
	order   []string
	entries map[string]managementPagingDirectoryEntry
	data    map[string]*managementPagingSharedData
	bytes   int
}

type managementPagingDirectoryEntry struct {
	managementComputedPage
	dataKey string
	reset   bool
}

type managementPagingSharedData struct {
	list        managementListPagingData
	refs, bytes int
}

func (c *managementPagingDirectories) get(key string) (managementComputedPage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if ok {
		if i := slices.Index(c.order, key); i >= 0 {
			c.order = append(slices.Delete(c.order, i, i+1), key)
		}
	}
	return e.managementComputedPage, ok
}

func (c *managementPagingDirectories) put(key, dataKey string, proof *managementFreshProof, page managementComputedPage, body []byte, reset bool) (stored, shared bool) {
	// Decode outside the lock on a miss; publish the complete detached graph
	// together with its first reference. Get never sees an incomplete entry.
	c.mu.Lock()
	data := c.data[dataKey]
	c.mu.Unlock()
	if data == nil {
		data = &managementPagingSharedData{}
		if len(body) > managementPagingExpandedLimit {
			return false, false
		}
		if len(body) > 8<<20 {
			var buf bytes.Buffer
			w, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
			if _, err := w.Write(body); err != nil || w.Close() != nil || buf.Len() > 4<<20 {
				return false, false
			}
			data.list.packed = bytes.Clone(buf.Bytes())
			data.list.expanded = len(body)
			data.bytes = cap(data.list.packed) + 1024
		} else {
			if !data.list.index(body) {
				return false, false
			}
			data.bytes = 2*len(body) + 768*len(data.list.site)
		}
	}
	if page.Bytes+data.bytes > managementPagingBytes {
		return false, false
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]managementPagingDirectoryEntry)
		c.data = make(map[string]*managementPagingSharedData)
	}
	if current := c.data[dataKey]; current != nil {
		data, shared = current, true
	} else {
		// The last reference may have been evicted while we were unlocked.
		data.refs = 0
		c.data[dataKey] = data
		c.bytes += data.bytes
	}
	data.refs++
	if _, exists := c.entries[key]; exists {
		c.remove(slices.Index(c.order, key))
	}
	for len(c.order) >= managementPagingEntries || c.bytes+page.Bytes > managementPagingBytes {
		i := slices.IndexFunc(c.order, func(k string) bool { return c.entries[k].reset })
		if i < 0 {
			if reset {
				// Maintenance may not evict interactive filter directories.
				c.release(dataKey)
				return false, false
			}
			i = 0
		}
		c.remove(i)
	}
	page.ListPlan.data = &data.list
	page.Proof = managementRetainedProof(*proof)
	c.entries[key] = managementPagingDirectoryEntry{page, dataKey, reset}
	c.order = append(c.order, key)
	c.bytes += page.Bytes
	return true, shared
}

func (c *managementPagingDirectories) release(key string) {
	data := c.data[key]
	data.refs--
	if data.refs == 0 {
		delete(c.data, key)
		c.bytes -= data.bytes
	}
}

func (c *managementPagingDirectories) remove(i int) {
	key := c.order[i]
	entry := c.entries[key]
	c.order = slices.Delete(c.order, i, i+1)
	delete(c.entries, key)
	c.bytes -= entry.Bytes
	c.release(entry.dataKey)
}
