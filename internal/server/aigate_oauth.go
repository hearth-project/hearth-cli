package server

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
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
	goID         string
	challenge    string
	redirectURI  string
	authorizeURL string
	loopback     bool
	expiresAt    int64
	scannedAt    int64
	status       string // "pending" | "processing" | "ready" | "error"
	email        string
	errMsg       string
}

type aigateOAuthStore struct {
	mu      sync.Mutex
	entries map[string]*aigateOAuthPending
	byGoID  map[string]string
}

func newAIGateOAuthStore() *aigateOAuthStore {
	return &aigateOAuthStore{
		entries: make(map[string]*aigateOAuthPending),
		byGoID:  make(map[string]string),
	}
}

func (st *aigateOAuthStore) deleteLocked(state string) {
	if v, ok := st.entries[state]; ok {
		if v.goID != "" {
			delete(st.byGoID, v.goID)
		}
		delete(st.entries, state)
	}
}

func (st *aigateOAuthStore) pruneLocked(now int64) {
	for k, v := range st.entries {
		if v.expiresAt <= now {
			st.deleteLocked(k)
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

	params := u.Query()
	params.Set("response_type", "code")
	params.Set("client_id", s.cfg.AIGateAppKey)
	params.Set("redirect_uri", redirectURI)
	params.Set("state", state)
	params.Set("scope", "get_user_info")
	u.RawQuery = params.Encode()
	authorizeURL := u.String()

	var goID, qrURL string
	if !loopback {
		if ru, parseErr := url.Parse(redirectURI); parseErr == nil && (ru.Scheme == "http" || ru.Scheme == "https") && ru.Host != "" {
			goID = base64.RawURLEncoding.EncodeToString(crypto.RandomBytes(12))
			qrURL = ru.Scheme + "://" + ru.Host + "/v1/auth/aigate/go/" + goID
		}
	}

	s.aigateOAuth.mu.Lock()
	s.aigateOAuth.pruneLocked(now)
	if len(s.aigateOAuth.entries) >= aigateMaxPendingOAuth {
		s.aigateOAuth.mu.Unlock()
		writeErr(w, http.StatusTooManyRequests, "too many pending logins")
		return
	}
	s.aigateOAuth.entries[state] = &aigateOAuthPending{
		goID:         goID,
		challenge:    q.Challenge,
		redirectURI:  redirectURI,
		authorizeURL: authorizeURL,
		loopback:     loopback,
		expiresAt:    now + aigateOAuthTTL,
		status:       "pending",
	}
	if goID != "" {
		s.aigateOAuth.byGoID[goID] = state
	}
	s.aigateOAuth.mu.Unlock()

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, api.AIGateStartResponse{
		State:        state,
		AuthorizeURL: authorizeURL,
		QRURL:        qrURL,
		ExpiresIn:    aigateOAuthTTL,
	})
}

func (s *Server) aigateOAuthGo(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeOAuthHTML(w, http.StatusGone, false, "二维码已过期", "二维码已过期，请在 Mac 上的 Hearth 点击刷新重新扫码", "")
		return
	}
	now := s.now()
	s.aigateOAuth.mu.Lock()
	s.aigateOAuth.pruneLocked(now)
	state, ok := s.aigateOAuth.byGoID[id]
	var entry *aigateOAuthPending
	if ok {
		entry, ok = s.aigateOAuth.entries[state]
	}
	if !ok || entry.expiresAt <= now || entry.loopback || entry.authorizeURL == "" || entry.status != "pending" {
		s.aigateOAuth.mu.Unlock()
		writeOAuthHTML(w, http.StatusGone, false, "二维码已过期", "二维码已过期，请在 Mac 上的 Hearth 点击刷新重新扫码", "")
		return
	}
	if r.Method == http.MethodGet && entry.scannedAt == 0 {
		entry.scannedAt = now
	}
	target := entry.authorizeURL
	s.aigateOAuth.mu.Unlock()

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, target, http.StatusFound)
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
				s.aigateOAuth.deleteLocked(state)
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
			s.aigateOAuth.deleteLocked(state)
		} else {
			cur.status = "ready"
			cur.email = email
		}
	}
	s.aigateOAuth.mu.Unlock()
	return email, 0, ""
}

