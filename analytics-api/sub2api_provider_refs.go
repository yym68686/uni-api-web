package main

import (
	"iter"
	"strings"
)

// Build names once per caller key during this read. The old binding join
// rehashed every account/group for every saved channel (and again for each
// account summary). Keep candidate order and all site matches exactly intact.
type subProviderRefIndex struct {
	refs  []subChannelRef
	byKey map[string]map[string][]int
	sites []string
}

func newSubProviderRefIndex(refs []subChannelRef) *subProviderRefIndex {
	sites := make([]string, len(refs))
	for n, ref := range refs {
		sites[n] = subBindingSite(ref.Base)
	}
	return &subProviderRefIndex{refs: refs, byKey: map[string]map[string][]int{}, sites: sites}
}

func (i *subProviderRefIndex) candidates(provider, key string) []int {
	root := provider
	for _, spec := range channelProtocols {
		if strings.HasSuffix(root, "--"+spec.Protocol) {
			root = strings.TrimSuffix(root, "--"+spec.Protocol)
			break
		}
	}
	lookup, ok := i.byKey[key]
	if !ok {
		lookup = map[string][]int{}
		for n, ref := range i.refs {
			name := subProviderName(ref.Account, ref.Group, key)
			lookup[name] = append(lookup[name], n)
		}
		i.byKey[key] = lookup
	}
	return lookup[root]
}

func (i *subProviderRefIndex) matches(provider, key, base string) []subChannelRef {
	var matched []subChannelRef
	site := subBindingSite(base)
	for _, n := range i.candidates(provider, key) {
		if i.sites[n] == site {
			matched = append(matched, i.refs[n])
		}
	}
	return matched
}

// A generated import ID can identify its original account after the route or
// account moves to a different endpoint. Use the name for display only. The
// site-bound matcher above still controls which evidence a channel can reuse.
func subImportDisplayLabels(providers iter.Seq[string], keys []string, refs []subChannelRef) map[string]string {
	index := newSubProviderRefIndex(refs)
	labels := map[string]string{}
	for provider := range providers {
		if !generatedSubProvider(provider) || strings.HasPrefix(provider, "sub2api-copy-") {
			continue
		}
		refIndex := -1
		for _, key := range keys {
			if key == "" {
				continue
			}
			matches := index.candidates(provider, key)
			if len(matches) == 0 {
				continue
			}
			if len(matches) > 1 || refIndex != -1 && refIndex != matches[0] {
				refIndex = -1
				break
			}
			refIndex = matches[0]
		}
		if refIndex != -1 && refs[refIndex].AccountName != "" {
			labels[provider] = refs[refIndex].AccountName
		}
	}
	return labels
}
