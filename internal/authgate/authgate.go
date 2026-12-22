// Package authgate 는 ATalk 이 아닌 웹 서비스 앞에 인증 서버(atalk auth-server) 로그인을 씌우는 문지기다.
// 게이트웨이(Caddy)의 forward_auth 가 요청마다 /_gate/verify 에 묻고, 로그인 쿠키가 없으면 인증 서버로 보낸다.
//
//	GET  /_gate/verify          (forward_auth) 쿠키가 맞으면 200, 아니면 화면 요청은 /_gate/start 로, 나머지는 401
//	GET  /_gate/start?rd=경로   → <인증 서버>/auth?target=<Origin>&nonce=
//	GET  /auth/return           # 뒤의 확인서를 같은 주소로 POST 하는 화면 (인증 서버가 정한 경로)
//	POST /auth/return           확인서 검증, 허용 명단 확인, 로그인 쿠키 발급 → rd
//	GET  /_gate/logout          로그인 쿠키 지우기
//
// 로그인 쿠키는 "이메일|만료" 를 HMAC 으로 서명한 값이다. 서버에 세션을 두지 않으므로 문지기를 다시 띄워도 유지된다.
package authgate

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"atalk/internal/authtoken"
)

const (
	SessionCookie = "atalk_gate"
	nonceCookie   = "atalk_gate_nonce"
	nonceTTL      = 10 * time.Minute
	maxNonces     = 1000
	returnPath    = "/auth/return"
)

// Gate 의 Origin 은 사람이 들어오는 주소(https://호스트[:포트]), Broker 는 인증 서버 주소, Key 는 그 공개키.
type Gate struct {
	Origin string
	Broker string
	Key    ed25519.PublicKey
	Allow  []string // 들어올 수 있는 이메일 (대소문자 무시)
	Secret []byte   // 로그인 쿠키 서명 키 (32바이트 이상)
	TTL    time.Duration
	Now    func() time.Time

	mu     sync.Mutex
	nonces map[string]pending
}

type pending struct {
	rd  string
	exp time.Time
}

var b64 = base64.RawURLEncoding

func (g *Gate) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *Gate) allowed(email string) bool {
	for _, a := range g.Allow {
		if strings.EqualFold(strings.TrimSpace(a), email) {
			return true
		}
	}
	return false
}

// Session 은 로그인 쿠키 값을 만든다.
func (g *Gate) Session(email string) string {
	p := b64.EncodeToString([]byte(strings.ToLower(email) + "|" + strconv.FormatInt(g.now().Add(g.TTL).Unix(), 10)))
	return p + "." + b64.EncodeToString(g.mac(p))
}

func (g *Gate) mac(p string) []byte {
	m := hmac.New(sha256.New, g.Secret)
	m.Write([]byte("atalk-gate-v1\n" + p))
	return m.Sum(nil)
}

// User 는 로그인 쿠키가 맞고, 만료 전이고, 지금도 허용 명단에 있으면 이메일을 준다.
func (g *Gate) User(r *http.Request) (string, bool) {
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return "", false
	}
	p, s, ok := strings.Cut(c.Value, ".")
	sig, err := b64.DecodeString(s)
	if !ok || err != nil || !hmac.Equal(sig, g.mac(p)) {
		return "", false
	}
	b, err := b64.DecodeString(p)
	if err != nil {
		return "", false
	}
	email, exp, ok := strings.Cut(string(b), "|")
	n, err := strconv.ParseInt(exp, 10, 64)
	if !ok || err != nil || g.now().After(time.Unix(n, 0)) || !g.allowed(email) {
		return "", false
	}
	return email, true
}

func (g *Gate) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_gate/verify", g.verify)
	mux.HandleFunc("GET /_gate/start", g.start)
	mux.HandleFunc("GET "+returnPath, g.returnPage)
	mux.HandleFunc("POST "+returnPath, g.finish)
	mux.HandleFunc("GET /_gate/logout", g.logout)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		// no-referrer 면 브라우저가 /auth/return 폼 POST 에 Origin: null 을 보내 출처 확인이 늘 실패한다.
		// same-origin 은 같은 사이트에만 보내고 다른 곳에는 Referer 를 주지 않는다.
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func (g *Gate) verify(w http.ResponseWriter, r *http.Request) {
	if u, ok := g.User(r); ok {
		w.Header().Set("X-Gate-User", u)
		w.WriteHeader(http.StatusOK)
		return
	}
	// 화면 이동이면 로그인으로 보내고, API·자산 요청은 401 만 (리다이렉트가 fetch 를 엉키게 하지 않게)
	method, uri := r.Header.Get("X-Forwarded-Method"), r.Header.Get("X-Forwarded-Uri")
	if (method == "" || method == http.MethodGet) && strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Redirect(w, r, "/_gate/start?"+url.Values{"rd": {localPath(uri)}}.Encode(), http.StatusFound)
		return
	}
	http.Error(w, "로그인이 필요합니다", http.StatusUnauthorized)
}

