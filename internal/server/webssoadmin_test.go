package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// SSO 어드민: 이 PC 에서만 등록, 같은 아이디로 로그인하면 어드민. 가짜 code 를 받는 SSO·다른 SSO 서버·구글로는 어드민이 아님.
func TestSSOAdmin(t *testing.T) {
	wt := newWebTest(t)
	var lenient atomic.Bool
	fake := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			code := r.URL.Query().Get("code")
			switch {
			case r.URL.Path == "/Account/introspect":
				_ = json.NewEncoder(w).Encode(map[string]string{"loginid": "boss", "active": "true"})
			case code == "good" || lenient.Load():
				_ = json.NewEncoder(w).Encode(map[string]string{"sessionToken": "tok"})
			default:
				w.WriteHeader(400)
			}
		}))
	}
	sso, sso2 := fake(), fake()
	defer sso.Close()
	defer sso2.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	set := func(u string) {
		t.Helper()
		must(wt.srv.SetSSO(SSOConfig{URL: u, Base: wt.base}))
	}
	set(sso.URL)
	lenient.Store(true)
	if err := wt.srv.SetWebAdmin("sso:boss"); err == nil || !strings.Contains(err.Error(), "시험용") {
		t.Fatalf("가짜 code 를 받는 SSO: %v", err)
	}
	lenient.Store(false)

	// 보기 전용 사용자였던 아이디를 어드민으로: 예전 로그인은 끊김
	must(wt.srv.SetWebAdmin("me@example.com"))
	if _, err := wt.srv.SetWebUser("sso:boss", true); err != nil {
		t.Fatal(err)
	}
	old := wt.browser()
	wt.verify(old, "sso:boss", "")
	wt.want(old, "GET", "/view/rooms", "", 200)
	must(wt.srv.SetWebAdmin(" SSO:Boss "))
	wt.want(old, "GET", "/", "", 303) // 로그인 화면으로
	if d, _ := wt.srv.readUsers(); d.Admin != "me@example.com" || d.AdminSSO != "sso:boss" || len(d.Users) != 0 {
		t.Fatalf("구글 어드민은 그대로여야 함: %+v", d)
	}
	if _, err := wt.srv.SetWebUser("sso:boss", true); err == nil {
		t.Fatal("어드민을 일반 사용자로 등록할 수 없음")
	}

	in := wt.browser()
	wt.verify(in, "sso:boss", "")
	wt.want(in, "GET", "/agents", "", 200)
	wt.want(in, "PUT", "/admin/web/admin", `{"email":"sso:evil"}`, 403)
	wt.want(in, "DELETE", "/admin/web/admin/sso:boss", "", 403)
	google := wt.browser()
	wt.verify(google, "me@example.com", "s-me")
	wt.want(google, "GET", "/agents", "", 200)
	for _, c := range [][2]string{{"sso:other", ""}, {"boss", ""}, {"sso:boss", "google-sub"}, {"sso:me@example.com", ""}, {"boss@example.com", "s"}} {
		hc := wt.browser()
		wt.verify(hc, c[0], c[1])
		wt.want(hc, "GET", "/agents", "", 401)
	}

	// 등록 뒤 SSO 가 아무 code 나 받게 바뀌면 새로 들어올 수 없음
	lenient.Store(true)
	if body := wt.verify(wt.browser(), "sso:boss", ""); !strings.Contains(body, "들어올 수 없습니다") {
		t.Fatalf("시험용으로 바뀐 SSO: %.200s", body)
	}
	lenient.Store(false)

	// 다른 SSO 서버로 바꾸면 로그인해 있던 어드민도 막히고, 되돌리면 다시 됨. 끄면 막힘
	set(sso2.URL)
	wt.want(in, "GET", "/agents", "", 401)
	if body := wt.verify(wt.browser(), "sso:boss", ""); !strings.Contains(body, "들어올 수 없습니다") {
		t.Fatalf("다른 SSO 서버: %.200s", body)
	}
	set(sso.URL)
	wt.want(in, "GET", "/agents", "", 200)
	must(wt.srv.SetSSO(SSOConfig{}))
	wt.want(in, "GET", "/agents", "", 401)
	set(sso.URL)

	// 하나만 없애기: 구글 어드민은 그대로
	must(wt.srv.RemoveWebAdmin("sso:boss"))
	wt.want(in, "GET", "/agents", "", 401)
	wt.want(google, "GET", "/agents", "", 200)
	if err := wt.srv.RemoveWebAdmin("sso:boss"); err == nil {
		t.Fatal("없는 어드민")
	}
	// "" 은 둘 다 없앰
	must(wt.srv.SetWebAdmin("sso:boss"))
	wt.verify(in, "sso:boss", "")
	wt.want(in, "GET", "/agents", "", 200)
	must(wt.srv.SetWebAdmin(""))
	wt.want(in, "GET", "/agents", "", 401)
	wt.want(google, "GET", "/agents", "", 401)
}
