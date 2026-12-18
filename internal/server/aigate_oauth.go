package server

import (
	"context"
	"crypto/hmac"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/crypto"
)

const (
	defaultEACProdBase    = "https://uuap.baidu.com"
	defaultEACBetaBase    = "https://itebeta.baidu.com"
	aigateOAuthTTL        = 300
	aigateMaxPendingOAuth = 1024
)

type aigateOAuthPending struct {
	challenge   string
	redirectURI string
	loopback    bool
	expiresAt   int64
	status      string // "pending" | "processing" | "ready" | "error"
	email       string
	errMsg      string
}

type aigateOAuthStore struct {
	mu      sync.Mutex
	entries map[string]*aigateOAuthPending
}

func newAIGateOAuthStore() *aigateOAuthStore {
	return &aigateOAuthStore{entries: make(map[string]*aigateOAuthPending)}
}

func (st *aigateOAuthStore) pruneLocked(now int64) {
	for k, v := range st.entries {
		if v.expiresAt <= now {
			delete(st.entries, k)
		}
	}
}

func validAIGateChallenge(ch string) bool {
	b, err := hex.DecodeString(ch)
	return err == nil && len(b) == 32
}

func validLoopbackRedirectURI(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	host := u.Hostname()
	if host != "localhost" && host != "127.0.0.1" {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return false
	}
	return u.Path == "/callback"
}

func (s *Server) resolveDirectCallbackURL(r *http.Request) (string, error) {
	if s.cfg.AIGateRedirectURL != "" {
		return s.cfg.AIGateRedirectURL, nil
	}
	if s.cfg.Dist != nil && strings.TrimSpace(s.cfg.Dist.PublicURL) != "" {
		return strings.TrimRight(strings.TrimSpace(s.cfg.Dist.PublicURL), "/") + "/v1/auth/aigate/callback", nil
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		return "", errors.New("cannot determine callback host")
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		scheme = "https"
	}
	return scheme + "://" + host + "/v1/auth/aigate/callback", nil
}

func (s *Server) aigateOAuthStart(w http.ResponseWriter, r *http.Request) {
	var q api.AIGateStartRequest
	if !readJSON(w, r, &q) {
		return
	}
	if !validAIGateChallenge(q.Challenge) {
		writeErr(w, http.StatusBadRequest, "invalid challenge")
		return
	}
	var redirectURI string
	var loopback bool
	if s.aigateLoopback {
		if strings.TrimSpace(q.LoopbackRedirectURI) == "" {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, api.AIGateStartResponse{NeedLoopback: true})
			return
		}
		if !validLoopbackRedirectURI(q.LoopbackRedirectURI) {
			writeErr(w, http.StatusBadRequest, "invalid loopback redirect URI")
			return
		}
		redirectURI = q.LoopbackRedirectURI
		loopback = true
	} else {
		if strings.TrimSpace(q.LoopbackRedirectURI) != "" {
			writeErr(w, http.StatusBadRequest, "loopback redirect is not enabled on this server")
			return
		}
		var err error
		redirectURI, err = s.resolveDirectCallbackURL(r)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	u, err := url.Parse(s.aigateOAuthBase + "/oauth2.0/authorize")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "invalid EAC OAuth2 base URL")
		return
	}
	now := s.now()
	state := hex.EncodeToString(crypto.RandomBytes(16))

	s.aigateOAuth.mu.Lock()
	s.aigateOAuth.pruneLocked(now)
	if len(s.aigateOAuth.entries) >= aigateMaxPendingOAuth {
		s.aigateOAuth.mu.Unlock()
		writeErr(w, http.StatusTooManyRequests, "too many pending logins")
		return
	}
	s.aigateOAuth.entries[state] = &aigateOAuthPending{
		challenge:   q.Challenge,
		redirectURI: redirectURI,
		loopback:    loopback,
		expiresAt:   now + aigateOAuthTTL,
		status:      "pending",
	}
	s.aigateOAuth.mu.Unlock()

	params := u.Query()
	params.Set("response_type", "code")
	params.Set("client_id", s.cfg.AIGateAppKey)
	params.Set("redirect_uri", redirectURI)
	params.Set("state", state)
	params.Set("scope", "get_user_info")
	u.RawQuery = params.Encode()

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, api.AIGateStartResponse{
		State:        state,
		AuthorizeURL: u.String(),
		ExpiresIn:    aigateOAuthTTL,
	})
}

