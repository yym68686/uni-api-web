package main

import (
	"context"
	"encoding/json"
	"maps"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"
)

type configuredDisplayIdentity struct {
	Provider, Site, Fingerprint string
	Hashes                      []string
	Active                      bool
}

func isConfiguredCopyID(provider string) bool {
	const prefix = "sub2api-copy-"
	return len(provider) == len(prefix)+20 && strings.HasPrefix(provider, prefix)
}

// A caller-owned copy may outlive its native provider's catalog entry. Retired
// inventory is name evidence only: never turn it into ownership/rate evidence.
// The exact generated ID, live caller membership, unchanged identity, source
// target, site and credential hashes must all agree before using the old name.
func (s *Service) observationCopyLabels(ctx context.Context, src controlSource, state subGatewayControls, keys []string, catalogCopies map[string]bool) map[string]string {
	callers := map[string]bool{}
	for _, key := range keys {
		callers[key] = key != ""
	}
	wanted := map[string][]string{}
	for provider, key := range configuredCopyCallers(state, callers) {
		if key != "" {
			wanted[provider] = []string{key}
		}
	}
	labels, _ := readConfiguredCopyLabels(ctx, s.control.db, src, wanted, nil)
	// Promoted copies no longer have a temporary-channel record. Verify their
	// current configured identity just as the management view does. A changed
	// temporary copy must not fall through to the promoted path.
	for _, channel := range state.Temporary {
		delete(catalogCopies, channel.Provider)
	}
	if len(catalogCopies) == 0 || len(keys) == 0 {
		return labels
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	providers, err := effectiveProviders(ctx, src, true)
	if err != nil {
		return labels
	}
	promoted := map[string][]string{}
	live := map[string]managementProvider{}
	for _, p := range providers {
		// The provider export marks every generated copy as identity_changed,
		// including promoted copies. Once not temporary, the live fingerprint
		// (not that flag) is the same verification used by channel management.
		if !catalogCopies[p.Provider] || p.Temporary {
			continue
		}
		evidence := managementProviderEvidence(src, p)
		if evidence.Base != "" && evidence.CredentialCount > 0 {
			live[p.Provider], promoted[p.Provider] = evidence, keys
		}
	}
	verified, _ := readConfiguredCopyLabels(ctx, s.control.db, src, promoted, live)
	for provider, name := range verified {
		if labels == nil {
			labels = map[string]string{}
		}
		labels[provider] = name
	}
	return labels // Optional presentation metadata must not break the listing.
}

func configuredCopyCallers(state subGatewayControls, callers map[string]bool) map[string]string {
	wanted := map[string]string{}
	for _, channel := range state.Temporary {
		if !isConfiguredCopyID(channel.Provider) {
			continue
		}
		// Keep the record even without a usable caller, so management will
		// not try to label this channel as a promoted copy.
		wanted[channel.Provider] = ""
		if !channel.IdentityChanged && channel.KeyID != "" && (callers == nil || callers[channel.KeyID]) {
			wanted[channel.Provider] = channel.KeyID
		}
	}
	return wanted
}

func readManagementProviderLabels(ctx context.Context, db controlQueryDB, src controlSource, snapshot managementSnapshot, keys []string, refs []subChannelRef) (map[string]string, error) {
	wanted := map[string][]string{}
	providers := make(map[string]bool)
	for _, row := range snapshot.Rows {
		provider := row.Provider
		if generatedSubProvider(provider) && !snapshot.Copies[provider] {
			providers[provider] = true
		}
		if !isConfiguredCopyID(provider) || snapshot.Copies[provider] || snapshot.Providers[provider].Fingerprint == "" {
			continue
		}
		if key, temporary := snapshot.CopyKeys[provider]; temporary {
			if key != "" {
				wanted[provider] = []string{key}
			}
		} else if len(keys) > 0 {
			// Promoted definitions no longer appear in temporary_channels.
			// Their generated ID can still prove an origin for a source key.
			wanted[provider] = keys
		}
	}
	labels := subImportDisplayLabels(maps.Keys(providers), keys, refs)
	copies, err := readConfiguredCopyLabels(ctx, db, src, wanted, snapshot.Providers)
	maps.Copy(labels, copies)
	return labels, err
}

func readConfiguredCopyLabels(ctx context.Context, db controlQueryDB, src controlSource, wanted map[string][]string, live map[string]managementProvider) (map[string]string, error) {
	if len(wanted) == 0 {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT provider,site,key_hashes,fingerprint,active FROM console_configured_channels WHERE source_id=$1`, src.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	identities := []configuredDisplayIdentity{}
	for rows.Next() {
		var item configuredDisplayIdentity
		var raw []byte
		if err := rows.Scan(&item.Provider, &item.Site, &raw, &item.Fingerprint, &item.Active); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &item.Hashes); err != nil {
			return nil, err
		}
		identities = append(identities, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return configuredCopyDisplayLabels(src, wanted, identities, live), nil
}

func configuredCopyDisplayLabels(src controlSource, wanted map[string][]string, identities []configuredDisplayIdentity, live map[string]managementProvider) map[string]string {
	target := controlTarget(src)
	verified := map[string]configuredDisplayIdentity{}
	known := map[string]bool{}
	for _, item := range identities {
		known[item.Provider] = true
		if item.Provider == "" || item.Site == "" || len(item.Hashes) == 0 {
			continue
		}
		raw, _ := json.Marshal(item.Hashes)
		if item.Fingerprint == tokenHash(target+"\n"+item.Provider+"\n"+item.Site+"\n"+string(raw)) {
			verified[item.Provider] = item
		}
	}
	parentsByKey := map[string]map[string]string{}
	labels := map[string]string{}
	for provider, keys := range wanted {
		name := ""
		for _, key := range keys {
			if key == "" {
				continue
			}
			parents := parentsByKey[key]
			if parents == nil {
				parents = map[string]string{}
				for candidate := range verified {
					child := configuredImportName(candidate, key)
					if wanted[child] == nil && !isConfiguredCopyID(verified[child].Provider) {
						continue
					}
					if _, exists := parents[child]; exists {
						parents[child] = "" // Ambiguous hash; do not follow it.
					} else {
						parents[child] = candidate
					}
				}
				parentsByKey[key] = parents
			}
			var candidate string
			if parentID, exists := parents[provider]; exists {
				if parentID == "" {
					continue
				}
				parent := verified[parentID]
				if live != nil {
					// The inventory can lag a temporary copy. Use its current
					// fingerprint when the caller has live provider evidence.
					raw, _ := json.Marshal(parent.Hashes)
					if live[provider].Fingerprint != tokenHash(target+"\n"+provider+"\n"+parent.Site+"\n"+string(raw)) {
						continue
					}
				} else {
					copy := verified[provider]
					if !copy.Active || copy.Site != parent.Site || !slices.Equal(copy.Hashes, parent.Hashes) {
						continue
					}
				}
				candidate = configuredCopyRoot(parent, parents, verified)
			} else if live != nil {
				candidate = configuredCopyDNSLabel(provider, key, live[provider].Base, known)
			}
			if candidate == "" {
				continue
			}
			if name != "" && name != candidate {
				name = ""
				break
			}
			name = candidate
		}
		if name != "" {
			labels[provider] = name
		}
	}
	return labels
}

// An optimization may have edited a key-owned copy into another copy. Each
// intermediate must be recorded on this source, match the same caller and
// carry the same site and credentials, even if it has since been retired.
func configuredCopyRoot(parent configuredDisplayIdentity, parents map[string]string, verified map[string]configuredDisplayIdentity) string {
	for range len(verified) {
		if !generatedSubProvider(parent.Provider) {
			return parent.Provider
		}
		next := verified[parents[parent.Provider]]
		if next.Site != parent.Site || !slices.Equal(next.Hashes, parent.Hashes) {
			break
		}
		parent = next
	}
	return ""
}

// A DNS label is only evidence when it reproduces the exact ID and there is
// no inventory entry for that name with potentially contrary credentials.
func configuredCopyDNSLabel(provider, key, base string, known map[string]bool) string {
	u, err := url.Parse(base)
	if err != nil || net.ParseIP(u.Hostname()) != nil {
		return ""
	}
	parts := strings.Split(strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), ".")
	name := ""
	for _, part := range parts[:len(parts)-1] {
		if part == "" || known[part] || generatedSubProvider(part) || provider != configuredImportName(part, key) {
			continue
		}
		if name != "" && part != name {
			return ""
		}
		name = part
	}
	return name
}
