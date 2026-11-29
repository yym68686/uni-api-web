package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Detect without transmitting credentials. Legacy sub2api remains the default
// when /api/status is absent; a positive new-api envelope selects its adapter.
func detectSite(ctx context.Context, base string) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", base+"/api/status", nil)
	resp, err := subHTTP.Do(req)
	if err != nil {
		if errors.Is(err, errSubDNSLookup) {
			return "", errSubDNSLookup
		}
		return "", errors.New("无法识别站点，请检查站点地址或网络")
	}
	defer resp.Body.Close()
	var status struct {
		Success bool                       `json:"success"`
		Data    map[string]json.RawMessage `json:"data"`
	}
	if resp.StatusCode == 200 && json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&status) == nil && status.Success {
		if status.Data["version"] != nil && (status.Data["quota_per_unit"] != nil || status.Data["system_name"] != nil) {
			return "newapi", nil
		}
	}
	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		return "", &subRemoteError{Status: resp.StatusCode}
	}
	return "sub2api", nil
}

var errNewAPIResponseUncertain = errors.New("无法确认站点响应，请重新同步核对")

// Cookie values are encrypted with the account auth. No shared cookie jar and
// no redirects: cookies/bearer credentials can only reach this exact site.
func newAPIJSON(ctx context.Context, base, method, path string, auth *subAuth, body, out any) error {
	var buf io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		buf = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, buf)
	if err != nil {
		return errors.New("站点地址无效")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	origin, _ := url.Parse(base)
	req.Header.Set("Origin", origin.Scheme+"://"+origin.Host)
	if auth != nil {
		if auth.Access != "" {
			req.Header.Set("Authorization", "Bearer "+auth.Access)
		}
		if auth.UserID > 0 {
			req.Header.Set("New-Api-User", strconv.FormatInt(auth.UserID, 10))
		}
		if auth.SessionID != "" {
			req.Header.Set("X-Auth-Session", auth.SessionID)
		}
		for name, value := range auth.Cookies {
			req.AddCookie(&http.Cookie{Name: name, Value: value})
		}
	}
	resp, err := subHTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errNewAPIResponseUncertain
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if err != nil || len(raw) > 4<<20 {
		if resp.StatusCode == http.StatusTooManyRequests {
			return &subRemoteError{Status: resp.StatusCode, upstreamHTTPStatus: resp.StatusCode, Operation: newAPIOperation(method, path), RetryAfter: newAPIRetryAfter(resp.Header.Get("Retry-After"), time.Now())}
		}
		return errSubResponseTooLarge
	}
	var envelope struct {
		Success *bool           `json:"success"`
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	parsed := json.Unmarshal(raw, &envelope)
	reason := ""
	if len(envelope.Code) > 0 && string(envelope.Code) != "null" {
		var code string
		if json.Unmarshal(envelope.Code, &code) == nil {
			reason = code
		} else {
			reason = string(envelope.Code)
		}
	}
	if strings.Contains(strings.ToUpper(reason), "TURNSTILE") || strings.Contains(strings.ToUpper(reason), "CAPTCHA") || strings.Contains(strings.ToUpper(envelope.Message), "TURNSTILE") || strings.Contains(strings.ToUpper(envelope.Message), "CAPTCHA") {
		reason = "TURNSTILE_REQUIRED"
	}
	successHTTP := resp.StatusCode >= 200 && resp.StatusCode < 300
	rejected := parsed == nil && envelope.Success != nil && !*envelope.Success
	if !successHTTP || rejected {
		remote := &subRemoteError{
			Status: resp.StatusCode, upstreamHTTPStatus: resp.StatusCode, Reason: reason,
			Operation: newAPIOperation(method, path), RetryAfter: newAPIRetryAfter(resp.Header.Get("Retry-After"), time.Now()),
		}
		if successHTTP {
			// Keep the existing caller contract for confirmed rejections and
			// creation-intent cleanup, without claiming that the site sent 400.
			remote.Status = http.StatusBadRequest
		}
		if parsed == nil && remote.Status == http.StatusBadRequest && method == http.MethodPost && path == "/api/token/" {
			remote.tokenLimit, remote.tokenLimitReached = newAPITokenLimitRejected(envelope.Message)
		}
		return remote
	}
	if parsed != nil || envelope.Success == nil {
		return errors.New("站点返回了不兼容的数据")
	}
	if auth != nil {
		if auth.Cookies == nil {
			auth.Cookies = map[string]string{}
		}
		for _, c := range resp.Cookies() {
			if c.Domain != "" && !strings.EqualFold(strings.TrimPrefix(c.Domain, "."), origin.Hostname()) {
				continue
			}
			if c.Name != "new_api_refresh" && c.Name != "session" {
				continue
			}
			if c.MaxAge < 0 {
				delete(auth.Cookies, c.Name)
			} else {
				auth.Cookies[c.Name] = c.Value
			}
		}
	}
	if out != nil && (len(envelope.Data) == 0 || json.Unmarshal(envelope.Data, out) != nil) {
		return errors.New("站点返回的数据格式不兼容")
	}
	return nil
}

var newAPITokenLimitMessage = regexp.MustCompile(`^Maximum number of tokens reached \(([0-9]{1,19}|\{\{max\}\})\)$`)

func newAPITokenLimitRejected(message string) (int, bool) {
	// New API can append an English translation after " / ". Never forward
	// the original message or interpolate site-supplied content into our error.
	_, english, bilingual := strings.Cut(message, " / ")
	if bilingual {
		message = english
	}
	match := newAPITokenLimitMessage.FindStringSubmatch(strings.TrimSpace(message))
	if match == nil {
		return 0, false
	}
	limit, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, true
	}
	return limit, true
}

