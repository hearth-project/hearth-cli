package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteOAuthHTMLSuccessAndErrors(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		ok        bool
		headline  string
		subtitle  string
		detail    string
		wantIcon  string
		wantGuide string
	}{
		{
			name:      "success",
			status:    http.StatusOK,
			ok:        true,
			headline:  "登录成功",
			subtitle:  "Mac 上的 Hearth 已自动进入控制台，可直接关闭此页面",
			detail:    "alice@example.com",
			wantIcon:  `class="icon ok"`,
			wantGuide: "已完成 · 直接点左上角关闭或切回电脑即可",
		},
		{
			name:      "error",
			status:    http.StatusBadRequest,
			ok:        false,
			headline:  "登录未完成",
			subtitle:  "请返回 Mac 上的 Hearth 重试扫码登录",
			detail:    "missing state",
			wantIcon:  `class="icon err"`,
			wantGuide: "请点左上角 × 关闭此页，返回电脑重新扫码",
		},
		{
			name:      "expired",
			status:    http.StatusGone,
			ok:        false,
			headline:  "二维码已过期",
			subtitle:  "二维码已过期，请在 Mac 上的 Hearth 点击刷新重新扫码",
			detail:    "",
			wantIcon:  `class="icon err"`,
			wantGuide: "请点左上角 × 关闭此页，返回电脑重新扫码",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeOAuthHTML(rec, tc.status, tc.ok, tc.headline, tc.subtitle, tc.detail)

			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
				t.Fatalf("Content-Type = %q, want text/html; charset=utf-8", ct)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", cc)
			}
			if rp := rec.Header().Get("Referrer-Policy"); rp != "no-referrer" {
				t.Fatalf("Referrer-Policy = %q, want no-referrer", rp)
			}
			if xcto := rec.Header().Get("X-Content-Type-Options"); xcto != "nosniff" {
				t.Fatalf("X-Content-Type-Options = %q, want nosniff", xcto)
			}
			if csp := rec.Header().Get("Content-Security-Policy"); csp != "" {
				t.Fatalf("unexpected Content-Security-Policy header %q that could block inline script", csp)
			}

			body := rec.Body.String()
			for _, want := range []string{
				tc.wantIcon,
				tc.headline,
				tc.subtitle,
				`id="closeGuide"`,
				tc.wantGuide,
				`<button type="button" id="closeBtn" hidden>关闭窗口</button>`,
				`[hidden]{display:none!important}`,
				`window.opener`,
				`window.close()`,
				`!window.closed`,
				`btn.disabled=true`,
				`浏览器不支持自动关闭，请手动关闭此标签页`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("HTML missing %q:\n%s", want, body)
				}
			}

			// Must never use inline onclick handlers (avoids CSP handler conflicts and dead clicks).
			if strings.Contains(strings.ToLower(body), "onclick=") {
				t.Errorf("HTML must not contain inline onclick= attribute:\n%s", body)
			}

			if tc.detail != "" {
				if !strings.Contains(body, `<div class="detail">`+tc.detail+`</div>`) {
					t.Errorf("HTML missing detail pill for %q", tc.detail)
				}
			} else if strings.Contains(body, `<div class="detail">`) {
				t.Errorf("HTML should omit empty detail pill")
			}
		})
	}
}

func TestWriteOAuthHTMLEscapesUntrustedContent(t *testing.T) {
	rec := httptest.NewRecorder()
	writeOAuthHTML(rec, http.StatusForbidden, false, "<img src=x onerror=1>", "sub<script>", "<script>alert(1)</script>")

	body := rec.Body.String()
	for _, raw := range []string{"<img src=x onerror=1>", "sub<script>", "<script>alert(1)</script>"} {
		if strings.Contains(body, raw) {
			t.Fatalf("HTML reflected unescaped payload %q", raw)
		}
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("HTML missing escaped detail payload")
	}
}

func TestAIGateOAuthCallbackAndGoErrorPagesUseSafeCloseUX(t *testing.T) {
	srv, err := New(Config{
		DataDir:         t.TempDir(),
		Registration:    RegistrationClosed,
		AIGateAppKey:    "test-app-key",
		AIGateSecretKey: "test-secret-key",
		AuthPerMin:      100,
		EnrollPerMin:    100,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	for _, tc := range []struct {
		name       string
		path       string
		wantStatus int
		wantHead   string
	}{
		{
			name:       "expired go link",
			path:       "/v1/auth/aigate/go/expired-id",
			wantStatus: http.StatusGone,
			wantHead:   "二维码已过期",
		},
		{
			name:       "callback missing state",
			path:       "/v1/auth/aigate/callback",
			wantStatus: http.StatusBadRequest,
			wantHead:   "登录未完成",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			srv.BootstrapHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			body := rec.Body.String()
			if !strings.Contains(body, tc.wantHead) {
				t.Fatalf("body missing headline %q:\n%s", tc.wantHead, body)
			}
			if !strings.Contains(body, `<button type="button" id="closeBtn" hidden>关闭窗口</button>`) {
				t.Fatalf("close button must be hidden by default:\n%s", body)
			}
			if !strings.Contains(body, "请点左上角 × 关闭此页，返回电脑重新扫码") {
				t.Fatalf("body missing error manual-close guidance:\n%s", body)
			}
		})
	}
}
