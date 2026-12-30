package server

// 인증 서버(atalk auth-server)로 로그인: 이 PC 주소로 들어온 사람을 인증 서버로 보내고,
// 서명된 확인서를 받아 검증한 뒤 이 PC 의 명단으로 들여보낸다 (webusers.go). 설정은 remote-server/broker.json.
//
//	/auth/start → <인증 서버>/auth?target=<이 주소>&nonce= → 구글 → /auth/return#확인서 → POST /auth/return

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"atalk/internal/authtoken"
	"atalk/internal/core"
)

const (
	brokerCookie = "atalk_nonce"
	nonceTTL     = 10 * time.Minute
	maxNonces    = 1000
)

// BrokerConfig 는 믿는 인증 서버. Addrs 는 LAN 주소 말고 이 PC 로 들어오는 주소 (예: https://공인IP:44310).
type BrokerConfig struct {
	URL   string   `json:"url"`
	Key   string   `json:"key"`
	Addrs []string `json:"addrs"`
}

type brokerNonce struct {
	aud string
	exp time.Time
}

func (s *Server) brokerFile() string { return filepath.Join(s.remoteDir, "broker.json") }

func (s *Server) brokerConfig() (BrokerConfig, bool) {
	var c BrokerConfig
	if s.remoteDir == "" {
		return c, false
	}
	b, err := os.ReadFile(s.brokerFile())
	if err != nil || json.Unmarshal(b, &c) != nil || c.URL == "" || c.Key == "" {
		return BrokerConfig{}, false
	}
	return c, true
}

