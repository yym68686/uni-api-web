package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"golang.org/x/crypto/bcrypt"
)

// PostgreSQL owns mutable account/source state. Credentials remain encrypted
// and are never returned to the browser.
type controlStore struct {
	db             *sql.DB
	controlLocks   *sql.DB
	key            []byte
	syncPlanWrites subSyncPlanWriteGate
}
type sourceView struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Base         string `json:"base"`
	CreatedAt    int64  `json:"created_at"`
	HasStorage   bool   `json:"has_storage"`
	HasConfigKey bool   `json:"has_config_key"`
}
type sourceStorage struct {
	Endpoint  string `json:"endpoint"`
	Bucket    string `json:"bucket"`
	Prefix    string `json:"prefix"`
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
}
type controlSource struct {
	sourceView
	Key            string `json:"key"`
	ConfigKey      string `json:"config_key,omitempty"`
	boundTarget    string
	managementID   string
	configAdminID  string
	configKeyError error
	Storage        sourceStorage `json:"storage"`
}

func newControlStore(dsn, master string) (*controlStore, error) {
	if dsn == "" || len(master) < 32 {
		return nil, errors.New("database URL and a master key of at least 32 characters are required")
	}
	sum := sha256.Sum256([]byte(master))
	pc, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid control database configuration")
	}
	pc.RuntimeParams["application_name"] = "uni-api-control"
	pc.RuntimeParams["temp_file_limit"] = "65536"
	pc.RuntimeParams["work_mem"] = "4096"
	db := stdlib.OpenDB(*pc)
	db.SetMaxOpenConns(16)
	db.SetMaxIdleConns(8)
	ping, cancelPing := context.WithTimeout(context.Background(), 5*time.Second)
	err = db.PingContext(ping)
	cancelPing()
	if err != nil {
		db.Close()
		return nil, err
	}
	// Migration lock acquisition remains NOWAIT and releases each unsuccessful
	// attempt before retrying. Give rolling startup more chances to find a gap
	// between active writers without raising any individual lock timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err = migrateControlSchema(ctx, db, controlMigrations()); err != nil {
		db.Close()
		return nil, err
	}

	// Session advisory locks pin a connection across gateway calls. Keep
	// those sessions out of the pool the lock owners need for ordinary SQL.
	lockConfig := pc.Copy()
	lockConfig.RuntimeParams["application_name"] = "uni-api-control-lock"
	locks := stdlib.OpenDB(*lockConfig)
	locks.SetMaxOpenConns(4)
	locks.SetMaxIdleConns(2)
	return &controlStore{db: db, controlLocks: locks, key: sum[:]}, nil
}
func (s *controlStore) Close() {
	if s.controlLocks != nil {
		_ = s.controlLocks.Close()
	}
	_ = s.db.Close()
}
func randomID() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func (s *controlStore) ensureBootstrap(user, password string) error {
	if user == "" || password == "" {
		return nil
	}
	if len(password) < 12 || len(password) > 72 {
		return errors.New("password must have 12 to 72 bytes")
	}
	// The transaction lock makes one-time initialization safe across replicas.
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`SELECT pg_advisory_xact_lock(8395012)`); err != nil {
		return err
	}
	var n int
	if err = tx.QueryRow(`SELECT count(*) FROM console_users`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO console_users(username,password_hash) VALUES($1,$2)`, user, string(hash)); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *controlStore) authenticate(ctx context.Context, user, password string) bool {
	if len(password) > 72 {
		return false
	}
	var hash string
	if s.db.QueryRowContext(ctx, `SELECT password_hash FROM console_users WHERE username=$1`, user).Scan(&hash) != nil {
		// Equalize expensive work for unknown accounts.
		hash = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}
func tokenHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return fmt.Sprintf("%x", sum[:])
}

type consoleSessionDBTraceKey struct{}

func (s *controlStore) session(ctx context.Context, raw string) (string, error) {
	if len(raw) != 43 {
		return "", sql.ErrNoRows
	}
	var user string
	const query = `SELECT username FROM console_sessions WHERE token_hash=$1 AND expires_at>now()`
	if ctx.Value(consoleSessionDBTraceKey{}) == true {
		start := time.Now()
		conn, err := s.db.Conn(ctx)
		wait := time.Since(start)
		after := time.Now()
		if err == nil {
			defer conn.Close()
			err = conn.QueryRowContext(ctx, query, tokenHash(raw)).Scan(&user)
		}
		if managementTraceEnabled(ctx) || time.Since(start) >= 100*time.Millisecond {
			log.Printf("console_session_db pool_ms=%d sql_ms=%d request_id=%s", wait.Milliseconds(), time.Since(after).Milliseconds(), consoleRequestID(ctx))
		}
		return user, err
	}
	err := s.db.QueryRowContext(ctx, query, tokenHash(raw)).Scan(&user)
	return user, err
}
func (s *controlStore) newSession(ctx context.Context, user string) (string, error) {
	return s.newSessionUntil(ctx, user, 30*24*time.Hour)
}
func (s *controlStore) newSessionUntil(ctx context.Context, user string, ttl time.Duration) (string, error) {
	raw := randomID()
	_, err := s.db.ExecContext(ctx, `INSERT INTO console_sessions(token_hash,username,expires_at) VALUES($1,$2,now()+$3::bigint*interval '1 second')`, tokenHash(raw), user, int64(ttl/time.Second))
	return raw, err
}
func (s *controlStore) logout(ctx context.Context, raw string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM console_sessions WHERE token_hash=$1`, tokenHash(raw))
	return err
}
func (s *controlStore) encrypt(plain string) (string, error) {
	b, err := aes.NewCipher(s.key)
	if err != nil {
		return "", err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return "", err
	}
	n := make([]byte, g.NonceSize())
	if _, err = rand.Read(n); err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(g.Seal(n, n, []byte(plain), nil)), nil
}
func (s *controlStore) decrypt(v string) (string, error) {
	raw, err := base64.RawStdEncoding.DecodeString(v)
	if err != nil {
		return "", err
	}
	b, err := aes.NewCipher(s.key)
	if err != nil {
		return "", err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return "", err
	}
	n := g.NonceSize()
	if len(raw) < n {
		return "", errors.New("invalid encrypted credential")
	}
	p, err := g.Open(nil, raw[:n], raw[n:], nil)
	return string(p), err
}
func (s *controlStore) listSources(ctx context.Context) ([]sourceView, error) {
	return s.listSourcesFrom(ctx, s.db)
}