func newAPIUserMatches(input string, user newAPIUser) bool {
	input = strings.TrimSpace(input)
	return input != "" && (strings.EqualFold(input, user.Username) || strings.EqualFold(input, user.Email))
}

type newAPIBrowserAuth struct {
	Access       string
	UserID       int64
	Username     string
	SessionID    string
	AccessExpiry int64
	Cookies      map[string]string
}

type newAPIUser struct {
	ID       int64    `json:"id"`
	Username string   `json:"username"`
	Email    string   `json:"email"`
	Group    string   `json:"group"`
	Quota    *float64 `json:"quota"`
}
type newAPILogin struct {
	newAPIUser
	User    newAPIUser `json:"user"`
	Access  string     `json:"access_token"`
	Expires int64      `json:"access_expires_at"`
	Session struct {
		SID string `json:"sid"`
	} `json:"session"`
	Verification bool   `json:"require_verification"`
	Flow         string `json:"flow_token"`
	TwoFA        bool   `json:"require_2fa"`
	Methods      []struct {
		Method string `json:"method"`
	} `json:"methods"`
}

func newAPIApplyLogin(auth *subAuth, login newAPILogin) {
	if login.User.ID > 0 {
		auth.UserID = login.User.ID
		auth.Username = login.User.Username
	} else if login.ID > 0 {
		auth.UserID = login.ID
		auth.Username = login.Username
	}
	auth.Access = login.Access
	auth.ExpiresAt = login.Expires
	auth.SessionID = login.Session.SID
	auth.Kind = "newapi"
}
func newAPIEncryptPassword(password, kid, public string) (string, error) {
	block, _ := pem.Decode([]byte(public))
	if block == nil {
		return "", errors.New("登录加密公钥无效")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return "", errors.New("登录加密公钥无效")
	}
	key, ok := parsed.(*rsa.PublicKey)
	if !ok || key.N.BitLen() < 2048 || key.N.BitLen() > 8192 {
		return "", errors.New("登录加密公钥无效")
	}
	if len(password) <= key.Size()-66 {
		data, e := rsa.EncryptOAEP(sha256.New(), rand.Reader, key, []byte(password), nil)
		return base64.StdEncoding.EncodeToString(data), e
	}
	secret := make([]byte, 32)
	if _, err = rand.Read(secret); err != nil {
		return "", err
	}
	wrapped, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, key, secret, []byte("password-v2"))
	if err != nil {
		return "", err
	}
	cipherBlock, _ := aes.NewCipher(secret)
	gcm, _ := cipher.NewGCM(cipherBlock)
	nonce := make([]byte, gcm.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return "", err
	}
	data := gcm.Seal(nil, nonce, []byte(password), []byte("password-v2:"+kid))
	enc := base64.StdEncoding.EncodeToString
	return "v2." + enc(wrapped) + "." + enc(nonce) + "." + enc(data), nil
}
func newAPILoginSession(ctx context.Context, base, username, password, flow, code string) (subAuth, newAPILogin, error) {
	auth := subAuth{Kind: "newapi"}
	var login newAPILogin
	if flow != "" {
		var err error
		if strings.HasPrefix(flow, "cookie:") {
			raw, e := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(flow, "cookie:"))
			if e != nil || json.Unmarshal(raw, &auth) != nil {
				return auth, login, errors.New("验证会话无效")
			}
			err = newAPIJSON(ctx, base, "POST", "/api/user/login/2fa", &auth, map[string]string{"code": code}, &login)
		} else {
			err = newAPIJSON(ctx, base, "POST", "/api/user/login/verify", &auth, map[string]string{"flow_token": flow, "method": "2fa", "code": code}, &login)
		}
		if err == nil {
			newAPIApplyLogin(&auth, login)
		}
		return auth, login, err
	}
	if password == "" {
		return auth, login, errors.New("请输入账号密码")
	}
	payload := map[string]string{"username": username, "password": password}
	var crypto struct {
		Enabled bool   `json:"enabled"`
		Kid     string `json:"kid"`
		Public  string `json:"public_key"`
	}
	err := newAPIJSON(ctx, base, "GET", "/api/user/login/encryption-key", nil, nil, &crypto)
	var remote *subRemoteError
	if err != nil && !(errors.As(err, &remote) && remote.Status == 404) {
		return auth, login, err
	}
	if crypto.Enabled {
		encrypted, e := newAPIEncryptPassword(password, crypto.Kid, crypto.Public)
		if e != nil {
			return auth, login, e
		}
		delete(payload, "password")
		payload["password_encrypted"] = encrypted
		payload["encryption_key_id"] = crypto.Kid
	}
	err = newAPIJSON(ctx, base, "POST", "/api/user/login", &auth, payload, &login)
	if err == nil {
		newAPIApplyLogin(&auth, login)
	}
	return auth, login, err
}

