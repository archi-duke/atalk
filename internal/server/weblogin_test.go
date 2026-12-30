package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"atalk/internal/core"
)

// 메시지의 로그인 신원: SSO 로 로그인한 웹 화면에서 쓴 사람 메시지에만, SSO 가 준 아이디 글자 그대로 붙는다.
func TestMessageLogin(t *testing.T) {
	wt := newWebTest(t)
	var lenient atomic.Bool
	sso := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/Account/introspect":
			_ = json.NewEncoder(w).Encode(map[string]string{"loginid": "Duke.Kimm", "active": "true"})
		case r.URL.Query().Get("code") == "good" || lenient.Load():
			_ = json.NewEncoder(w).Encode(map[string]string{"sessionToken": "tok"})
		default:
			w.WriteHeader(400)
		}
	}))
	defer sso.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(wt.srv.SetSSO(SSOConfig{URL: sso.URL, Base: wt.base}))
	must(wt.srv.SetWebAdmin("sso:duke.kimm"))
	must(wt.srv.SetWebAdmin("me@example.com"))

	c := wt.srv.Core
	name := "마스터"
	ra, err := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: "s1", Name: &name})
	must(err)
	me := ra.Agent.ID
	_, err = c.CreateRoom(me, "r", "방", 0)
	must(err)
	last := func() core.Message {
		t.Helper()
		u, err := c.ReadMessages("r", 0, 1000)
		must(err)
		return u[len(u)-1]
	}

	ssoLogin := func(hc *http.Client) string {
		t.Helper()
		req, _ := http.NewRequest("GET", wt.base+"/auth/sso", nil)
		resp, err := hc.Do(req)
		must(err)
		resp.Body.Close()
		loc, _ := url.Parse(resp.Header.Get("Location"))
		back, _ := url.Parse(loc.Query().Get("client"))
		_, body := wt.do(hc, "GET", ssoCallback+"?state="+url.QueryEscape(back.Query().Get("state"))+"&auth=1&code=good", "")
		return body
	}
	hc := wt.browser()
	before := time.Now().Add(-time.Second)
	if body := ssoLogin(hc); !strings.Contains(body, "location.replace") {
		t.Fatalf("SSO 로그인: %.200s", body)
	}
	check := func(what, body string) {
		t.Helper()
		m := last()
		if m.Body != body || m.Human == "" || m.Login == nil || m.Login.By != "sso" || m.Login.ID != "Duke.Kimm" || m.Login.Issuer != sso.URL {
			t.Fatalf("%s: %+v login %+v", what, m, m.Login)
		}
		if at, err := time.Parse(time.RFC3339Nano, m.Login.At); err != nil || at.Before(before) || at.After(time.Now()) {
			t.Fatalf("%s: 로그인 시각 %q", what, m.Login.At)
		}
	}
	fake := `"login":{"by":"sso","id":"boss","issuer":"x","at":"y"}`
	say := func(hc *http.Client, text string) {
		t.Helper()
		wt.want(hc, "POST", "/rooms/r/say", `{"agent":"`+me+`","text":"`+text+`",`+fake+`}`, 200)
	}

	// 말(받는 대상 있음·없음), 사람 메시지로 올리기, 카드 답. 본문에 넣은 login 은 무시
	say(hc, "하나")
	check("say", "하나")
	wt.want(hc, "POST", "/rooms/r/say", `{"agent":"`+me+`","text":"둘","to":["`+me+`"]}`, 200)
	check("say to", "둘")
	wt.want(hc, "POST", "/rooms/r/messages", `{"agent":"`+me+`","body":"셋","human":true,`+fake+`}`, 200)
	check("messages", "셋")
	must(c.Ask(me, "할까요?", []string{"예", "아니오"}))
	wt.want(hc, "POST", "/agents/"+me+"/approval", `{"allow":true,"answer":"예"}`, 200)
	check("카드 답", "답: 예")

	// 받는 쪽 API(unread)의 JSON 에도 나옴
	u, err := c.Unread(me, false)
	must(err)
	if b, _ := json.Marshal(u); !strings.Contains(string(b), `"login":{"by":"sso","id":"Duke.Kimm"`) {
		t.Fatalf("unread: %s", b)
	}

	none := func(what string) {
		t.Helper()
		if m := last(); m.Login != nil {
			t.Fatalf("%s 에 login 이 붙음: %+v", what, m)
		}
	}
	// 에이전트의 글, 로컬에서 부른 말, 구글 로그인, 1회용 코드 로그인에는 없음
	wt.want(hc, "POST", "/rooms/r/messages", `{"agent":"`+me+`","body":"에이전트"}`, 200)
	none("에이전트 글")
	for path, body := range map[string]string{"say": `"text":"로컬"`, "messages": `"body":"로컬","human":true`} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "http://127.0.0.1/rooms/r/"+path, strings.NewReader(`{"agent":"`+me+`",`+body+`,`+fake+`}`))
		wt.srv.routes().ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("로컬 %s: %d %s", path, rec.Code, rec.Body)
		}
		none("로컬 " + path)
	}
	google := wt.browser()
	wt.verify(google, "me@example.com", "s-me")
	say(google, "구글")
	none("구글 로그인")
	code, _, err := wt.srv.NewWebCode()
	must(err)
	tok, err := wt.srv.webLoginWith(code)
	must(err)
	byCode := wt.browser()
	base, _ := url.Parse(wt.base)
	byCode.Jar.SetCookies(base, []*http.Cookie{{Name: webCookie, Value: tok, Path: "/", Secure: true}})
	say(byCode, "코드")
	none("1회용 코드")

	// 화면에 넘기는 로그인 정보: 누구로 들어왔는지, SSO 로 다시 로그인할 수 있는지. 이 PC 의 화면에는 없음
	for want, b := range map[string]*http.Client{
		`{"by":"sso","named":true,"sso":"사내 SSO","user":"duke.kimm"}`:           hc,
		`{"by":"google","named":false,"sso":"사내 SSO","user":"me@example.com"}`: google,
		`{"by":"code","named":false,"sso":"사내 SSO","user":""}`:                 byCode,
	} {
		if page := wt.want(b, "GET", "/", "", 200); !strings.Contains(page, "window.ATALK_LOGIN="+want+";") {
			t.Fatalf("화면의 로그인 정보가 없음: %s", want)
		}
	}
	local := httptest.NewRecorder()
	wt.srv.routes().ServeHTTP(local, httptest.NewRequest("GET", "http://127.0.0.1/", nil))
	if strings.Contains(local.Body.String(), "window.ATALK_LOGIN=") {
		t.Fatal("이 PC 의 화면에는 로그인 정보가 없어야 함")
	}
	// 구글로 들어온 브라우저에서 로그아웃 없이 SSO 로 다시 로그인하면 SSO 로 바뀜
	if body := ssoLogin(google); !strings.Contains(body, "location.replace") {
		t.Fatalf("구글 → SSO: %.200s", body)
	}
	say(google, "바꿈")
	check("구글에서 SSO 로", "바꿈")
	// 어드민 로그아웃
	wt.want(google, "POST", "/logout", "", 303)
	wt.want(google, "GET", "/agents", "", 401)

	// 데몬을 다시 띄워도(세션 파일에서 읽음) 그대로
	wt.srv.remote.mu.Lock()
	wt.srv.remote.web = nil
	wt.srv.remote.mu.Unlock()
	say(hc, "다시")
	check("세션 파일", "다시")

	// SSO 주소가 바뀌면 예전 주소로 확인한 신원은 붙이지 않음
	r := httptest.NewRequest("GET", wt.base+"/", nil)
	for _, ck := range hc.Jar.Cookies(base) {
		r.AddCookie(ck)
	}
	if wt.srv.webLoginID(r) == nil {
		t.Fatal("지금 SSO 의 신원")
	}
	must(wt.srv.SetSSO(SSOConfig{URL: "http://127.0.0.1:1", Base: wt.base}))
	if l := wt.srv.webLoginID(r); l != nil {
		t.Fatalf("다른 SSO 로 바뀐 뒤: %+v", l)
	}
	must(wt.srv.SetSSO(SSOConfig{URL: sso.URL, Base: wt.base}))

	// 가짜 code 를 받는 SSO: 일반 사용자는 들어와도 신원이 없음
	must(wt.srv.RemoveWebAdmin("sso:duke.kimm"))
	_, err = wt.srv.SetWebUser("sso:duke.kimm", true)
	must(err)
	lenient.Store(true)
	mock := wt.browser()
	if body := ssoLogin(mock); !strings.Contains(body, "location.replace") {
		t.Fatalf("시험용 SSO 로그인: %.200s", body)
	}
	for _, ck := range mock.Jar.Cookies(base) {
		if ck.Name == webCookie {
			if ses, ok := wt.srv.webSession(ck.Value); !ok || ses.Login != nil {
				t.Fatalf("시험용 SSO 의 세션: %+v", ses)
			}
		}
	}
}
