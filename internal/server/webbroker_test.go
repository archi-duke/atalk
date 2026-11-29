package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"atalk/internal/authserver"
	"atalk/internal/authtoken"
)

// 전체 흐름: ATalk → 인증 서버 → 구글(가짜) → 확인서 → ATalk. 그리고 확인서의 값이 하나라도 다르면 거절.
func TestBrokerLogin(t *testing.T) {
	wt := newWebTest(t)
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	_, otherKey, _ := ed25519.GenerateKey(rand.Reader)
	email := "boss@example.com"
	as := &authserver.Server{ClientID: "cid", Key: key, AuthURL: "https://google.invalid/auth", Exchange: func(code, redirect, nonce string) (string, string, error) {
		if code != "good" || nonce == "" {
			return "", "", errors.New("bad code")
		}
		return email, "s-" + email, nil
	}}
	ts := httptest.NewTLSServer(as.Handler())
	defer ts.Close()
	as.Base = ts.URL

	set := func(addrs ...string) {
		t.Helper()
		if err := wt.srv.SetBroker(BrokerConfig{URL: ts.URL, Key: authtoken.EncodeKey(pub), Addrs: addrs}); err != nil {
			t.Fatal(err)
		}
	}
	if err := wt.srv.SetBroker(BrokerConfig{URL: "http://x", Key: authtoken.EncodeKey(pub)}); err == nil {
		t.Fatal("https 가 아닌 인증 서버는 거절")
	}
	if err := wt.srv.SetBroker(BrokerConfig{URL: ts.URL, Key: "x"}); err == nil {
		t.Fatal("이상한 공개키는 거절")
	}
	set()
	if err := wt.srv.SetWebAdmin(email); err != nil {
		t.Fatal(err)
	}

	abs := func(hc *http.Client, method, u string, form url.Values) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest(method, u, strings.NewReader(form.Encode()))
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}
	// start: 로그인 안 된 "/" 는 인증 서버로 간다. 이 브라우저에 묶인 1회용 값을 돌려준다
	start := func(hc *http.Client) (string, url.Values) {
		t.Helper()
		resp, _ := abs(hc, "GET", wt.base+"/", nil)
		if !strings.HasSuffix(resp.Header.Get("Location"), "/auth/start") {
			t.Fatalf("/ → %s", resp.Header.Get("Location"))
		}
		resp, _ = abs(hc, "GET", wt.base+"/auth/start", nil)
		loc, _ := url.Parse(resp.Header.Get("Location"))
		if !strings.HasPrefix(loc.String(), ts.URL+"/auth?") || loc.Query().Get("target") != wt.base {
			t.Fatalf("인증 서버로: %s", loc)
		}
		return loc.String(), loc.Query()
	}
	post := func(hc *http.Client, tok string) string {
		t.Helper()
		_, body := abs(hc, "POST", wt.base+"/auth/return", url.Values{"t": {tok}})
		return body
	}
	full := func(hc *http.Client) string {
		t.Helper()
		u, _ := start(hc)
		_, body := abs(hc, "GET", u, nil)
		m := regexp.MustCompile(`name="id" value="([^"]+)"`).FindStringSubmatch(body)
		if m == nil || !strings.Contains(body, wt.base) {
			t.Fatalf("확인 화면에 주소가 보여야 함: %s", body)
		}
		resp, _ := abs(hc, "POST", ts.URL+"/auth/go", url.Values{"id": {m[1]}})
		g, _ := url.Parse(resp.Header.Get("Location"))
		if g.Host != "google.invalid" || g.Query().Get("redirect_uri") != ts.URL+"/auth/callback" {
			t.Fatalf("구글로: %s", g)
		}
		resp, _ = abs(hc, "GET", ts.URL+"/auth/callback?code=good&state="+url.QueryEscape(g.Query().Get("state")), nil)
		base, tok, ok := strings.Cut(resp.Header.Get("Location"), "#")
		if !ok || base != wt.base+"/auth/return" {
			t.Fatalf("돌아오는 주소: %s", resp.Header.Get("Location"))
		}
		return tok
	}
	ok := func(body string) bool { return strings.Contains(body, "location.replace") }

	admin := wt.browser()
	tok := full(admin)
	if !ok(post(admin, tok)) {
		t.Fatal("어드민 로그인")
	}
	wt.want(admin, "GET", "/agents", "", 200)
	wt.want(admin, "PUT", "/admin/remote/broker", `{"url":""}`, 403)
	if ok(post(admin, tok)) {
		t.Fatal("확인서는 한 번만")
	}
	// 다른 브라우저(1회용 값 쿠키 없음)에 심은 확인서는 거절
	victim := wt.browser()
	if ok(post(victim, full(wt.browser()))) {
		t.Fatal("남의 확인서")
	}
	// 등록되지 않은 사람은 신청 화면
	email = "kim@example.com"
	kim := wt.browser()
	if body := post(kim, full(kim)); !strings.Contains(body, "접속 신청") {
		t.Fatalf("미등록: %.200s", body)
	}
	email = "boss@example.com"

	// 값이 하나라도 다르면 거절
	for name, f := range map[string]func(*authtoken.Claims, *ed25519.PrivateKey){
		"good":    func(*authtoken.Claims, *ed25519.PrivateKey) {},
		"key":     func(_ *authtoken.Claims, k *ed25519.PrivateKey) { *k = otherKey },
		"iss":     func(c *authtoken.Claims, _ *ed25519.PrivateKey) { c.Iss = "https://evil.example" },
		"aud":     func(c *authtoken.Claims, _ *ed25519.PrivateKey) { c.Aud = "https://evil.example" },
		"nonce":   func(c *authtoken.Claims, _ *ed25519.PrivateKey) { c.Nonce = "other-nonce-value-1234" },
		"expired": func(c *authtoken.Claims, _ *ed25519.PrivateKey) { c.Exp = time.Now().Add(-2 * time.Minute).Unix() },
		"future":  func(c *authtoken.Claims, _ *ed25519.PrivateKey) { c.Exp = time.Now().Add(time.Hour).Unix() },
		"sub":     func(c *authtoken.Claims, _ *ed25519.PrivateKey) { c.Sub = "" },
		"sso":     func(c *authtoken.Claims, _ *ed25519.PrivateKey) { c.Email = "sso:boss" },
	} {
		hc := wt.browser()
		_, q := start(hc)
		c := authtoken.Claims{Iss: ts.URL, Aud: wt.base, Nonce: q.Get("nonce"), Sub: "s-" + email, Email: email, Exp: time.Now().Add(time.Minute).Unix()}
		k := key
		f(&c, &k)
		tok, _ := authtoken.Sign(k, c)
		body := post(hc, tok)
		if ok(body) != (name == "good") || strings.Contains(body, "접속 신청") {
			t.Fatalf("%s: 로그인 결과가 다름", name)
		}
		if _, err := authtoken.Verify(pub, tok, ts.URL, wt.base, time.Now()); name == "sub" && err == nil {
			t.Fatal("고유 번호 없는 확인서")
		}
		// 쿠키를 되살려도 같은 확인서를 다시 쓸 수 없음
		u, _ := url.Parse(wt.base + "/auth/return")
		hc.Jar.SetCookies(u, []*http.Cookie{{Name: brokerCookie, Value: q.Get("nonce"), Path: "/auth/return", Secure: true}})
		if ok(post(hc, tok)) {
			t.Fatalf("%s: 1회용 값을 다시 씀", name)
		}
	}

	// 다른 사이트에서 보낸 POST 는 거절
	hc := wt.browser()
	tok = full(hc)
	req, _ := http.NewRequest("POST", wt.base+"/auth/return", strings.NewReader(url.Values{"t": {tok}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if ok(string(b)) {
		t.Fatal("다른 출처의 POST")
	}

	// 중간자가 자기 주소로 이 PC 에 접속(Host 위조)하거나 게이트웨이를 거치면 시작하지 않음. 등록한 주소는 됨
	for _, h := range []string{"Host", "X-Forwarded-For"} {
		req, _ := http.NewRequest("GET", wt.base+"/auth/start", nil)
		if h == "Host" {
			req.Host = "evil.example"
		} else {
			req.Header.Set(h, "1.2.3.4")
		}
		resp, err := wt.browser().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.Header.Get("Location") != "" {
			t.Fatalf("%s: 시작하면 안 됨: %s", h, resp.Header.Get("Location"))
		}
	}
	set("https://203.0.113.5:44310")
	req, _ = http.NewRequest("GET", wt.base+"/auth/start", nil)
	req.Host = "203.0.113.5:44310"
	if resp, err = wt.browser().Do(req); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !strings.Contains(resp.Header.Get("Location"), url.QueryEscape("https://203.0.113.5:44310")) {
		t.Fatalf("등록한 주소: %s", resp.Header.Get("Location"))
	}

	// 인증 서버가 꺼져 있어도 /login 의 1회용 코드는 남는다
	if body := wt.want(wt.browser(), "GET", "/login", "", 200); !strings.Contains(body, "1회용 코드") || !strings.Contains(body, "/auth/start") {
		t.Fatal("로그인 화면")
	}
}

// 인증 서버: 이상한 target·nonce 는 거절, 확인 화면을 거치지 않거나 state 가 다르면 구글 결과를 받지 않음.
func TestAuthServerRejects(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	as := &authserver.Server{Base: "https://a.example", Key: key, AuthURL: "https://google.invalid/auth",
		Exchange: func(string, string, string) (string, string, error) { return "x@example.com", "s", nil }}
	ts := httptest.NewTLSServer(as.Handler())
	defer ts.Close()
	newC := func() *http.Client {
		c := *ts.Client()
		c.Jar, _ = cookiejar.New(nil)
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return &c
	}
	get := func(c *http.Client, p string) int {
		t.Helper()
		r, err := c.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	n := "&nonce=abcdefghijklmnop1234"
	for _, target := range []string{"", "http://1.2.3.4", "javascript:alert(1)", "https://u:p@h", "https://h/path", "https://h?x=1", "https://h#f", "//h", "https://", "https://h\\@evil"} {
		if c := get(newC(), "/auth?target="+url.QueryEscape(target)+n); c != 400 {
			t.Errorf("target %q: %d", target, c)
		}
	}
	for _, bad := range []string{"", "short", "bad%20nonce%20value%20here"} {
		if c := get(newC(), "/auth?target=https://h&nonce="+bad); c != 400 {
			t.Errorf("nonce %q: %d", bad, c)
		}
	}
	c := newC()
	get(c, "/auth?target=https://h"+n)
	u, _ := url.Parse(ts.URL)
	id := c.Jar.Cookies(u)[0].Value
	if code := get(c, "/auth/callback?code=x&state="+id); code != 400 {
		t.Fatalf("확인 화면을 건너뜀: %d", code)
	}
	c = newC()
	get(c, "/auth?target=https://h"+n)
	if r, err := c.PostForm(ts.URL+"/auth/go", url.Values{"id": {"wrong"}}); err != nil || r.StatusCode != 400 {
		t.Fatal("다른 id 로 시작")
	}
	if r, err := c.PostForm(ts.URL+"/auth/go", url.Values{"id": {c.Jar.Cookies(u)[0].Value}}); err != nil || r.StatusCode != 303 {
		t.Fatal("정상 시작")
	}
	if code := get(c, "/auth/callback?code=x&state=wrong"); code != 400 {
		t.Fatalf("state 불일치: %d", code)
	}
}
