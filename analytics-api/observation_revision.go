package main

import (
	"net/http"
	"time"
)

// A validator contains no response data. Bind it to this process (including
// its decryption/configuration), authenticated viewer and exact resource.
// Boot, failover, uncertain reads and live fingerprint leases force a full read.
var observationBoot = time.Now().UnixNano()

func (s *Service) observationRevision(r *http.Request, owner string, fingerprints bool) string {
	if owner == "" || r.Method != http.MethodGet {
		return ""
	}
	relations := []string{"console_sources", "console_sub_accounts", "console_sub_targets"}
	// Inventory and channel checks predate the management epoch. Include their
	// ordered, committed row versions (also detecting removal and re-keying).
	extra := `(SELECT jsonb_agg(jsonb_build_array(source_id,provider,xmin::text) ORDER BY source_id,provider) FROM console_configured_channels WHERE active),
 (SELECT jsonb_agg(jsonb_build_array(source_id,provider,xmin::text) ORDER BY source_id,provider) FROM console_channel_checks)`
	catalogKey := ""
	if fingerprints {
		relations = append(relations, "console_model_fingerprints", "console_custom_channels")
		extra = `(SELECT jsonb_agg(jsonb_build_array(id,xmin::text) ORDER BY id) FROM console_custom_channels WHERE owner=$2),
 (SELECT count(*) FROM console_model_fingerprints WHERE state='running')`
		catalog := currentFingerprintCatalog()
		catalogKey = mustJSON([]any{catalog.commit, catalog.referenceKey, catalog.names})
	} else {
		relations = append(relations, "console_control_snapshots", "console_sub_key_index", "console_quality_history", "console_quality_group_links")
	}
	var version string
	// The other dependencies have transactionally maintained change counters.
	err := s.control.db.QueryRowContext(r.Context(), `SELECT jsonb_build_array($2::text,jsonb_agg(jsonb_build_array(relation_name,revision) ORDER BY relation_name),`+extra+`)::text FROM console_management_view_epoch WHERE relation_name=ANY($1::text[]) HAVING count(*)=cardinality($1::text[])`, relations, owner).Scan(&version)
	if err != nil {
		return ""
	}
	return `W/"` + tokenHash(mustJSON([]any{observationBoot, owner, r.URL.RequestURI(), catalogKey, version})) + `"`
}

func (s *Service) validateObservation(w http.ResponseWriter, r *http.Request, owner string, fingerprints bool) (string, bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	tag := s.observationRevision(r, owner, fingerprints)
	if tag != "" && r.Header.Get("If-None-Match") == tag {
		w.Header().Set("ETag", tag)
		w.WriteHeader(http.StatusNotModified)
		return "", true
	}
	return tag, false
}

// Never stamp data assembled across an invalidation, including a historical
// association created by the read itself.
func (s *Service) stampObservation(w http.ResponseWriter, r *http.Request, owner string, fingerprints bool, tag string) {
	if tag != "" && s.observationRevision(r, owner, fingerprints) == tag {
		w.Header().Set("ETag", tag)
	}
}
