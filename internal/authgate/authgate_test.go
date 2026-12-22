package authgate

import (
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"atalk/internal/authtoken"
)

const (
	origin = "https://zo.example:4443"
	broker = "https://auth.example"
)

func newGate(t *testing.T) (*Gate, ed25519.PrivateKey, *time.Time) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	g := &Gate{Origin: origin, Broker: broker, Key: pub, Allow: []string{"Me@Example.com"}, Secret: []byte(strings.Repeat("k", 32)), TTL: 12 * time.Hour,
		Now: func() time.Time { return now }}
	return g, priv, &now
}

func do(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// login 은 start → (인증 서버가 서명) → POST /auth/return 을 거쳐 응답을 준다.
func login(t *testing.T, g *Gate, priv ed25519.PrivateKey, email, aud string, tamper func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	h := g.Handler()
	w := do(h, httptest.NewRequest("GET", "/_gate/start?rd=/agent_plt/x%3Fa=1", nil))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("start %d", w.Code)
	}
	loc, _ := url.Parse(w.Header().Get("Location"))
	if !strings.HasPrefix(loc.String(), broker+"/auth?") || loc.Query().Get("target") != origin {
		t.Fatalf("start → %s", loc)
	}
	nonce := loc.Query().Get("nonce")
	var ck *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == nonceCookie {
			ck = c
		}
	}
	tok, err := authtoken.Sign(priv, authtoken.Claims{Iss: broker, Aud: aud, Nonce: nonce, Sub: "1", Email: email, Exp: g.now().Add(30 * time.Second).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", returnPath, strings.NewReader(url.Values{"t": {tok}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", origin)
	r.AddCookie(ck)
	if tamper != nil {
		tamper(r)
	}
	return do(h, r)
}

func sessionOf(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == SessionCookie && c.MaxAge > 0 {
			return c
		}
	}
	return nil
}

func verify(g *Gate, c *http.Cookie, accept string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/_gate/verify", nil)
	r.Header.Set("X-Forwarded-Method", "GET")
	r.Header.Set("X-Forwarded-Uri", "/agent_plt/")
	r.Header.Set("Accept", accept)
	if c != nil {
		r.AddCookie(c)
	}
	return do(g.Handler(), r)
}

func TestLoginAndVerify(t *testing.T) {
	g, priv, now := newGate(t)
	w := login(t, g, priv, "me@example.com", origin, nil)
	c := sessionOf(w)
	if w.Code != http.StatusSeeOther || c == nil || w.Header().Get("Location") != "/agent_plt/x?a=1" {
		t.Fatalf("로그인: %d %v %q", w.Code, c, w.Header().Get("Location"))
	}
	if !c.HttpOnly || !c.Secure || c.Path != "/" {
		t.Errorf("쿠키 속성: %+v", c)
	}
	if v := verify(g, c, "*/*"); v.Code != http.StatusOK || v.Header().Get("X-Gate-User") != "me@example.com" {
		t.Errorf("verify %d %q", v.Code, v.Header().Get("X-Gate-User"))
	}
	// 만료
	*now = now.Add(13 * time.Hour)
	if v := verify(g, c, "*/*"); v.Code != http.StatusUnauthorized {
		t.Errorf("만료 뒤 %d", v.Code)
	}
}

func TestVerifyWithoutLogin(t *testing.T) {
	g, _, _ := newGate(t)
	if v := verify(g, nil, "text/html,application/xhtml+xml"); v.Code != http.StatusFound || !strings.HasPrefix(v.Header().Get("Location"), "/_gate/start?rd=%2Fagent_plt%2F") {
		t.Errorf("화면 요청: %d %q", v.Code, v.Header().Get("Location"))
	}
	if v := verify(g, nil, "application/json"); v.Code != http.StatusUnauthorized {
		t.Errorf("API 요청: %d", v.Code)
	}
	forged := &http.Cookie{Name: SessionCookie, Value: "bWVAZXhhbXBsZS5jb218OTk5OTk5OTk5OQ.AAAA"}
	if v := verify(g, forged, "*/*"); v.Code != http.StatusUnauthorized {
		t.Errorf("서명 없는 쿠키: %d", v.Code)
	}
}

func TestLoginRejects(t *testing.T) {
	cases := map[string]struct {
		email, aud string
		tamper     func(*http.Request)
	}{
		"명단에 없음":    {"other@example.com", origin, nil},
		"다른 대상":     {"me@example.com", "https://evil.example", nil},
		"다른 origin": {"me@example.com", origin, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }},
		"nonce 쿠키 없음": {"me@example.com", origin, func(r *http.Request) {
			r.Header.Del("Cookie")
		}},
	}
	for name, c := range cases {
		g, priv, _ := newGate(t)
		if w := login(t, g, priv, c.email, c.aud, c.tamper); w.Code != http.StatusForbidden || sessionOf(w) != nil {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
}

func TestNonceOnce(t *testing.T) {
	g, priv, _ := newGate(t)
	var replay *http.Request
	w := login(t, g, priv, "me@example.com", origin, func(r *http.Request) {
		replay = r.Clone(r.Context())
	})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("첫 로그인 %d", w.Code)
	}
	// 같은 nonce 쿠키로 다시 보내면 (확인서가 맞더라도) 거절한다
	r2 := httptest.NewRequest("POST", returnPath, strings.NewReader(""))
	r2.Header = replay.Header.Clone()
	if w2 := do(g.Handler(), r2); w2.Code != http.StatusForbidden {
		t.Errorf("같은 nonce 다시: %d", w2.Code)
	}
}

func TestLocalPath(t *testing.T) {
	for in, want := range map[string]string{
		"/agent_plt/?x=1": "/agent_plt/?x=1",
		"//evil.example/": "/",
		"https://evil/":   "/",
		"/\\evil":         "/",
		"/_gate/logout":   "/",
		"/auth/return":    "/",
		"":                "/",
	} {
		if got := localPath(in); got != want {
			t.Errorf("%q → %q, 기대 %q", in, got, want)
		}
	}
}

func TestRemovedFromAllowList(t *testing.T) {
	g, priv, _ := newGate(t)
	c := sessionOf(login(t, g, priv, "me@example.com", origin, nil))
	g.Allow = nil
	if v := verify(g, c, "*/*"); v.Code != http.StatusUnauthorized {
		t.Errorf("명단에서 빠진 뒤 %d", v.Code)
	}
}

// 브라우저는 Referrer-Policy: no-referrer 인 화면의 폼 POST 에 Origin: null 을 보낸다 (Fetch 명세).
// 로그인 화면은 같은 출처에 Origin 을 보내는 정책이어야 한다.
func TestReturnPageReferrerPolicyKeepsOrigin(t *testing.T) {
	g := &Gate{Origin: "https://gate.example", Broker: "https://broker.example"}
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/auth/return", nil))
	if p := rec.Header().Get("Referrer-Policy"); p == "no-referrer" || p == "" {
		t.Fatalf("Referrer-Policy = %q, 같은 출처에 Origin 이 가야 함", p)
	}
}