// Accept only the two session cookies used by New API. Profile validation is
// authoritative; extension-supplied identity fields are never trusted alone.
func (s *Service) newAPIBrowserAccount(w http.ResponseWriter, r *http.Request, base, identity, name, password string, browser newAPIBrowserAuth) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if browser.UserID <= 0 || len(browser.Username) == 0 || len(browser.Username) > 320 || len(browser.SessionID) > 512 || len(browser.Access) > 8192 || len(browser.Cookies) > 2 || (browser.Access == "" && len(browser.Cookies) == 0) {
		http.Error(w, "浏览器未返回有效的 New API 会话", 400)
		return
	}
	for name, value := range browser.Cookies {
		if (name != "session" && name != "new_api_refresh") || len(value) == 0 || len(value) > 8192 || strings.ContainsAny(value, ";\r\n\x00") {
			http.Error(w, "浏览器返回的站点会话无效", 400)
			return
		}
	}
	auth := subAuth{Kind: "newapi", Access: browser.Access, UserID: browser.UserID, Username: browser.Username, SessionID: browser.SessionID, ExpiresAt: browser.AccessExpiry, Cookies: browser.Cookies, BrowserLogin: true}
	var user newAPIUser
	if err := newAPIJSON(ctx, base, "GET", "/api/user/self", &auth, nil, &user); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if user.ID != browser.UserID || !newAPIUserMatches(identity, user) || !strings.EqualFold(browser.Username, user.Username) {
		http.Error(w, "登录账号与用户名不一致", 400)
		return
	}
	if r.PathValue("id") != "" {
		previous, _, err := s.newAPIAuth(ctx, r.PathValue("id"))
		if err != nil || previous.UserID != user.ID {
			http.Error(w, "登录账号身份已变化，请核对原站账号", 400)
			return
		}
	}
	s.newAPISaveVerifiedAccount(w, r, base, name, password, auth, user)
}