func (s *controlStore) listSourcesFrom(ctx context.Context, db controlQueryDB) ([]sourceView, error) {
	rows, err := db.QueryContext(ctx, `SELECT id,name,base,extract(epoch FROM created_at)::bigint,(encrypted_storage<>'' OR id='primary'),encrypted_config_key<>'' FROM console_sources WHERE enabled ORDER BY created_at,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []sourceView{}
	for rows.Next() {
		var v sourceView
		if err = rows.Scan(&v.ID, &v.Name, &v.Base, &v.CreatedAt, &v.HasStorage, &v.HasConfigKey); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *controlStore) source(ctx context.Context, id string) (controlSource, error) {
	return s.sourceFrom(ctx, s.db, id)
}

const controlSourceColumns = "id,name,base,encrypted_key,encrypted_storage,extract(epoch FROM created_at)::bigint,encrypted_config_key"

func (s *controlStore) sourceFrom(ctx context.Context, db controlQueryDB, id string) (controlSource, error) {
	return s.scanControlSource(db.QueryRowContext(ctx, `SELECT `+controlSourceColumns+` FROM console_sources WHERE id=$1 AND enabled`, id))
}

func (s *controlStore) scanControlSource(row interface{ Scan(...any) error }) (controlSource, error) {
	var x controlSource
	var key, storage, configKey string
	err := row.Scan(&x.ID, &x.Name, &x.Base, &key, &storage, &x.CreatedAt, &configKey)
	if err != nil {
		return x, err
	}
	x.Key, err = s.decrypt(key)
	if err != nil {
		return x, err
	}
	if storage != "" {
		raw, e := s.decrypt(storage)
		if e == nil {
			// Legacy storage metadata is retained for rollback only. Its
			// decryption must never gate source access or PostgreSQL ingestion.
			_ = json.Unmarshal([]byte(raw), &x.Storage)
		}
	}
	x.HasStorage = storage != "" || x.ID == "primary"
	x.HasConfigKey = configKey != ""
	if x.HasConfigKey {
		// Optional UI access must not block facts, routing controls or boot
		// recovery when its stored credential needs to be replaced.
		x.ConfigKey, x.configKeyError = s.decrypt(configKey)
	}
	if err == nil {
		x.managementID = "key-" + tokenHash(x.Key)
		if config := managedRuntimeCredential(x); config != "" {
			x.configAdminID = "key-" + tokenHash(config)
		}
		err = applyControlIdentity(&x)
	}
	return x, err
}
func (s *controlStore) saveSource(ctx context.Context, x controlSource, bootstrap bool) (sourceView, error) {
	if !bootstrap && x.ID != "" && x.ID == os.Getenv("ROTATION_SOURCE_ID") && os.Getenv("ROTATION_STRICT_ROLES") == "true" {
		// Service secrets come from deployment bindings. Saving display metadata
		// must not replace the stored policy selectors with live bearer tokens.
		if x.Base != os.Getenv("ROTATION_GATEWAY_BASE") || x.Key != os.Getenv("UNI_API_MANAGEMENT_TOKEN") || x.ConfigKey != os.Getenv("UNI_API_CONFIG_ACCESS_TOKEN") {
			return sourceView{}, errRotationConflict
		}
		if err := s.db.QueryRowContext(ctx, `UPDATE console_sources SET name=$2 WHERE id=$1 AND enabled AND base=$3 RETURNING extract(epoch FROM created_at)::bigint`, x.ID, x.Name, x.Base).Scan(&x.CreatedAt); err != nil {
			return sourceView{}, err
		}
		out, err := s.source(ctx, x.ID)
		return out.sourceView, err
	}
	enc, err := s.encrypt(x.Key)
	if err != nil {
		return sourceView{}, err
	}
	storage := ""
	configKey := ""
	if x.ConfigKey != "" {
		configKey, err = s.encrypt(x.ConfigKey)
		if err != nil {
			return sourceView{}, err
		}
	}
	if x.Storage.Bucket != "" {
		raw, _ := json.Marshal(x.Storage)
		storage, err = s.encrypt(string(raw))
		if err != nil {
			return sourceView{}, err
		}
	} else if !bootstrap && x.ID != "" {
		// Legacy archive credentials are inert now. Preserve their encrypted
		// value on ordinary edits while old replicas may still be rolling back.
		var legacy sql.NullString
		if e := s.db.QueryRowContext(ctx, `SELECT encrypted_storage FROM console_sources WHERE id=$1`, x.ID).Scan(&legacy); e == nil {
			storage = legacy.String
		} else if !errors.Is(e, sql.ErrNoRows) {
			return sourceView{}, e
		}
	}
	if x.ID == "" {
		x.ID = "src_" + randomID()[:16]
	}
	conflict := `DO UPDATE SET name=EXCLUDED.name,base=EXCLUDED.base,encrypted_key=EXCLUDED.encrypted_key,encrypted_storage=EXCLUDED.encrypted_storage,encrypted_config_key=EXCLUDED.encrypted_config_key`
	if bootstrap {
		conflict = `DO NOTHING`
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO console_sources(id,name,base,encrypted_key,encrypted_storage,encrypted_config_key) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(id) `+conflict, x.ID, x.Name, strings.TrimRight(x.Base, "/"), enc, storage, configKey)
	if err != nil {
		return sourceView{}, err
	}
	if bootstrap {
		return x.sourceView, nil
	}
	out, err := s.source(ctx, x.ID)
	return out.sourceView, err
}
func (s *controlStore) deleteSource(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE console_sources SET enabled=false WHERE id=$1 AND NOT EXISTS(
 SELECT 1 FROM console_upstream_rotations WHERE source_id=$1 AND NOT finished)`, id)
	if err == nil {
		if n, _ := result.RowsAffected(); n == 0 {
			return errUpstreamConflict
		}
	}
	return err
}

func (s *Service) controlHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/auth/me", s.authMe)
	mux.HandleFunc("POST /v1/auth/login", s.authLogin)
	mux.HandleFunc("POST /v1/auth/logout", s.authLogout)
	mux.HandleFunc("PUT /v1/auth/password", s.changePassword)
	mux.HandleFunc("GET /v1/sources", s.sources)
	mux.HandleFunc("GET /v1/sources/{id}/upstream-rotations", s.upstreamAdmin)
	mux.HandleFunc("POST /v1/sources/{id}/upstream-rotations", s.upstreamAdmin)
	mux.HandleFunc("GET /v1/sources/{id}/credential-rotations", s.credentialAdmin)
	mux.HandleFunc("POST /v1/sources/{id}/credential-rotations", s.credentialAdmin)
	mux.HandleFunc("POST /v1/sources", s.saveSource)
	mux.HandleFunc("PUT /v1/sources/{id}", s.saveSource)
	mux.HandleFunc("DELETE /v1/sources/{id}", s.deleteSource)
	mux.HandleFunc("GET /v1/sources/{id}/proxy/{path...}", s.proxySource)
	mux.HandleFunc("GET /v1/sources/{id}/control-persistence", s.controlPersistence)
	mux.HandleFunc("PUT /v1/sources/{id}/control-persistence", s.controlPersistence)
	mux.HandleFunc("GET /v1/sources/{id}/managed-config", s.manageConfiguration)
	mux.HandleFunc("POST /v1/sources/{id}/managed-config", s.manageConfiguration)
	mux.HandleFunc("GET /v1/sources/{id}/route-groups", s.routeGroups)
	mux.HandleFunc("GET /v1/sources/{id}/route-groups/key-secret", s.callingKeySecret)
	mux.HandleFunc("POST /v1/sources/{id}/route-groups", s.routeGroups)
	mux.HandleFunc("POST /v1/sources/{id}/route-groups/site-channel", s.routeGroups)
	mux.HandleFunc("GET /v1/sources/{id}/channel-controls", s.channelControls)
	mux.HandleFunc("POST /v1/sources/{id}/channel-controls", s.channelControls)
	mux.HandleFunc("GET /v1/sources/{id}/channel-checks", s.channelChecks)
	mux.HandleFunc("GET /v1/sources/{id}/channel-checks/history", s.qualityHistory)
	mux.HandleFunc("GET /v1/sub2api/accounts/{id}/groups/{group}/quality-history", s.qualityHistory)
	mux.HandleFunc("POST /v1/sources/{id}/channel-checks", s.checkChannel)
	for _, path := range []string{astraQualityPath, astraQualityPath63} {
		mux.HandleFunc("GET "+path, s.astraQuality)
		mux.HandleFunc("POST "+path, s.queueAstraQuality)
	}
	mux.HandleFunc("GET /v1/channel-sites", s.channelSites)
	mux.HandleFunc("GET /v1/channel-remarks", s.channelRemarks)
	mux.HandleFunc("PUT /v1/channel-remarks", s.saveChannelRemark)
	mux.HandleFunc("GET "+customChannelsPath, s.listCustomChannels)
	mux.HandleFunc("GET "+customChannelsPath+"/{channel}", s.editCustomChannel)
	mux.HandleFunc("POST "+customChannelsPath+"/{channel}/rules", s.disableDirectRules)
	mux.HandleFunc("PATCH "+customChannelsPath+"/{channel}", s.saveCustomChannel)
	mux.HandleFunc("PUT "+customChannelsPath+"/{channel}", s.saveCustomChannel)
	mux.HandleFunc("POST "+customChannelsPath+"/{channel}/check", s.checkCustomChannel)
	mux.HandleFunc("POST "+customChannelsPath+"/discover", s.channelDraftModels)
	mux.HandleFunc("GET /v1/channel-management", s.channelManagement)
	mux.HandleFunc("GET /v1/channel-management/query", s.managementQuery)
	mux.HandleFunc("GET /v1/channel-management/optimization-preview", s.managementOptimizationPreview)
	mux.HandleFunc("GET /v1/model-fingerprints", s.modelFingerprints)
	mux.HandleFunc("POST /v1/model-fingerprints", s.queueModelFingerprints)
	mux.HandleFunc("DELETE /v1/model-fingerprints", s.queueModelFingerprints)
	mux.HandleFunc("GET /v1/model-fingerprints/settings", s.fingerprintSettings)
	mux.HandleFunc("PUT /v1/model-fingerprints/settings", s.fingerprintSettings)
	mux.HandleFunc("GET /v1/channel-management/checks", s.configuredChecks)
	mux.HandleFunc("GET /v1/channel-management/checks/progress", s.configuredCheckProgress)
	mux.HandleFunc("POST /v1/channel-management/checks", s.queueConfiguredChecks)
	mux.HandleFunc("POST /v1/sources/{id}/service-tier-evidence", s.publishServiceTier)
	mux.HandleFunc("GET /v1/sources/{id}/service-tier-routing", s.serviceTierRouting)
	mux.HandleFunc("GET /v1/sources/{id}/service-tier-target", s.serviceTierTarget)
	mux.HandleFunc("POST /v1/sources/{id}/service-tier-routing", s.applyServiceTierRouting)
	mux.HandleFunc("GET /v1/channel-management/detection-settings", s.channelDetectionSettings)
	mux.HandleFunc("PATCH /v1/channel-management/detection-settings", s.channelDetectionSettings)
	mux.HandleFunc("POST /v1/channel-management", s.configuredImport)
	mux.HandleFunc("POST /v1/channel-management/detect-protocol", s.detectConfiguredProtocol)
	mux.HandleFunc("DELETE /v1/channel-management", s.removeConfiguredBinding)
	mux.HandleFunc("GET /v1/sources/{id}/channel-routes", s.channelRoutes)
	mux.HandleFunc("PATCH /v1/sources/{id}/channel-routes", s.editChannelRoutes)
	mux.HandleFunc("POST /v1/sources/{id}/channel-sort", s.channelSortOrder)
	mux.HandleFunc("POST /v1/sources/{id}/channel-batch", s.applyChannelBatch)
	mux.HandleFunc("GET /v1/channel-spend", s.channelSpend)
	mux.HandleFunc("GET /v1/sources/{id}/channel-info", s.channelInfo)
	mux.HandleFunc("GET /v1/sources/{id}/openrouter-balance", s.openRouterBalance)
	mux.HandleFunc("GET /v1/sources/{id}/channel-settings", s.channelSettings)
	mux.HandleFunc("GET /v1/sources/{id}/channel-settings/schema", s.channelSettingsSchema)
	mux.HandleFunc("GET /v1/sources/{id}/channel-settings/secrets", s.channelSettingsSecrets)
	mux.HandleFunc("POST /v1/sources/{id}/channel-settings/audio-probe", s.channelAudioProbe)
	mux.HandleFunc("POST /v1/sources/{id}/channel-settings/validate", s.channelSettingsValidate)
	mux.HandleFunc("POST /v1/sources/{id}/channel-settings/discover", s.channelSettingsDiscover)
	mux.HandleFunc("POST /v1/sources/{id}/channel-settings/discover-draft", s.channelDraftModels)
	mux.HandleFunc("GET /v1/sources/{id}/channel-settings/model-catalog", s.channelModelCatalog)
	mux.HandleFunc("POST /v1/sources/{id}/channel-settings/model-catalog", s.channelModelCatalog)
	mux.HandleFunc("PATCH /v1/sources/{id}/channel-settings", s.channelSettingsApply)
	mux.HandleFunc("GET /v1/sources/{id}/channel-settings/operations", s.channelSettingsOperations)
	mux.HandleFunc("GET /v1/sources/{id}/channel-settings/operations/{operation}", s.channelSettingsOperation)
	mux.HandleFunc("POST /v1/sources/{id}/channel-settings/rollback", s.channelSettingsRollback)
	mux.HandleFunc("GET /v1/channel-setting-templates", s.channelSettingsTemplates)
	mux.HandleFunc("POST /v1/channel-setting-templates", s.channelSettingsTemplates)

	mux.HandleFunc("GET /v1/sub2api/quality-summary", s.subQualitySummary)
	mux.HandleFunc("GET /v1/sub2api/model-catalog", s.siteCatalog)
	mux.HandleFunc("POST /v1/sub2api/accounts/{id}/model-catalog", s.refreshSiteCatalog)
	mux.HandleFunc("POST /v1/sub2api/model-preferences", s.saveSiteModels)
	mux.HandleFunc("GET /v1/sub2api/accounts", s.subAccounts)
	mux.HandleFunc("GET /v1/sub2api/accounts/progress", s.subAccountsProgress)
	mux.HandleFunc("GET /v1/sub2api/accounts/{id}/credentials", s.subAccountCredentials)
	mux.HandleFunc("PATCH /v1/sub2api/accounts/{id}/settings", s.subAccountSettings)
	mux.HandleFunc("PUT /v1/sub2api/accounts/{id}/probe-limits", s.subAccountProbeLimits)
	mux.HandleFunc("GET /v1/sub2api/accounts/{id}/recharge/settings", s.rechargeSettings)
	mux.HandleFunc("PUT /v1/sub2api/accounts/{id}/recharge/settings", s.rechargeSettings)
	mux.HandleFunc("POST /v1/sub2api/accounts/{id}/recharge/catalog", s.rechargeCatalog)
	mux.HandleFunc("GET /v1/sub2api/accounts/{id}/recharge/wallet", s.rechargeWalletHandler)
	mux.HandleFunc("POST /v1/sub2api/accounts/{id}/recharge/wallet", s.rechargeWalletHandler)
	mux.HandleFunc("POST /v1/sub2api/accounts/{id}/recharge/quotes", s.rechargeQuoteHandler)
	mux.HandleFunc("GET /v1/sub2api/accounts/{id}/recharge/jobs", s.rechargeJobs)
	mux.HandleFunc("POST /v1/sub2api/accounts/{id}/recharge/jobs", s.rechargeJobs)
	mux.HandleFunc("POST /v1/sub2api/accounts/{id}/recharge/jobs/{job}/reconcile", s.rechargeReconcile)
	mux.HandleFunc("GET /v1/sub2api/accounts/{id}/recharge/jobs/{job}/recovery", s.rechargeRecovery)
	mux.HandleFunc("GET /v1/sub2api/accounts/{id}/groups/{group}/details", s.subAccounts)
	mux.HandleFunc("GET /v1/sub2api/accounts/{id}/groups/{group}/access", s.subGroupAccessStatus)
	mux.HandleFunc("GET /v1/sub2api/account-balances", s.subCachedAccountBalances)
	mux.HandleFunc("GET /v1/sub2api/accounts/{id}/balance", s.subAccountBalance)
	s.notificationRoutes(mux)
	mux.HandleFunc("GET /v1/sub2api/accounts/{id}/import-status", s.subImportAccountStatus)
	mux.HandleFunc("GET /v1/sub2api/accounts/{id}/groups/{group}/spend", s.subChannelSpend)
	mux.HandleFunc("GET /v1/sub2api/accounts/{id}/keys/{key}/spend", s.subAccountKeySpend)
	mux.HandleFunc("POST /v1/sub2api/accounts", s.subAddAccount)
	mux.HandleFunc("POST /v1/sub2api/accounts/scoped", s.subAddAccount)
	mux.HandleFunc("POST /v1/sub2api/accounts/{id}/login", s.subAddAccount)
	mux.HandleFunc("GET /v1/sub2api/accounts/{id}/login", s.subAccountLoginDetails)
	mux.HandleFunc("POST /v1/sub2api/accounts/sync", s.subSyncAll)
	// Dedicated endpoint prevents an older backend from ignoring the model list.
	mux.HandleFunc("POST /v1/sub2api/accounts/sync-selected", s.subSyncAll)
	mux.HandleFunc("POST /v1/sub2api/accounts/sync-only", s.subSyncAllOnly)
	mux.HandleFunc("DELETE /v1/sub2api/accounts/{id}", s.subDelete)
	mux.HandleFunc("POST /v1/sub2api/accounts/{id}/sync", s.subSync)
	// Older APIs must fail closed instead of silently discarding a model scope.
	mux.HandleFunc("POST /v1/sub2api/accounts/{id}/sync-selected", s.subSync)
	mux.HandleFunc("POST /v1/sub2api/accounts/{id}/stop", s.subStop)
	mux.HandleFunc("POST /v1/sub2api/check-curl", s.copyProbeCurl)
	mux.HandleFunc("POST /v1/sub2api/checks", s.subCheck)
	mux.HandleFunc("POST /v1/sub2api/quality-checks", s.subQualityCheck)
	mux.HandleFunc("POST /v1/sub2api/compaction-checks", s.subCompactionCheck)
	mux.HandleFunc("POST /v1/sub2api/tool-use-checks", s.subToolUseCheck)
	mux.HandleFunc("GET /v1/sub2api/channel-options", s.subChannelOptions)
	mux.HandleFunc("POST /v1/sub2api/channel-tier-options", s.previewServiceTierImport)
	mux.HandleFunc("POST /v1/sub2api/channels", s.subImportChannel)
	mux.HandleFunc("POST /v1/sub2api/channels/ultrafast-compaction", s.subImportChannel)
	mux.HandleFunc("POST "+ultrafastOnlyImportPath, s.subImportChannel)
	mux.HandleFunc("POST "+acceleratedOnlyImportPath, s.subImportChannel)
	mux.HandleFunc("GET /v1/sub2api/channels", s.subInstalledChannels)
	mux.HandleFunc("PATCH /v1/sub2api/channels", s.subManageChannel)
	mux.HandleFunc("POST /v1/automations/audit/{audit}/review", s.reviewAutomationSubmission)
	mux.HandleFunc("POST /v1/automations/audit/{audit}/apply", s.applyAutomationSuggestion)
	mux.HandleFunc("POST /v1/automations/audit/{audit}/rollback", s.rollbackAutomation)
	mux.HandleFunc("GET /v1/automations/audit", s.automationAuditHandler)
	mux.HandleFunc("POST /v1/automations/{id}/run", s.queueAutomation)
	mux.HandleFunc("GET /v1/automations", s.automations)
	mux.HandleFunc("POST /v1/automations", s.automations)
	mux.HandleFunc("GET /v1/automations/{id}", s.automations)
	mux.HandleFunc("PUT /v1/automations/{id}", s.automations)
	mux.HandleFunc("DELETE /v1/automations/{id}", s.deleteAutomation)
	return mux
}

type userContextKey struct{}

func (s *Service) controlUser(r *http.Request) (string, error) {
	defer consoleSessionReadSpan(r)()
	if s.control == nil {
		return "", sql.ErrNoRows
	}
	c, e := r.Cookie("uni_console_session")
	if e != nil {
		return "", e
	}
	ctx := r.Context()
	if consoleRequestID(ctx) != "" && r.URL.Path == "/v1/channel-management/query" {
		ctx = context.WithValue(ctx, consoleSessionDBTraceKey{}, true)
	}
	return s.control.session(ctx, c.Value)
}
func (s *Service) controlSession(r *http.Request) bool { _, e := s.controlUser(r); return e == nil }
func (s *Service) authMe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, e := s.controlUser(r)
	writeJSON(w, 200, map[string]any{"enabled": s.control != nil, "authenticated": e == nil, "username": user, "browser_session_supported": s.control != nil})
}
func decodeControl(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeControlLimit(w, r, v, 32<<10)
}

func decodeControlLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "JSON required", 415)
		return false
	}
	body := io.Reader(r.Body)
	if limit > 0 {
		body = http.MaxBytesReader(w, r.Body, limit)
	}
	if err := json.NewDecoder(body).Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, fmt.Sprintf("请求内容超过大小限制（%d KiB），请减少本次选择的渠道或模型数量", limit>>10), http.StatusRequestEntityTooLarge)
			return false
		}
		http.Error(w, "invalid input", 400)
		return false
	}
	return true
}
func (s *Service) authLogin(w http.ResponseWriter, r *http.Request) {
	if s.control == nil {
		http.Error(w, "unavailable", 503)
		return
	}
	if !s.allowLogin() {
		http.Error(w, "please wait before retrying", 429)
		return
	}
	var in struct {
		Username, Password string
		BrowserSession     bool `json:"browser_session"`
	}
	if !decodeControl(w, r, &in) {
		return
	}
	if !s.control.authenticate(r.Context(), in.Username, in.Password) {
		http.Error(w, "invalid username or password", 401)
		return
	}
	ttl, age := 30*24*time.Hour, 30*86400
	if in.BrowserSession {
		ttl, age = 8*time.Hour, 0
	}
	raw, e := s.control.newSessionUntil(r.Context(), in.Username, ttl)
	if e != nil {
		http.Error(w, "session storage unavailable", 503)
		return
	}
	http.SetCookie(w, s.sessionCookie(raw, age))
	writeJSON(w, 200, map[string]any{"ok": true, "username": in.Username})
}
func (s *Service) sessionCookie(raw string, age int) *http.Cookie {
	return &http.Cookie{Name: "uni_console_session", Value: raw, Path: "/", HttpOnly: true, Secure: !s.cfg.InsecureCookie, SameSite: http.SameSiteStrictMode, MaxAge: age}
}
func (s *Service) authLogout(w http.ResponseWriter, r *http.Request) {
	if s.control != nil {
		if c, e := r.Cookie("uni_console_session"); e == nil {
			if e = s.control.logout(r.Context(), c.Value); e != nil {
				http.Error(w, "session storage unavailable", 503)
				return
			}
		}
	}
	http.SetCookie(w, s.sessionCookie("", -1))
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (s *Service) changePassword(w http.ResponseWriter, r *http.Request) {
	user, e := s.controlUser(r)
	if e != nil {
		http.Error(w, "unauthorized", 401)
		return
	}
	var in struct{ Current, Password string }
	if !decodeControl(w, r, &in) {
		return
	}
	if len(in.Password) < 12 || len(in.Password) > 72 || !s.control.authenticate(r.Context(), user, in.Current) {
		http.Error(w, "invalid password", 400)
		return
	}
	hash, e := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if e != nil {
		http.Error(w, "invalid password", 400)
		return
	}
	tx, e := s.control.db.BeginTx(r.Context(), nil)
	if e != nil {
		http.Error(w, "storage unavailable", 503)
		return
	}
	defer tx.Rollback()
	_, e = tx.ExecContext(r.Context(), `UPDATE console_users SET password_hash=$1 WHERE username=$2`, string(hash), user)
	if e == nil {
		_, e = tx.ExecContext(r.Context(), `DELETE FROM console_sessions WHERE username=$1`, user)
	}
	if e == nil {
		e = tx.Commit()
	}
	if e != nil {
		http.Error(w, "storage unavailable", 503)
		return
	}
	http.SetCookie(w, s.sessionCookie("", -1))
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (s *Service) sources(w http.ResponseWriter, r *http.Request) {
	out, e := s.control.listSources(r.Context())
	if e != nil {
		http.Error(w, "storage unavailable", 503)
		return
	}
	type observedSource struct {
		sourceView
		TemporarilyUnavailable bool `json:"temporarily_unavailable,omitempty"`
	}
	observed := make([]observedSource, 0, len(out))
	for _, source := range out {
		observed = append(observed, observedSource{sourceView: source, TemporarilyUnavailable: s.observationHealth.unavailable(source)})
	}
	writeJSON(w, 200, map[string]any{"data": observed})
}
