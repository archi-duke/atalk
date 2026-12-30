package server

// 원격 포트의 웹 화면: 바깥(휴대폰 등)에서 브라우저로 이 PC 의 대화 화면을 쓴다.
// 이 PC 에서 1회용 웹 코드(atalk remote web)를 받아 https://<주소>:<원격포트>/login 에 넣으면
// 로그인 쿠키(HttpOnly·Secure·SameSite=Strict)를 받고, 그 쿠키가 있는 요청은 로컬(127.0.0.1:7420) 화면과 똑같이 처리한다.
// 웹 로그인은 이 PC 주인의 권한이므로 코드는 이 PC 에서만 (로컬 관리 API) 발급한다.
// 에이전트 요청(Authorization: Bearer)은 지금까지처럼 remoteHandler 가 받는다.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"atalk/internal/core"
)

const (
	webCodeTTL    = 10 * time.Minute
	webSessionTTL = 30 * 24 * time.Hour
	webCookie     = "atalk_web"
)

func (s *Server) webSessionsFile() string { return filepath.Join(s.remoteDir, "web_sessions.json") }

// webSession 은 웹 로그인 하나. User 는 구글 이메일, sso:<아이디>, 또는 codeUser.
type webSession struct {
	User string    `json:"user"`
	Sub  string    `json:"sub,omitempty"`
	Exp  time.Time `json:"exp"`
	// Login 은 SSO 로 로그인한 사람의 신원 (메시지에 붙임). 구글·1회용 코드·예전 세션은 없음
	Login *core.Login `json:"login,omitempty"`
}

// loadWebSessions: 로그인 쿠키(의 sha256) → 세션. 누구인지 없던 예전 형식은 버린다 (다시 로그인). r.mu 를 잡고 부른다.
func (s *Server) loadWebSessions() {
	if s.remote.web != nil {
		return
	}
	s.remote.web = map[string]webSession{}
	if b, err := os.ReadFile(s.webSessionsFile()); err == nil {
		m := map[string]webSession{}
		if json.Unmarshal(b, &m) == nil && m != nil {
			s.remote.web = m
		}
	}
}