func newAPIQuota(ctx context.Context, base string) (float64, error) {
	var status struct {
		Quota float64 `json:"quota_per_unit"`
	}
	if err := newAPIJSON(ctx, base, "GET", "/api/status", nil, nil, &status); err != nil {
		return 0, err
	}
	if status.Quota <= 0 || math.IsNaN(status.Quota) || math.IsInf(status.Quota, 0) {
		return 0, errors.New("站点未提供有效的额度换算单位")
	}
	return status.Quota, nil
}
func (s *Service) newAPIAddAccount(w http.ResponseWriter, r *http.Request, base, username, name, password, flow, code string) {
	if flow != "" && (len(code) != 6 || strings.Trim(code, "0123456789") != "") {
		http.Error(w, "请输入六位验证码", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if flow == "" {
		var status struct {
			Turnstile bool `json:"turnstile_check"`
		}
		if err := newAPIJSON(ctx, base, "GET", "/api/status", nil, nil, &status); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if status.Turnstile {
			writeJSON(w, 200, map[string]any{"requires_browser": true, "browser_base": base, "browser_kind": "newapi"})
			return
		}
	}
	auth, login, err := newAPILoginSession(ctx, base, username, password, flow, code)
	if err != nil {
		var remote *subRemoteError
		if errors.As(err, &remote) && (strings.Contains(strings.ToUpper(remote.Reason), "TURNSTILE") || strings.Contains(strings.ToUpper(remote.Reason), "CAPTCHA")) {
			writeJSON(w, 200, map[string]any{"requires_browser": true, "browser_base": base, "browser_kind": "newapi"})
			return
		}
		http.Error(w, err.Error(), 400)
		return
	}
	owner, _ := s.controlUser(r)
	if login.Verification || login.TwoFA {
		if login.Verification {
			supported := false
			for _, m := range login.Methods {
				if m.Method == "2fa" {
					supported = true
				}
			}
			if !supported || login.Flow == "" {
				http.Error(w, "站点要求 Passkey 等额外验证，请先在原站调整登录验证方式后重试", 400)
				return
			}
			flow = login.Flow
		} else {
			raw, _ := json.Marshal(auth)
			flow = "cookie:" + base64.RawURLEncoding.EncodeToString(raw)
		}
		raw, _ := json.Marshal(subChallenge{Owner: owner, Base: base, Email: username, Name: name, Password: password, Temp: "newapi:" + flow, AccountID: r.PathValue("id"), AccountBase: subLoginBase(r), SyncModels: subInitialModels(r), Until: time.Now().Add(5 * time.Minute).Unix()})
		encrypted, e := s.control.encrypt(string(raw))
		if e != nil {
			http.Error(w, "验证会话创建失败", 503)
			return
		}
		writeJSON(w, 200, map[string]any{"requires_2fa": true, "challenge": encrypted})
		return
	}
	var user newAPIUser
	if err = newAPIJSON(ctx, base, "GET", "/api/user/self", &auth, nil, &user); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if user.ID <= 0 || !newAPIUserMatches(username, user) || (auth.UserID > 0 && auth.UserID != user.ID) {
		http.Error(w, "登录账号与用户名不一致", 400)
		return
	}
	s.newAPISaveVerifiedAccount(w, r, base, name, password, auth, user)
}

func (s *Service) newAPISaveVerifiedAccount(w http.ResponseWriter, r *http.Request, base, name, password string, auth subAuth, user newAPIUser) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	owner, _ := s.controlUser(r)
	var err error
	auth.UserID = user.ID
	auth.Username = user.Username
	if auth.Access == "" && len(auth.Cookies) == 0 {
		http.Error(w, "站点未返回登录会话", 400)
		return
	}
	auth.QuotaPerUnit, err = newAPIQuota(ctx, base)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	raw, _ := json.Marshal(auth)
	encrypted, err := s.control.encrypt(string(raw))
	if err != nil {
		http.Error(w, "凭据保存失败", 503)
		return
	}
	if r.PathValue("id") != "" {
		encryptedPassword := ""
		if password != "" {
			encryptedPassword, err = s.control.encrypt(password)
			if err != nil {
				http.Error(w, "凭据保存失败", 503)
				return
			}
		}
		s.subSaveLogin(w, r, base, user.Username, "newapi", encrypted, encryptedPassword)
		return
	}
	// email remains the legacy unique identity column, while login_name is the
	// explicit username used by new accounts and the UI. The password is stored
	// separately through the console encryption key so expired sessions can be
	// renewed without asking the operator to re-enter it.
	encryptedPassword := ""
	if password != "" {
		encryptedPassword, err = s.control.encrypt(password)
		if err != nil {
			http.Error(w, "凭据保存失败", 503)
			return
		}
	}
	var id string
	err = s.control.db.QueryRowContext(ctx, `INSERT INTO console_sub_accounts(id,owner,name,base,email,login_name,provider_kind,encrypted_auth,encrypted_login_password,state,job_kind,sync_models) VALUES($1,$2,$3,$4,$5,$5,'newapi',$6,$7,'queued','sync',$8) ON CONFLICT(owner,base,email) DO UPDATE SET name=excluded.name,login_name=excluded.login_name,provider_kind=excluded.provider_kind,encrypted_auth=excluded.encrypted_auth,encrypted_login_password=CASE WHEN excluded.encrypted_login_password<>'' THEN excluded.encrypted_login_password ELSE console_sub_accounts.encrypted_login_password END,state='queued',job_kind='sync',sync_models=excluded.sync_models,job_id='',message='',lease_until=NULL WHERE console_sub_accounts.state NOT IN ('queued','running') RETURNING id`, "sub_"+randomID()[:16], owner, name, base, user.Username, encrypted, encryptedPassword, mustJSON(subInitialModels(r))).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "该账号已有任务进行中，请等待完成", 409)
		return
	}
	if err != nil {
		http.Error(w, "账号保存失败", 503)
		return
	}
	writeJSON(w, 202, map[string]any{"id": id, "queued": true})
}
func (s *Service) newAPIAuth(ctx context.Context, account string) (subAuth, string, error) {
	return s.newAPIAuthAt(ctx, account, "")
}