func (s *Server) exchangeEACCode(ctx context.Context, code, redirectURI string) (subject, email string, status int, msg string) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", s.cfg.AIGateAppKey)
	form.Set("client_secret", s.cfg.AIGateSecretKey)
	form.Set("redirect_uri", redirectURI)
	form.Set("code", code)

	tokReq, err := http.NewRequestWithContext(ctx, http.MethodPost, s.aigateOAuthBase+"/oauth2.0/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", http.StatusInternalServerError, "EAC token request failed"
	}
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokResp, err := s.uuapClient.Do(tokReq)
	if err != nil {
		return "", "", http.StatusForbidden, "EAC token exchange failed"
	}
	defer tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusOK {
		return "", "", http.StatusForbidden, fmt.Sprintf("EAC token exchange HTTP %d", tokResp.StatusCode)
	}
	var tok struct {
		Username         string `json:"username"`
		AccessToken      string `json:"access_token"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(tokResp.Body, 64<<10)).Decode(&tok); err != nil {
		return "", "", http.StatusForbidden, "invalid EAC token response"
	}
	if tok.Error != "" || strings.TrimSpace(tok.AccessToken) == "" {
		return "", "", http.StatusForbidden, "EAC token exchange rejected"
	}

	infoReq, err := http.NewRequestWithContext(ctx, http.MethodGet, s.aigateOAuthBase+"/oauth2.0/userinfo", nil)
	if err != nil {
		return "", "", http.StatusInternalServerError, "EAC userinfo request failed"
	}
	infoReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	infoResp, err := s.uuapClient.Do(infoReq)
	if err != nil {
		return "", "", http.StatusForbidden, "EAC userinfo request failed"
	}
	defer infoResp.Body.Close()
	if infoResp.StatusCode != http.StatusOK {
		return "", "", http.StatusForbidden, fmt.Sprintf("EAC userinfo HTTP %d", infoResp.StatusCode)
	}
	var info struct {
		Sub   string `json:"sub"`
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := json.NewDecoder(io.LimitReader(infoResp.Body, 64<<10)).Decode(&info); err != nil {
		return "", "", http.StatusForbidden, "invalid EAC userinfo response"
	}

	rawSub := strings.TrimSpace(tok.Username)
	if rawSub == "" {
		rawSub = strings.TrimSpace(info.Sub)
	}
	subject = strings.ToLower(rawSub)
	if subject == "" || len(subject) > 256 {
		return "", "", http.StatusForbidden, "invalid EAC account identity"
	}
	email = normEmail(info.Email)
	if !validAIGateEmail(email) {
		if s.cfg.AIGateEmailDomain == "" {
			return "", "", http.StatusForbidden, "EAC account has no verified email"
		}
		email = normEmail(subject + "@" + s.cfg.AIGateEmailDomain)
		if !validAIGateEmail(email) {
			return "", "", http.StatusForbidden, "invalid EAC account identity"
		}
	}
	return subject, email, 0, ""
}

func (s *Server) completeAIGateOAuth(ctx context.Context, state, code, oauthErr, errDesc string, expectLoopback bool) (email string, status int, msg string) {
	state = strings.TrimSpace(state)
	if state == "" {
		return "", http.StatusBadRequest, "missing state"
	}
	now := s.now()

	s.aigateOAuth.mu.Lock()
	s.aigateOAuth.pruneLocked(now)
	entry, ok := s.aigateOAuth.entries[state]
	if !ok || entry.expiresAt <= now {
		s.aigateOAuth.mu.Unlock()
		return "", http.StatusForbidden, "invalid or expired login state"
	}
	if entry.loopback != expectLoopback {
		s.aigateOAuth.mu.Unlock()
		return "", http.StatusForbidden, "callback mode mismatch"
	}
	if entry.status != "pending" {
		s.aigateOAuth.mu.Unlock()
		return "", http.StatusForbidden, "login state already used"
	}
	entry.status = "processing"
	challenge := entry.challenge
	redirectURI := entry.redirectURI
	s.aigateOAuth.mu.Unlock()

	fail := func(code int, reason string) (string, int, string) {
		s.aigateOAuth.mu.Lock()
		if cur, exists := s.aigateOAuth.entries[state]; exists {
			if expectLoopback {
				delete(s.aigateOAuth.entries, state)
			} else {
				cur.status = "error"
				cur.errMsg = reason
			}
		}
		s.aigateOAuth.mu.Unlock()
		return "", code, reason
	}

	if oauthErr = strings.TrimSpace(oauthErr); oauthErr != "" {
		reason := oauthErr
		if errDesc = strings.TrimSpace(errDesc); errDesc != "" {
			reason += ": " + errDesc
		}
		return fail(http.StatusForbidden, reason)
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return fail(http.StatusBadRequest, "missing authorization code")
	}

	subject, email, st, errMsg := s.exchangeEACCode(ctx, code, redirectURI)
	if st != 0 {
		return fail(st, errMsg)
	}

	var dbErr error
	if _, dbErr = s.st.db.Exec("DELETE FROM aigate_grants WHERE expires_at<=?", now); dbErr == nil {
		_, dbErr = s.st.db.Exec("INSERT INTO aigate_grants(challenge,subject,email,expires_at) VALUES(?,?,?,?)", challenge, subject, email, now+aigateOAuthTTL)
	}
	if dbErr != nil {
		return fail(http.StatusInternalServerError, "failed to record login grant")
	}

	s.aigateOAuth.mu.Lock()
	if cur, exists := s.aigateOAuth.entries[state]; exists {
		if expectLoopback {
			delete(s.aigateOAuth.entries, state)
		} else {
			cur.status = "ready"
			cur.email = email
		}
	}
	s.aigateOAuth.mu.Unlock()
	return email, 0, ""
}

func writeOAuthHTML(w http.ResponseWriter, status int, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<!doctype html><html lang=\"zh-CN\"><head><meta charset=\"utf-8\"><title>%s</title></head><body style=\"font-family:-apple-system,BlinkMacSystemFont,sans-serif;max-width:480px;margin:80px auto;padding:0 20px;line-height:1.6\"><h2>%s</h2><p>%s</p></body></html>",
		html.EscapeString(title), html.EscapeString(title), html.EscapeString(body))
}

func (s *Server) aigateOAuthCallbackGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	email, status, msg := s.completeAIGateOAuth(r.Context(), q.Get("state"), q.Get("code"), q.Get("error"), q.Get("error_description"), false)
	if status != 0 {
		writeOAuthHTML(w, status, "Hearth 登录认证失败", msg)
		return
	}
	writeOAuthHTML(w, http.StatusOK, "Hearth 登录认证成功", fmt.Sprintf("Hearth 登录认证成功（%s），可关闭此窗口返回终端。", email))
}

func (s *Server) aigateOAuthCallbackPost(w http.ResponseWriter, r *http.Request) {
	var q api.AIGateCallbackRequest
	if !readJSON(w, r, &q) {
		return
	}
	email, status, msg := s.completeAIGateOAuth(r.Context(), q.State, q.Code, q.Error, q.ErrorDescription, true)
	if status != 0 {
		writeErr(w, status, msg)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"email": email})
}

func (s *Server) aigateOAuthPoll(w http.ResponseWriter, r *http.Request) {
	var q api.AIGatePollRequest
	if !readJSON(w, r, &q) {
		return
	}
	q.State = strings.TrimSpace(q.State)
	if q.State == "" || !validAIGateChallenge(q.Challenge) {
		writeErr(w, http.StatusBadRequest, "invalid poll request")
		return
	}
	now := s.now()
	s.aigateOAuth.mu.Lock()
	s.aigateOAuth.pruneLocked(now)
	entry, ok := s.aigateOAuth.entries[q.State]
	if !ok || entry.expiresAt <= now || !hmac.Equal([]byte(entry.challenge), []byte(q.Challenge)) {
		s.aigateOAuth.mu.Unlock()
		writeErr(w, http.StatusForbidden, "invalid or expired login state")
		return
	}
	status := entry.status
	email := entry.email
	errMsg := entry.errMsg
	if status == "ready" || status == "error" {
		delete(s.aigateOAuth.entries, q.State)
	}
	s.aigateOAuth.mu.Unlock()

	w.Header().Set("Cache-Control", "no-store")
	switch status {
	case "ready":
		writeJSON(w, http.StatusOK, api.AIGatePollResponse{Status: "ready", Email: email})
	case "error":
		writeErr(w, http.StatusForbidden, errMsg)
	default:
		writeJSON(w, http.StatusOK, api.AIGatePollResponse{Status: "pending"})
	}
}