func (s *Server) saveWebSessions() {
	now := time.Now()
	for k, t := range s.remote.web {
		if now.After(t.Exp) {
			delete(s.remote.web, k)
		}
	}
	if err := os.MkdirAll(s.remoteDir, 0o700); err != nil {
		return
	}
	b, _ := json.MarshalIndent(s.remote.web, "", "  ")
	_ = os.WriteFile(s.webSessionsFile(), b, 0o600)
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// NewWebCode 는 웹 로그인 코드를 만든다 (한 번만, 10분).
func (s *Server) NewWebCode() (string, time.Time, error) {
	b := make([]byte, 10)
	if _, err := rand.Read(b); err != nil {
		return "", time.Time{}, err
	}
	code := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	exp := time.Now().Add(webCodeTTL)
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	if s.remote.webCodes == nil {
		s.remote.webCodes = map[string]time.Time{}
	}
	for k, t := range s.remote.webCodes {
		if time.Now().After(t) {
			delete(s.remote.webCodes, k)
		}
	}
	s.remote.webCodes[code] = exp
	return code, exp, nil
}

// webLoginWith 는 코드가 맞으면 지우고 새 로그인 토큰을 돌려준다. 틀린 시도는 참여 코드와 같은 제한을 받는다.
func (s *Server) webLoginWith(code string) (string, error) {
	code = strings.ToUpper(strings.Join(strings.Fields(code), ""))
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	now := time.Now()
	recent := s.remote.fails[:0]
	for _, t := range s.remote.fails {
		if now.Sub(t) < pairCodeTTL {
			recent = append(recent, t)
		}
	}
	s.remote.fails = recent
	if len(recent) >= pairMaxFails {
		return "", &core.Error{Status: 429, Code: "too_many_attempts", Message: "코드를 너무 많이 틀림. 잠시 뒤 다시 시도하세요"}
	}
	for k, exp := range s.remote.webCodes {
		if subtle.ConstantTimeCompare([]byte(k), []byte(code)) == 1 {
			delete(s.remote.webCodes, k)
			if now.After(exp) {
				break
			}
			b := make([]byte, 32)
			if _, err := rand.Read(b); err != nil {
				return "", err
			}
			tok := base64.RawURLEncoding.EncodeToString(b)
			s.loadWebSessions()
			s.remote.web[hashToken(tok)] = webSession{User: codeUser, Exp: now.Add(webSessionTTL)}
			s.saveWebSessions()
			return tok, nil
		}
	}
	s.remote.fails = append(s.remote.fails, now)
	return "", &core.Error{Status: 403, Code: "bad_code", Message: "코드가 틀렸거나 만료됨 (이 PC 에서 atalk remote web 으로 새로 받으세요)"}
}

func (s *Server) webSession(tok string) (webSession, bool) {
	if tok == "" {
		return webSession{}, false
	}
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	s.loadWebSessions()
	ses, ok := s.remote.web[hashToken(tok)]
	return ses, ok && ses.User != "" && time.Now().Before(ses.Exp)
}

func (s *Server) dropWebSession(tok string) {
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	s.loadWebSessions()
	delete(s.remote.web, hashToken(tok))
	s.saveWebSessions()
}

// ClearWebSessions 는 모든 웹 로그인을 끊는다. 끊은 개수를 돌려준다.
func (s *Server) ClearWebSessions() int {
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	s.loadWebSessions()
	n := len(s.remote.web)
	s.remote.web = map[string]webSession{}
	s.saveWebSessions()
	return n
}

// sameOrigin: 쓰기 요청이 이 화면에서 온 것인지 (다른 사이트가 쿠키를 실어 보내는 것을 막음).
func sameOrigin(r *http.Request) bool {
	if sf := r.Header.Get("Sec-Fetch-Site"); sf != "" && sf != "same-origin" && sf != "none" {
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	if o == "null" { // 출처를 숨기는 브라우저 설정·페이지 (Referrer-Policy no-referrer 등): Sec-Fetch-Site 로만 판단
		return r.Header.Get("Sec-Fetch-Site") == "same-origin"
	}
	u, err := url.Parse(o)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

// webPrefix: 게이트웨이(리버스 프록시, 예: Caddy handle_path /atalk/*)가 경로 앞부분을 떼고 넘기면서
// X-Forwarded-Prefix 로 알려 준 앞부분 (예: "/atalk"). 없거나 형식이 이상하면 "" (ATalk 이 "/" 에 있음).
// 이 값은 화면 안의 주소·이동·쿠키 경로를 만드는 데만 쓴다 (권한과는 상관없음).
func webPrefix(r *http.Request) string {
	p := strings.TrimRight(r.Header.Get("X-Forwarded-Prefix"), "/")
	if p == "" || !prefixRe.MatchString(p) {
		return ""
	}
	return p
}

var prefixRe = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)+$`)

// webCookiePath: 로그인 쿠키를 ATalk 경로에만 보내게 한다 (게이트웨이 뒤의 다른 앱에는 안 감).
func webCookiePath(r *http.Request) string {
	if p := webPrefix(r); p != "" {
		return p
	}
	return "/"
}

// webWho 는 이 브라우저가 어드민인지, 보기 전용 사용자인지 (둘 다 아니면 false, nil).
func (s *Server) webWho(r *http.Request) (bool, *WebUser) {
	ck, err := r.Cookie(webCookie)
	if err != nil {
		return false, nil
	}
	ses, ok := s.webSession(ck.Value)
	if !ok {
		return false, nil
	}
	return s.webIdentity(ses)
}

// webOrAgent 는 원격 포트의 맨 앞 라우터: 에이전트 토큰 요청은 api 로, 로그인한 브라우저는 로컬 화면 라우터로.
func (s *Server) webOrAgent(api http.Handler) http.Handler {
	inner := s.routes()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			api.ServeHTTP(w, r)
			return
		}
		if s.isGoogleCallback(r.URL.Path) { // 기본 /auth/google/callback 또는 설정한 경로 (구글 콘솔의 리디렉션 URI 와 맞춤)
			s.googleCallback(w, r)
			return
		}
		switch r.URL.Path {
		case "/login":
			s.webLogin(w, r)
			return
		case "/auth/google":
			s.googleStart(w, r)
			return
		case "/auth/start":
			s.brokerStart(w, r)
			return
		case "/auth/return":
			s.brokerReturn(w, r)
			return
		case "/auth/request":
			s.webRequest(w, r)
			return
		case "/auth/sso":
			s.ssoStart(w, r)
			return
		case ssoCallback:
			s.ssoCallbackHandler(w, r)
			return
		case "/logout":
			if r.Method == http.MethodPost && sameOrigin(r) {
				if ck, err := r.Cookie(webCookie); err == nil {
					s.dropWebSession(ck.Value)
				}
				http.SetCookie(w, &http.Cookie{Name: webCookie, Value: "", Path: webCookiePath(r), MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
				http.Redirect(w, r, webPrefix(r)+"/login", http.StatusSeeOther)
				return
			}
		}
		admin, member := s.webWho(r)
		if member != nil {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				writeErr(w, &core.Error{Status: 403, Code: "view_only", Message: "보기 전용 사용자는 바꿀 수 없음"})
				return
			}
			s.memberRoutes(member).ServeHTTP(w, r)
			return
		}
		if admin {
			if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
				writeErr(w, &core.Error{Status: 403, Code: "forbidden_origin", Message: "다른 출처에서 온 쓰기 요청은 받지 않음"})
				return
			}
			ctx := context.WithValue(r.Context(), remoteWebKey{}, true)
			if l := s.webLoginID(r); l != nil {
				ctx = context.WithValue(ctx, loginKey{}, l)
			}
			inner.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/" {
			if c, ok := s.brokerConfig(); ok && s.ownOrigin(r, c) != "" {
				http.Redirect(w, r, "/auth/start", http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, webPrefix(r)+"/login", http.StatusSeeOther)
			return
		}
		api.ServeHTTP(w, r)
	})
}

func (s *Server) webLogin(w http.ResponseWriter, r *http.Request) {
	msg := ""
	if r.Method == http.MethodPost {
		if !sameOrigin(r) {
			msg = "다른 출처에서 온 요청은 받지 않습니다."
		} else if tok, err := s.webLoginWith(r.PostFormValue("code")); err != nil {
			msg = err.Error()
			if e, ok := err.(*core.Error); ok {
				msg = e.Message
			}
		} else {
			http.SetCookie(w, &http.Cookie{Name: webCookie, Value: tok, Path: webCookiePath(r), MaxAge: int(webSessionTTL / time.Second), HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, webPrefix(r)+"/", http.StatusSeeOther)
			return
		}
	} else if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, &core.Error{Status: 405, Code: "method_not_allowed", Message: "GET 또는 POST"})
		return
	}
	s.loginPage(w, r, msg)
}

// loginPage 는 로그인 화면 (구글 로그인이 설정돼 있으면 구글 버튼이 먼저, 코드 로그인은 접어 둠).
func (s *Server) loginPage(w http.ResponseWriter, r *http.Request, msg string) {
	code := ""
	if r.URL.Path == "/login" { // 구글·SSO 콜백의 ?code= 는 1회용 로그인 코드가 아님
		code = r.URL.Query().Get("code")
	}
	googleBtn, codeOpen := "", " open"
	if c, ok := s.brokerConfig(); ok && s.ownOrigin(r, c) != "" {
		googleBtn += `<a class="gbtn" href="/auth/start">Google 계정으로 로그인</a>`
	}
	if c, ok := s.ssoFor(r); ok {
		googleBtn += `<a class="gbtn" href="` + webPrefix(r) + `/auth/sso">` + html.EscapeString(c.Label()) + `로 로그인</a>`
	}
	if _, ok := s.googleConfig(); ok && !strings.Contains(googleBtn, "/auth/start") {
		googleBtn += `<a class="gbtn" href="` + webPrefix(r) + `/auth/google">Google 계정으로 로그인</a>`
	}
	if googleBtn != "" {
		googleBtn += `<p class="hint">이 PC 에 등록된 사용자만 들어올 수 있습니다. 등록되지 않았으면 로그인한 뒤 접속을 신청할 수 있습니다.</p>`
		if code == "" {
			codeOpen = ""
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Frame-Options", "DENY")
	page := strings.NewReplacer("{{MSG}}", html.EscapeString(msg), "{{CODE}}", html.EscapeString(code), "{{PC}}", html.EscapeString(s.Core.Machine().Name), "{{GOOGLE}}", googleBtn, "{{OPEN}}", codeOpen, "{{BASE}}", webPrefix(r)).Replace(webLoginPage)
	_, _ = w.Write([]byte(page))
}

const webLoginPage = `<!doctype html>
<html lang="ko"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>ATalk 로그인</title>
<style>
:root{--bg:#f6f7f9;--fg:#1c1f24;--card:#fff;--line:#d9dde3;--acc:#2f6fed;--err:#c62828}
@media (prefers-color-scheme:dark){:root{--bg:#15171a;--fg:#e8eaed;--card:#1f2226;--line:#33373d;--acc:#6c9cff;--err:#ff8a80}}
body{margin:0;background:var(--bg);color:var(--fg);font:16px/1.5 system-ui,sans-serif;display:flex;min-height:100vh;align-items:center;justify-content:center}
form{background:var(--card);border:1px solid var(--line);border-radius:12px;padding:24px;width:min(360px,calc(100vw - 32px));box-sizing:border-box}
h1{font-size:20px;margin:0 0 4px}p{margin:0 0 16px;opacity:.8;font-size:14px}
input{width:100%;box-sizing:border-box;padding:10px;font:inherit;letter-spacing:2px;text-transform:uppercase;border:1px solid var(--line);border-radius:8px;background:transparent;color:inherit}
button{margin-top:12px;width:100%;padding:10px;font:inherit;border:0;border-radius:8px;background:var(--acc);color:#fff;cursor:pointer}
.err{color:var(--err);font-size:14px;margin-top:10px}
.gbtn{display:block;text-align:center;padding:10px;border-radius:8px;background:var(--acc);color:#fff;text-decoration:none;font-weight:600;margin-bottom:8px}
.hint{margin:8px 0 12px;font-size:13px}
details{margin-top:8px}summary{cursor:pointer;font-size:14px;opacity:.8}
</style></head><body>
<form method="post" action="{{BASE}}/login">
<h1>ATalk — {{PC}}</h1>
{{GOOGLE}}
<details{{OPEN}}><summary>1회용 코드로 로그인</summary>
<p>이 PC 에서 <code>atalk remote web</code> 으로 받은 코드를 넣으세요 (한 번만, 10분).</p>
<input name="code" value="{{CODE}}" autocomplete="one-time-code">
<button type="submit">로그인</button>
</details>
<div class="err">{{MSG}}</div>
</form></body></html>`

type remoteWebKey struct{}

type loginKey struct{}

// webLoginID 는 이 브라우저가 SSO 로 로그인했을 때의 신원. 그 뒤 SSO 서버 설정이 바뀌었으면 없는 것으로 본다.
func (s *Server) webLoginID(r *http.Request) *core.Login {
	ck, err := r.Cookie(webCookie)
	if err != nil {
		return nil
	}
	ses, ok := s.webSession(ck.Value)
	if !ok || ses.Login == nil {
		return nil
	}
	if c, ok := s.ssoConfig(); !ok || c.URL != ses.Login.Issuer {
		return nil
	}
	return ses.Login
}

// pageLogin 은 원격 웹 화면에 보일 로그인 정보 (이 PC 의 화면이면 nil).
func (s *Server) pageLogin(r *http.Request) map[string]any {
	if !isRemoteWeb(r) {
		return nil
	}
	ck, err := r.Cookie(webCookie)
	if err != nil {
		return nil
	}
	ses, ok := s.webSession(ck.Value)
	if !ok {
		return nil
	}
	user, by := ses.User, "google"
	if ses.User == codeUser {
		user, by = "", "code"
	} else if id, ok := strings.CutPrefix(ses.User, ssoPrefix); ok {
		user, by = id, "sso"
	}
	c, sso := s.ssoFor(r)
	out := map[string]any{"user": user, "by": by, "named": s.webLoginID(r) != nil} // named: 쓴 메시지에 SSO 아이디가 붙는지
	if sso {
		out["sso"] = c.Label()
	}
	return out
}

// loginOf 는 이 요청을 보낸 사람의 SSO 신원. 로그인한 원격 웹 화면이 아니면(로컬 화면·CLI·에이전트 토큰) nil.
func loginOf(r *http.Request) *core.Login {
	l, _ := r.Context().Value(loginKey{}).(*core.Login)
	return l
}

// isRemoteWeb: 원격 포트로 로그인한 브라우저의 요청인지.
func isRemoteWeb(r *http.Request) bool {
	v, _ := r.Context().Value(remoteWebKey{}).(bool)
	return v
}