func writeOAuthHTML(w http.ResponseWriter, status int, ok bool, headline, subtitle, detail string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)

	iconClass := "icon err"
	iconSVG := `<svg viewBox="0 0 24 24" width="36" height="36" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><line x1="12" y1="8" x2="12" y2="12.5"/><circle cx="12" cy="16.2" r="0.8" fill="currentColor" stroke="none"/></svg>`
	guideClass := "guide"
	guideText := "请点左上角 × 关闭此页，返回电脑重新扫码"
	if ok {
		iconClass = "icon ok"
		iconSVG = `<svg viewBox="0 0 24 24" width="36" height="36" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M8.5 12.4l2.4 2.4 4.8-5.1"/></svg>`
		guideClass = "guide ok"
		guideText = "已完成 · 直接点左上角关闭或切回电脑即可"
	}
	detailHTML := ""
	if detail = strings.TrimSpace(detail); detail != "" {
		detailHTML = fmt.Sprintf(`<div class="detail">%s</div>`, html.EscapeString(detail))
	}
	escHead := html.EscapeString(headline)
	escSub := html.EscapeString(subtitle)
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="color-scheme" content="light dark">
<title>Hearth · %s</title>
<style>
:root{color-scheme:light dark;--bg:#f5f6f8;--card:#ffffff;--border:rgba(15,23,42,.08);--text:#0f172a;--muted:#475569;--pill-bg:#f1f5f9;--pill-text:#334155;--btn-bg:#0f172a;--btn-text:#ffffff;--ok-bg:rgba(22,163,74,.12);--ok-fg:#16a34a;--ok-pill-bg:rgba(22,163,74,.08);--ok-pill-fg:#15803d;--err-bg:rgba(220,38,38,.12);--err-fg:#dc2626}
@media (prefers-color-scheme:dark){:root{--bg:#0b0f17;--card:#141b27;--border:rgba(255,255,255,.09);--text:#f1f5f9;--muted:#94a3b8;--pill-bg:rgba(255,255,255,.07);--pill-text:#cbd5e1;--btn-bg:#f1f5f9;--btn-text:#0f172a;--ok-bg:rgba(34,197,94,.16);--ok-fg:#4ade80;--ok-pill-bg:rgba(34,197,94,.12);--ok-pill-fg:#86efac;--err-bg:rgba(248,113,113,.16);--err-fg:#f87171}}
*{box-sizing:border-box}
[hidden]{display:none!important}
html,body{height:100%%;margin:0}
body{font-family:-apple-system,BlinkMacSystemFont,"PingFang SC","SF Pro Text","Helvetica Neue",sans-serif;background:var(--bg);color:var(--text);display:flex;align-items:center;justify-content:center;padding:24px;-webkit-font-smoothing:antialiased}
.card{width:100%%;max-width:360px;background:var(--card);border:1px solid var(--border);border-radius:20px;padding:32px 24px 28px;text-align:center;box-shadow:0 10px 30px rgba(0,0,0,.08)}
.icon{width:64px;height:64px;margin:0 auto 18px;border-radius:999px;display:flex;align-items:center;justify-content:center}
.icon.ok{background:var(--ok-bg);color:var(--ok-fg)}
.icon.err{background:var(--err-bg);color:var(--err-fg)}
h1{font-size:21px;font-weight:600;margin:0 0 10px;letter-spacing:-.01em}
p{font-size:14px;line-height:1.6;color:var(--muted);margin:0}
.detail{margin-top:16px;padding:8px 12px;border-radius:10px;background:var(--pill-bg);color:var(--pill-text);font-size:13px;word-break:break-word}
.guide{margin-top:22px;padding:10px 14px;border-radius:12px;background:var(--pill-bg);color:var(--muted);font-size:13px;line-height:1.5;user-select:none}
.guide.ok{background:var(--ok-pill-bg);color:var(--ok-pill-fg);font-weight:500}
button{margin-top:22px;width:100%%;padding:11px 16px;border:0;border-radius:12px;background:var(--btn-bg);color:var(--btn-text);font-size:14px;font-weight:500;cursor:pointer;transition:opacity .15s ease}
button:active{opacity:.85}
button:disabled,button.muted{background:var(--pill-bg);color:var(--muted);cursor:default;opacity:1;font-size:13px;font-weight:400;line-height:1.5}
</style>
</head>
<body>
<main class="card">
<div class="%s">%s</div>
<h1>%s</h1>
<p>%s</p>
%s
<div class="%s" id="closeGuide">%s</div>
<button type="button" id="closeBtn" hidden>关闭窗口</button>
</main>
<script>
(function(){
  var btn=document.getElementById("closeBtn");
  var guide=document.getElementById("closeGuide");
  if(!btn){return;}
  var hasOpener=false;
  try{hasOpener=!!window.opener;}catch(e){}
  if(!hasOpener){return;}
  btn.hidden=false;
  if(guide){guide.hidden=true;}
  btn.addEventListener("click",function(){
    if(btn.disabled){return;}
    try{window.close();}catch(e){}
    try{if(window.WeixinJSBridge&&typeof window.WeixinJSBridge.call==="function"){window.WeixinJSBridge.call("closeWindow");}}catch(e){}
    try{if(window.hiJSBridge&&typeof window.hiJSBridge.closeWindow==="function"){window.hiJSBridge.closeWindow();}}catch(e){}
    try{if(window.infoflow&&typeof window.infoflow.closeWindow==="function"){window.infoflow.closeWindow();}}catch(e){}
    setTimeout(function(){
      if(!window.closed){
        btn.disabled=true;
        btn.classList.add("muted");
        btn.textContent="浏览器不支持自动关闭，请手动关闭此标签页";
      }
    },180);
  });
})();
</script>
</body>
</html>`, escHead, iconClass, iconSVG, escHead, escSub, detailHTML, guideClass, html.EscapeString(guideText))
}

func (s *Server) aigateOAuthCallbackGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	email, status, msg := s.completeAIGateOAuth(r.Context(), q.Get("state"), q.Get("code"), q.Get("error"), q.Get("error_description"), false)
	if status != 0 {
		writeOAuthHTML(w, status, false, "登录未完成", "请返回 Mac 上的 Hearth 重试扫码登录", msg)
		return
	}
	writeOAuthHTML(w, http.StatusOK, true, "登录成功", "Mac 上的 Hearth 已自动进入控制台，可直接关闭此页面", email)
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
	scannedAt := entry.scannedAt
	email := entry.email
	errMsg := entry.errMsg
	if status == "ready" || status == "error" {
		s.aigateOAuth.deleteLocked(q.State)
	}
	s.aigateOAuth.mu.Unlock()

	w.Header().Set("Cache-Control", "no-store")
	switch status {
	case "ready":
		writeJSON(w, http.StatusOK, api.AIGatePollResponse{Status: "ready", Email: email})
	case "error":
		writeErr(w, http.StatusForbidden, errMsg)
	default:
		if scannedAt > 0 {
			writeJSON(w, http.StatusOK, api.AIGatePollResponse{Status: "scanned"})
		} else {
			writeJSON(w, http.StatusOK, api.AIGatePollResponse{Status: "pending"})
		}
	}
}