// localPath 는 같은 사이트 안의 경로만 받는다 (열린 리다이렉트를 막는다).
func localPath(s string) string {
	if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.ContainsAny(s, "\\\r\n") || strings.HasPrefix(s, "/_gate/") || strings.HasPrefix(s, returnPath) {
		return "/"
	}
	return s
}

func (g *Gate) start(w http.ResponseWriter, r *http.Request) {
	nonce, now := token(), g.now()
	g.mu.Lock()
	if g.nonces == nil {
		g.nonces = map[string]pending{}
	}
	for k, n := range g.nonces {
		if now.After(n.exp) {
			delete(g.nonces, k)
		}
	}
	full := len(g.nonces) >= maxNonces
	if !full {
		g.nonces[nonce] = pending{localPath(r.URL.Query().Get("rd")), now.Add(nonceTTL)}
	}
	g.mu.Unlock()
	if full {
		page(w, http.StatusTooManyRequests, "로그인 요청이 너무 많습니다", "<p>잠시 뒤 다시 시도하세요.</p>")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: nonceCookie, Value: nonce, Path: returnPath, MaxAge: int(nonceTTL / time.Second), HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, g.Broker+"/auth?"+url.Values{"target": {g.Origin}, "nonce": {nonce}}.Encode(), http.StatusSeeOther)
}

func (g *Gate) returnPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<!doctype html><html lang="ko"><head><meta charset="utf-8"><title>로그인</title></head><body><form method="post" action="` + returnPath + `"><input type="hidden" name="t"></form>` +
		`<noscript>자바스크립트를 켜야 로그인할 수 있습니다.</noscript><script>const t=location.hash.slice(1);history.replaceState(null,"","` + returnPath + `");` +
		`if(t){const f=document.forms[0];f.t.value=t;f.submit()}else location.replace("/")</script></body></html>`))
}

func (g *Gate) finish(w http.ResponseWriter, r *http.Request) {
	fail := func(msg string) {
		page(w, http.StatusForbidden, "로그인하지 못했습니다", "<p>"+html.EscapeString(msg)+`</p><p><a href="/_gate/start">다시 로그인</a></p>`)
	}
	ck, err := r.Cookie(nonceCookie)
	http.SetCookie(w, &http.Cookie{Name: nonceCookie, Value: "", Path: returnPath, MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	if err != nil || r.Header.Get("Origin") != g.Origin {
		fail("로그인 요청이 만료됐거나 맞지 않습니다. 다시 시도하세요.")
		return
	}
	g.mu.Lock()
	n, known := g.nonces[ck.Value]
	delete(g.nonces, ck.Value) // 성공하든 실패하든 한 번만
	g.mu.Unlock()
	if !known || g.now().After(n.exp) {
		fail("로그인 요청이 만료됐거나 맞지 않습니다. 다시 시도하세요.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	cl, err := authtoken.Verify(g.Key, r.PostFormValue("t"), g.Broker, g.Origin, g.now())
	if err != nil {
		fail(err.Error())
		return
	}
	if cl.Nonce != ck.Value {
		fail("로그인 요청이 맞지 않습니다. 다시 시도하세요.")
		return
	}
	if !g.allowed(cl.Email) {
		fail(cl.Email + " 계정은 들어올 수 없습니다.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: g.Session(cl.Email), Path: "/", MaxAge: int(g.TTL / time.Second), HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, n.rd, http.StatusSeeOther)
}

func (g *Gate) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	page(w, http.StatusOK, "로그아웃했습니다", `<p><a href="/">다시 들어가기</a></p>`)
}

func token() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return b64.EncodeToString(b)
}

func page(w http.ResponseWriter, code int, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(`<!doctype html><html lang="ko"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` + html.EscapeString(title) + `</title>` +
		`<style>:root{color-scheme:light dark}body{font:16px/1.5 system-ui,sans-serif;max-width:420px;margin:15vh auto;padding:0 16px}h1{font-size:20px}</style></head><body><h1>` +
		html.EscapeString(title) + `</h1>` + body + `</body></html>`))
}