// SetBroker 는 인증 서버를 정한다 (URL 이 "" 이면 끔). 이 PC 에서만.
func (s *Server) SetBroker(c BrokerConfig) error {
	if s.remoteDir == "" {
		return &core.Error{Status: 409, Code: "remote_unavailable", Message: "원격 기능을 쓸 수 없음"}
	}
	if c.URL == "" {
		if err := os.Remove(s.brokerFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	var err error
	if c.URL, err = authtoken.Origin(c.URL); err == nil {
		_, err = authtoken.DecodeKey(c.Key)
	}
	for i := range c.Addrs {
		if err == nil {
			c.Addrs[i], err = authtoken.Origin(c.Addrs[i])
		}
	}
	if err != nil {
		return &core.Error{Status: 400, Code: "bad_broker", Message: err.Error()}
	}
	if err := os.MkdirAll(s.remoteDir, 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(s.brokerFile(), b, 0o600)
}

// ownOrigin 은 요청이 온 주소가 이 PC 의 주소일 때만 돌려준다. Host 헤더를 그대로 믿으면 가짜 사이트가 중간에서
// 자기 주소로 된 확인서를 받아 이 PC 에 쓸 수 있으므로, 알고 있는 주소와 비교한다.
func (s *Server) ownOrigin(r *http.Request, c BrokerConfig) string {
	if viaGateway(r) {
		return ""
	}
	o, err := authtoken.Origin("https://" + r.Host)
	if err != nil {
		return ""
	}
	if slices.Contains(c.Addrs, o) {
		return o
	}
	for _, a := range append(LocalAddrs(), "127.0.0.1") {
		if own, err := authtoken.Origin("https://" + net.JoinHostPort(a, fmt.Sprint(s.RemotePort()))); err == nil && own == o {
			return o
		}
	}
	return ""
}

func (s *Server) brokerStart(w http.ResponseWriter, r *http.Request) {
	c, ok := s.brokerConfig()
	aud := ""
	if ok {
		aud = s.ownOrigin(r, c)
	}
	if aud == "" {
		s.loginPage(w, r, "이 주소로는 인증 서버 로그인을 쓸 수 없습니다. 이 PC 에서 접속 주소를 등록하세요.")
		return
	}
	nonce, now := randToken(24), time.Now()
	s.webUsers.mu.Lock()
	if s.webUsers.nonces == nil {
		s.webUsers.nonces = map[string]brokerNonce{}
	}
	for k, n := range s.webUsers.nonces {
		if now.After(n.exp) {
			delete(s.webUsers.nonces, k)
		}
	}
	full := len(s.webUsers.nonces) >= maxNonces
	if !full {
		s.webUsers.nonces[nonce] = brokerNonce{aud, now.Add(nonceTTL)}
	}
	s.webUsers.mu.Unlock()
	if full {
		s.loginPage(w, r, "로그인 요청이 너무 많습니다. 잠시 뒤 다시 시도하세요.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: brokerCookie, Value: nonce, Path: "/auth/return", MaxAge: int(nonceTTL / time.Second), HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, c.URL+"/auth?"+url.Values{"target": {aud}, "nonce": {nonce}}.Encode(), http.StatusSeeOther)
}

// brokerReturn: GET 은 # 뒤의 확인서를 같은 주소로 POST 하는 화면, POST 는 검증.
func (s *Server) brokerReturn(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		pageHeaders(w)
		_, _ = w.Write([]byte(`<!doctype html><html lang="ko"><head><meta charset="utf-8"><title>ATalk 로그인</title></head><body><form method="post" action="/auth/return"><input type="hidden" name="t"></form>` +
			`<noscript>자바스크립트를 켜야 로그인할 수 있습니다.</noscript><script>const t=location.hash.slice(1);history.replaceState(null,"","/auth/return");` +
			`if(t){const f=document.forms[0];f.t.value=t;f.submit()}else location.replace("/login")</script></body></html>`))
		return
	}
	fail := func(msg string) { s.loginPage(w, r, msg) }
	c, ok := s.brokerConfig()
	ck, err := r.Cookie(brokerCookie)
	http.SetCookie(w, &http.Cookie{Name: brokerCookie, Value: "", Path: "/auth/return", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	if r.Method != http.MethodPost || !sameOrigin(r) || !ok || err != nil {
		fail("로그인 요청이 만료됐거나 맞지 않습니다. 다시 시도하세요.")
		return
	}
	s.webUsers.mu.Lock()
	n, known := s.webUsers.nonces[ck.Value]
	delete(s.webUsers.nonces, ck.Value) // 성공하든 실패하든 한 번만
	s.webUsers.mu.Unlock()
	if !known || time.Now().After(n.exp) || s.ownOrigin(r, c) != n.aud {
		fail("로그인 요청이 만료됐거나 맞지 않습니다. 다시 시도하세요.")
		return
	}
	key, err := authtoken.DecodeKey(c.Key)
	if err != nil {
		fail(err.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	cl, err := authtoken.Verify(key, r.PostFormValue("t"), c.URL, n.aud, time.Now())
	if err != nil {
		fail(err.Error())
		return
	}
	if cl.Nonce != ck.Value {
		fail("로그인 요청이 맞지 않습니다. 다시 시도하세요.")
		return
	}
	id, err := normUser(cl.Email)
	if err != nil || strings.HasPrefix(id, ssoPrefix) {
		fail("확인서의 이메일이 올바르지 않습니다.")
		return
	}
	s.webVerified(w, r, id, cl.Sub, nil)
}

func (s *Server) brokerRoutes(h func(string, handler)) {
	view := func() map[string]any {
		c, ok := s.brokerConfig()
		return map[string]any{"configured": ok, "url": c.URL, "key": c.Key, "addrs": c.Addrs}
	}
	h("GET /admin/remote/broker", func(w http.ResponseWriter, r *http.Request) (any, error) { return view(), nil })
	h("PUT /admin/remote/broker", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if isRemoteWeb(r) {
			return nil, &core.Error{Status: 403, Code: "local_only", Message: "이 PC 에서만 바꿀 수 있음"}
		}
		var c BrokerConfig
		if err := readBody(r, &c); err != nil {
			return nil, err
		}
		if err := s.SetBroker(c); err != nil {
			return nil, err
		}
		return view(), nil
	})
}

// GoogleExchange 는 인증 서버(atalk auth-server)가 쓰는 구글 코드 교환: 확인된 (이메일, 고유 번호).
func GoogleExchange(clientID, secret string) func(code, redirectURI, nonce string) (string, string, error) {
	return func(code, redirectURI, nonce string) (string, string, error) {
		const cb = "/auth/callback"
		return googleExchange(GoogleConfig{ClientID: clientID, ClientSecret: secret, Base: strings.TrimSuffix(redirectURI, cb), Callback: cb}, code, nonce)
	}
}

// GoogleAuthURL 은 구글 로그인 화면 주소.
func GoogleAuthURL() string { return googleAuthURL }
