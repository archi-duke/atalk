// Package authserver 는 ATalk 인증 서버: 구글로 누구인지 확인해, 서명한 확인서를 들려 각 PC 의 ATalk 으로 돌려보낸다.
// 들어와도 되는지는 그 PC 가 정한다 (여기에는 사용자 명단이 없음).
//
//	GET  /auth?target=&nonce=  어느 ATalk 에 로그인하는지 보여 주고
//	POST /auth/go              → 구글
//	GET  /auth/callback        → target/auth/return#확인서
//	GET  /auth/key             공개키
package authserver

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"atalk/internal/authtoken"
)

const (
	cookie   = "__Host-atalk_auth"
	loginTTL = 10 * time.Minute
	maxLogin = 1000
)

var nonceRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

type login struct {
	target, nonce string // ATalk 에서 온 것
	gnonce        string // 구글에 보낸 것
	started       bool
	exp           time.Time
}

type Server struct {
	Base     string // https://archi-duke.ddns.net
	ClientID string
	Key      ed25519.PrivateKey
	AuthURL  string
	// Exchange 는 구글 인가 코드를 확인된 (이메일, 고유 번호)로 바꾼다.
	Exchange func(code, redirectURI, nonce string) (email, sub string, err error)

	mu     sync.Mutex
	logins map[string]*login // 쿠키 값 → 진행 중인 로그인
}

func (s *Server) RedirectURI() string { return s.Base + "/auth/callback" }

func token() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth", s.start)
	mux.HandleFunc("POST /auth/go", s.toGoogle)
	mux.HandleFunc("GET /auth/callback", s.callback)
	mux.HandleFunc("GET /auth/key", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(authtoken.EncodeKey(s.Key.Public().(ed25519.PublicKey))))
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
		mux.ServeHTTP(w, r)
	})
}

func page(w http.ResponseWriter, code int, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(`<!doctype html><html lang="ko"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>ATalk 로그인</title>` +
		`<style>:root{color-scheme:light dark}body{font:16px/1.5 system-ui,sans-serif;max-width:420px;margin:15vh auto;padding:0 16px}h1{font-size:20px}code{overflow-wrap:anywhere;font-weight:700}button{font:inherit;padding:10px 20px}</style></head><body><h1>` +
		title + `</h1>` + body + `</body></html>`))
}

func (s *Server) start(w http.ResponseWriter, r *http.Request) {
	target, err := authtoken.Origin(r.URL.Query().Get("target"))
	nonce := r.URL.Query().Get("nonce")
	if err != nil || !nonceRe.MatchString(nonce) {
		page(w, 400, "잘못된 로그인 요청", "<p>ATalk 화면에서 다시 시작하세요.</p>")
		return
	}
	id := token()
	now := time.Now()
	s.mu.Lock()
	if s.logins == nil {
		s.logins = map[string]*login{}
	}
	for k, l := range s.logins {
		if now.After(l.exp) {
			delete(s.logins, k)
		}
	}
	full := len(s.logins) >= maxLogin
	if !full {
		s.logins[id] = &login{target: target, nonce: nonce, gnonce: token(), exp: now.Add(loginTTL)}
	}
	s.mu.Unlock()
	if full {
		page(w, 503, "지금은 로그인할 수 없습니다", "<p>잠시 뒤 다시 시도하세요.</p>")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookie, Value: id, Path: "/", MaxAge: int(loginTTL / time.Second), HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	page(w, 200, "ATalk 로그인", `<p>아래 ATalk 에 구글 계정으로 로그인합니다.</p><p><code>`+html.EscapeString(target)+`</code></p>`+
		`<p>내가 열려던 주소가 아니면 이 화면을 닫으세요.</p><form method="post" action="/auth/go"><input type="hidden" name="id" value="`+id+`"><button>Google 로 계속</button></form>`)
}

func (s *Server) toGoogle(w http.ResponseWriter, r *http.Request) {
	ck, err := r.Cookie(cookie)
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err != nil || subtle.ConstantTimeCompare([]byte(ck.Value), []byte(r.PostFormValue("id"))) != 1 {
		page(w, 400, "로그인이 만료됐습니다", "<p>ATalk 화면에서 다시 시작하세요.</p>")
		return
	}
	s.mu.Lock()
	l := s.logins[ck.Value]
	ok := l != nil && time.Now().Before(l.exp)
	gnonce := ""
	if ok {
		l.started, gnonce = true, l.gnonce
	}
	s.mu.Unlock()
	if !ok {
		page(w, 400, "로그인이 만료됐습니다", "<p>ATalk 화면에서 다시 시작하세요.</p>")
		return
	}
	q := url.Values{"client_id": {s.ClientID}, "redirect_uri": {s.RedirectURI()}, "response_type": {"code"}, "scope": {"openid email"},
		"state": {ck.Value}, "nonce": {gnonce}, "prompt": {"select_account"}}
	http.Redirect(w, r, s.AuthURL+"?"+q.Encode(), http.StatusSeeOther)
}

func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	ck, err := r.Cookie(cookie)
	http.SetCookie(w, &http.Cookie{Name: cookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	var l *login
	if err == nil && subtle.ConstantTimeCompare([]byte(ck.Value), []byte(r.URL.Query().Get("state"))) == 1 {
		s.mu.Lock()
		l = s.logins[ck.Value]
		delete(s.logins, ck.Value)
		s.mu.Unlock()
	}
	if l == nil || !l.started || time.Now().After(l.exp) {
		page(w, 400, "로그인이 만료됐습니다", "<p>ATalk 화면에서 다시 시작하세요.</p>")
		return
	}
	email, sub, err := s.Exchange(r.URL.Query().Get("code"), s.RedirectURI(), l.gnonce)
	if err != nil {
		page(w, 400, "구글 로그인에 실패했습니다", "<p>"+html.EscapeString(err.Error())+"</p>")
		return
	}
	tok, err := authtoken.Sign(s.Key, authtoken.Claims{Iss: s.Base, Aud: l.target, Nonce: l.nonce, Sub: sub, Email: email, Exp: time.Now().Add(authtoken.TTL).Unix()})
	if err != nil {
		page(w, 500, "로그인에 실패했습니다", "")
		return
	}
	w.Header().Set("Location", l.target+"/auth/return#"+tok) // # 뒤는 서버 기록에 남지 않음
	w.WriteHeader(http.StatusSeeOther)
}

// LoadKey 는 서명 키를 읽고, 없으면 만든다 (0600).
func LoadKey(dir string) (ed25519.PrivateKey, error) {
	f := filepath.Join(dir, "signing-key.pem")
	b, err := os.ReadFile(f)
	if errors.Is(err, os.ErrNotExist) {
		_, k, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		der, err := x509.MarshalPKCS8PrivateKey(k)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		return k, os.WriteFile(f, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)
	}
	if err != nil {
		return nil, err
	}
	p, _ := pem.Decode(b)
	if p == nil {
		return nil, errors.New("서명 키 파일이 깨짐: " + f)
	}
	k, err := x509.ParsePKCS8PrivateKey(p.Bytes)
	if err != nil {
		return nil, err
	}
	ek, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("Ed25519 서명 키가 아님: " + f)
	}
	return ek, nil
}

// BaseURL 은 인증 서버 주소를 정리한다.
func BaseURL(s string) (string, error) { return authtoken.Origin(strings.TrimSpace(s)) }