func (s *Service) newAPIAuthAt(ctx context.Context, account, base string) (subAuth, string, error) {
	var auth subAuth
	var encrypted string
	err := s.control.db.QueryRowContext(ctx, `SELECT encrypted_auth FROM console_sub_accounts WHERE id=$1 AND provider_kind='newapi' AND ($2='' OR base=$2)`, account, base).Scan(&encrypted)
	if err != nil {
		return auth, "", err
	}
	raw, e := s.control.decrypt(encrypted)
	if e != nil || json.Unmarshal([]byte(raw), &auth) != nil {
		return auth, "", errors.New("账号凭据无效，请重新登录")
	}
	return auth, encrypted, nil
}
func (s *Service) newAPICall(ctx context.Context, account, base, method, path string, body, out any) error {
	var storedBase string
	if e := s.control.db.QueryRowContext(ctx, `SELECT base FROM console_sub_accounts WHERE id=$1 AND provider_kind='newapi'`, account).Scan(&storedBase); e != nil {
		return e
	}
	if storedBase != base {
		return errors.New("账号与站点地址不匹配")
	}

	auth, encrypted, err := s.newAPIAuthAt(ctx, account, base)
	if err != nil {
		return err
	}
	err = s.newAPIReadCall(ctx, account, base, method, path, &auth, body, out)
	var remote *subRemoteError
	if !errors.As(err, &remote) || remote.Status != 401 {
		return err
	}
	// Only rejected reads (including explicit key reveal) are safe to repeat.
	if method != "GET" && !(method == "POST" && newAPIKeyReadPath(path)) {
		return err
	}
	lockCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	unlock, e := s.subLockAuth(lockCtx, account)
	if e != nil {
		return e
	}
	defer unlock()
	next, current, e := s.newAPIAuthAt(lockCtx, account, base)
	if e != nil {
		return e
	}
	if current == encrypted {
		var encryptedPassword string
		if e = s.control.db.QueryRowContext(lockCtx, `SELECT encrypted_login_password FROM console_sub_accounts WHERE id=$1`, account).Scan(&encryptedPassword); e != nil {
			return e
		}
		var password string
		if encryptedPassword != "" {
			password, e = s.control.decrypt(encryptedPassword)
			if e != nil {
				return errors.New("自动登录凭据无法解密，请重新登录")
			}
		}
		var login newAPILogin
		refreshErr := error(nil)
		if next.Cookies["new_api_refresh"] != "" {
			refreshErr = newAPIJSON(lockCtx, base, "POST", "/api/user/auth/refresh", &next, nil, &login)
			if refreshErr == nil && (login.Access == "" || login.User.ID != next.UserID) {
				refreshErr = errors.New("刷新会话身份不匹配")
			}
		}
		if refreshErr != nil || login.Access == "" {
			if next.BrowserLogin {
				return errors.New("站点浏览器会话已失效，请重新登录并在原站完成验证")
			}
			if password == "" {
				return subMissingLoginPasswordError(refreshErr)
			}
			identity := next
			var loginResult newAPILogin
			next, loginResult, e = newAPILoginSession(lockCtx, base, next.Username, password, "", "")
			if e != nil {
				return e
			}
			if loginResult.Verification || loginResult.TwoFA {
				return errors.New("站点需要二次验证，请手动完成登录")
			}
			if next.Access == "" && next.Cookies["session"] == "" {
				return errors.New("站点未返回登录会话")
			}
			var user newAPIUser
			if e = newAPIJSON(lockCtx, base, "GET", "/api/user/self", &next, nil, &user); e != nil {
				return e
			}
			if user.ID <= 0 || user.ID != identity.UserID || !strings.EqualFold(user.Username, identity.Username) || (next.UserID > 0 && next.UserID != user.ID) {
				return errors.New("自动登录账号身份不匹配")
			}
			next.UserID, next.Username, next.QuotaPerUnit = user.ID, user.Username, identity.QuotaPerUnit
		} else {
			newAPIApplyLogin(&next, login)
		}
		raw, _ := json.Marshal(next)
		encoded, e := s.control.encrypt(string(raw))
		if e != nil {
			return e
		}
		res, e := s.control.db.ExecContext(lockCtx, `UPDATE console_sub_accounts SET encrypted_auth=$3 WHERE id=$1 AND encrypted_auth=$2`, account, current, encoded)
		if e != nil {
			return e
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errors.New("账号会话已更新，请重试")
		}
	}
	return s.newAPIReadCall(ctx, account, base, method, path, &next, body, out)
}
func (s *Service) isNewAPI(ctx context.Context, account string) bool {
	var kind string
	_ = s.control.db.QueryRowContext(ctx, `SELECT provider_kind FROM console_sub_accounts WHERE id=$1`, account).Scan(&kind)
	return kind == "newapi"
}
