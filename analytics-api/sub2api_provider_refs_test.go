package main

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
)

func providerReferenceFixture() ([]subChannelRef, []retainedChannel) {
	refs := make([]subChannelRef, 749)
	for n := range refs {
		refs[n] = subChannelRef{Account: fmt.Sprintf("account-%d", n/20), Group: int64(n%20 + 1), Base: fmt.Sprintf("https://site%d.example/tenant", n/20)}
	}
	var channels []retainedChannel
	for n := 0; n < 276; n++ {
		ref := refs[n*7%len(refs)]
		key := fmt.Sprintf("caller-%d", n%8)
		names := subProviderNames(ref.Account, ref.Group, key)
		channels = append(channels, retainedChannel{Provider: names[n%len(names)], KeyID: key, Base: ref.Base + "/v1/responses"})
	}
	return refs, channels
}

func scanProviderRefs(refs []subChannelRef, c retainedChannel) []subChannelRef {
	var matches []subChannelRef
	for _, ref := range refs {
		if matchesSubProvider(c.Provider, ref.Account, ref.Group, c.KeyID) && subBindingSite(c.Base) == subBindingSite(ref.Base) {
			matches = append(matches, ref)
		}
	}
	return matches
}

func TestProviderRefIndexPreservesNamesSitesAndCandidateOrder(t *testing.T) {
	refs, channels := providerReferenceFixture()
	// Duplicate identities and distinct tenant paths must retain the original
	// ordered candidate semantics, even though real IDs are ordinarily unique.
	refs = append(refs, refs[0], subChannelRef{Account: refs[0].Account, Group: refs[0].Group, Base: "https://site0.example/other-tenant"})
	for _, name := range append(subProviderNames(refs[0].Account, refs[0].Group, "caller-0"), subProviderName(refs[0].Account, refs[0].Group, "caller-0")+"--unknown") {
		channels = append(channels, retainedChannel{Provider: name, KeyID: "caller-0", Base: refs[0].Base + "/v1/responses"}, retainedChannel{Provider: name, KeyID: "wrong-caller", Base: refs[0].Base}, retainedChannel{Provider: name, KeyID: "caller-0", Base: "https://site0.example/other-tenant"})
	}
	index := newSubProviderRefIndex(refs)
	for _, c := range channels {
		if got, want := index.matches(c.Provider, c.KeyID, c.Base), scanProviderRefs(refs, c); !reflect.DeepEqual(got, want) {
			t.Fatal("binding changed", c.Provider, got, want)
		}
	}
	if got := newSubProviderRefIndex(nil).matches("unknown", "key", "https://example.test"); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestGeneratedImportDisplayNameSurvivesSiteChangeWithoutBinding(t *testing.T) {
	const caller = "caller"
	ref := subChannelRef{Account: "account", Group: 3, AccountName: "foyego", Base: "https://site.example"}
	provider := subProviderName(ref.Account, ref.Group, caller) + "--responses"
	other := subProviderName(ref.Account, ref.Group, "other-caller")
	src := controlSource{sourceView: sourceView{ID: "source"}}
	snapshot := managementSnapshot{
		Rows:      []managementModel{{Provider: provider, Model: "gemini-4-hydrogen"}},
		Providers: map[string]managementProvider{provider: {Base: "https://different.example"}},
	}
	labels, err := readManagementProviderLabels(t.Context(), nil, src, snapshot, []string{caller}, []subChannelRef{ref})
	if err != nil {
		t.Fatal(err)
	}
	channels := assembleManagementChannels(src, snapshot, nil, nil, "owner", labels)
	if len(channels) != 1 || channels[0].Name != ref.AccountName || channels[0].Provider != provider ||
		channels[0].AccountID != "" || len(channels[0].BoundKeys) != 0 || channels[0].GroupID != 0 {
		t.Fatal("display metadata changed the channel identity or binding", channels)
	}
	if labels := subImportDisplayLabels(slices.Values([]string{other}), []string{caller}, []subChannelRef{ref}); len(labels) != 0 {
		t.Fatal("resolved a different caller's import", labels)
	}
	if labels := subImportDisplayLabels(slices.Values([]string{provider}), []string{caller}, []subChannelRef{ref, ref}); len(labels) != 0 {
		t.Fatal("resolved an ambiguous import", labels)
	}
	if matches := newSubProviderRefIndex([]subChannelRef{ref}).matches(provider, caller, snapshot.Providers[provider].Base); len(matches) != 0 {
		t.Fatal("bound the import to a different site", matches)
	}
}

var providerRefBenchmarkCount int

func BenchmarkProviderRefJoin(b *testing.B) {
	refs, channels := providerReferenceFixture()
	for _, indexed := range []bool{false, true} {
		b.Run(fmt.Sprintf("indexed=%t", indexed), func(b *testing.B) {
			b.ReportAllocs()
			for n := 0; n < b.N; n++ {
				index := newSubProviderRefIndex(refs)
				count := 0
				for _, c := range channels {
					if indexed {
						count += len(index.matches(c.Provider, c.KeyID, c.Base))
					} else {
						count += len(scanProviderRefs(refs, c))
					}
				}
				providerRefBenchmarkCount = count
			}
		})
	}
}
