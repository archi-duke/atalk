package server

import (
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

type webTest struct {
	t    *testing.T
	srv  *Server
	base string
}

func newWebTest(t *testing.T) *webTest {
	t.Helper()
	t.Setenv("ATALK_CONFIG_DIR", t.TempDir())
	srv, err := New(Options{Root: t.TempDir(), Addr: "127.0.0.1:0", MachineID: "host-pc", RemoteDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	rp, err := srv.StartRemote(0)
	if err != nil {
		t.Fatal(err)
	}
	return &webTest{t, srv, fmt.Sprintf("https://127.0.0.1:%d", rp)}
}

func (wt *webTest) browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// verify 는 구글·SSO 확인이 끝난 시점을 흉내 내고, 받은 쿠키를 브라우저에 넣는다.
func (wt *webTest) verify(hc *http.Client, id, sub string) string {
	rec := httptest.NewRecorder()
	wt.srv.webVerified(rec, httptest.NewRequest("GET", wt.base+"/auth/google/callback", nil), id, sub, nil)
	u, _ := url.Parse(wt.base)
	hc.Jar.SetCookies(u, rec.Result().Cookies())
	return rec.Body.String()
}

func (wt *webTest) do(hc *http.Client, method, path, body string) (int, string) {
	wt.t.Helper()
	req, _ := http.NewRequest(method, wt.base+path, strings.NewReader(body))
	if method != "GET" {
		req.Header.Set("Origin", wt.base)
	}
	resp, err := hc.Do(req)
	if err != nil {
		wt.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (wt *webTest) want(hc *http.Client, method, path, body string, code int) string {
	wt.t.Helper()
	got, text := wt.do(hc, method, path, body)
	if got != code {
		wt.t.Fatalf("%s %s: %d (기대 %d) %.200s", method, path, got, code, text)
	}
	return text
}

// 신청 → 승인 → 고른 방만 보기 → 차단하면 바로 끊김. 어드민은 바깥에서도 승인하지만 어드민 이메일은 못 바꾼다.
func TestWebUsers(t *testing.T) {
	wt := newWebTest(t)
	for _, r := range []string{"open-room", "secret-room"} {
		if _, err := wt.srv.Core.CreateRoomWith("", r, r, "", 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := wt.srv.SetWebAdmin("Boss@Example.com"); err != nil {
		t.Fatal(err)
	}
	if err := wt.srv.SetWebAdmin("sso:boss"); err == nil {
		t.Fatal("SSO 설정이 없으면 SSO 어드민을 등록할 수 없음")
	}
	admin := wt.browser()
	wt.verify(admin, "boss@example.com", "s-boss")
	wt.want(admin, "GET", "/agents", "", 200)
	wt.want(admin, "GET", "/users", "", 303)
	wt.want(admin, "PUT", "/admin/web/admin", `{"email":"evil@example.com"}`, 403)

	// 같은 이메일이라도 다른 구글 계정(sub)이면 어드민이 아님
	evil := wt.browser()
	if body := wt.verify(evil, "boss@example.com", "s-evil"); !strings.Contains(body, "들어올 수 없습니다") {
		t.Fatalf("다른 sub: %.200s", body)
	}
	wt.want(evil, "GET", "/agents", "", 401)

	// 신청: 로그인은 안 됨, 본인 확인 없이는 신청 못 함, 다른 출처에서는 신청 못 함
	member := wt.browser()
	if body := wt.verify(member, "kim@example.com", "s-kim"); !strings.Contains(body, "접속 신청") {
		t.Fatalf("신청 화면: %.200s", body)
	}
	wt.want(member, "GET", "/agents", "", 401)
	wt.do(wt.browser(), "POST", "/auth/request", "")
	if d, _ := wt.srv.readUsers(); len(d.Users) != 0 {
		t.Fatalf("신청권 없는 신청: %+v", d.Users)
	}
	if body := wt.want(member, "POST", "/auth/request", "", 200); !strings.Contains(body, "접속을 신청했습니다") {
		t.Fatalf("신청: %.200s", body)
	}
	if body := wt.verify(member, "kim@example.com", "s-kim"); !strings.Contains(body, "기다리는 중") {
		t.Fatalf("승인 전: %.200s", body)
	}
	wt.want(admin, "PUT", "/admin/web/users/kim@example.com", `{"status":"approved","rooms":["no-such-room"]}`, 404)
	wt.want(admin, "PUT", "/admin/web/users/nobody@example.com", `{"status":"approved"}`, 404)
	wt.want(admin, "PUT", "/admin/web/users/kim@example.com", `{"status":"approved","rooms":["open-room"]}`, 200)

	// 보기 전용: 고른 방만, 쓰기와 다른 API 는 모두 막힘
	wt.verify(member, "kim@example.com", "s-kim")
	if body := wt.want(member, "GET", "/view/rooms", "", 200); !strings.Contains(body, "open-room") || strings.Contains(body, "secret-room") {
		t.Fatalf("보이는 방: %s", body)
	}
	wt.want(member, "GET", "/view/rooms/open-room/messages", "", 200)
	wt.want(member, "GET", "/view/rooms/secret-room/messages", "", 404)
	if body := wt.want(member, "GET", "/", "", 200); strings.Contains(body, "ATALK_MD") || !strings.Contains(body, "function md(") || !strings.Contains(body, ".md table") {
		t.Fatal("보기 전용 화면에 마크다운 변환이 들어가지 않음")
	}
	if body := wt.want(member, "GET", "/", "", 200); !strings.Contains(body, "ATalk 보기") {
		t.Fatal("보기 전용 화면이어야 함")
	}
	for _, p := range []string{"/agents", "/rooms", "/rooms/open-room", "/rooms/open-room/messages", "/rooms/open-room/export", "/events", "/config", "/users", "/health",
		"/admin/info", "/admin/backup", "/admin/web/users", "/admin/remote/google", "/a2a/cards", "/relay/x/agents", "/names"} {
		wt.want(member, "GET", p, "", 404)
	}
	for _, p := range []string{"/rooms/open-room/say", "/rooms", "/spawn", "/agents", "/admin/remote/web", "/admin/remote/code", "/approval"} {
		wt.want(member, "POST", p, "{}", 403)
	}
	wt.want(member, "PUT", "/admin/web/users/kim@example.com", `{"rooms":["secret-room"]}`, 403)
	wt.want(member, "DELETE", "/rooms/open-room", "", 403)

	// 방 변경은 바로 적용
	wt.want(admin, "PUT", "/admin/web/users/kim@example.com", `{"rooms":[]}`, 200)
	wt.want(member, "GET", "/view/rooms/open-room/messages", "", 404)

	// 차단하면 바로 끊기고, 다시 승인해도 옛 로그인은 살아나지 않음
	wt.want(admin, "PUT", "/admin/web/users/kim@example.com", `{"status":"blocked"}`, 200)
	wt.want(member, "GET", "/view/rooms", "", 404) // 로그인 안 된 원격 요청과 같음
	if body := wt.verify(wt.browser(), "kim@example.com", "s-kim"); strings.Contains(body, "접속 신청") {
		t.Fatal("차단된 사람은 다시 신청할 수 없음")
	}
	wt.want(admin, "PUT", "/admin/web/users/kim@example.com", `{"status":"approved"}`, 200)
	wt.want(member, "GET", "/view/rooms", "", 404) // 로그인 안 된 원격 요청과 같음

	// 어드민을 바꾸면 예전 어드민의 로그인이 끊김
	if err := wt.srv.SetWebAdmin("new@example.com"); err != nil {
		t.Fatal(err)
	}
	wt.want(admin, "GET", "/agents", "", 401)
}

// 예전 허용 목록은 볼 방이 없는 일반 사용자로 옮겨지고, 예전 세션(누구인지 없음)은 버린다.
func TestWebUsersMigration(t *testing.T) {
	wt := newWebTest(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(wt.srv.remoteDir, 0o700))
	must(os.WriteFile(wt.srv.webUsersFile(), []byte(`["me@example.com","sso:duke"]`), 0o600))
	must(os.WriteFile(wt.srv.webSessionsFile(), []byte(`{"`+hashToken("old")+`":"2099-01-01T00:00:00Z"}`), 0o600))
	if _, ok := wt.srv.webSession("old"); ok {
		t.Fatal("예전 세션은 버려야 함")
	}
	if u := wt.srv.WebUsers(); len(u) != 2 {
		t.Fatalf("옮긴 명단: %v", u)
	}
	must(wt.srv.SetWebAdmin("me@example.com"))
	if u := wt.srv.WebUsers(); len(u) != 1 || u[0] != "sso:duke" {
		t.Fatalf("어드민은 일반 사용자 명단에서 빠짐: %v", u)
	}
	// 명단 파일이 깨지면 아무도 못 들어오고, 덮어쓰지도 않음
	must(os.WriteFile(wt.srv.usersFile(), []byte(`{broken`), 0o600))
	hc := wt.browser()
	wt.verify(hc, "me@example.com", "s")
	wt.want(hc, "GET", "/agents", "", 401)
	if _, err := wt.srv.SetWebUser("x@example.com", true); err == nil {
		t.Fatal("깨진 명단을 덮어쓰면 안 됨")
	}
	if b, _ := os.ReadFile(wt.srv.usersFile()); string(b) != `{broken` {
		t.Fatalf("명단 파일이 바뀜: %s", b)
	}
}

// 신청은 전체 20건까지, 오래된 신청·거절은 사라진다.
func TestWebRequestLimits(t *testing.T) {
	wt := newWebTest(t)
	for i := range maxPending + 1 {
		hc := wt.browser()
		id := fmt.Sprintf("u%d@example.com", i)
		wt.verify(hc, id, id)
		body := wt.want(hc, "POST", "/auth/request", "", 200)
		if ok := strings.Contains(body, "접속을 신청했습니다"); ok != (i < maxPending) {
			t.Fatalf("%d번째 신청: %v", i, ok)
		}
	}
	if err := wt.srv.DecideWebUser("u0@example.com", userDenied, nil); err != nil {
		t.Fatal(err)
	}
	if body := wt.verify(wt.browser(), "u0@example.com", "u0@example.com"); strings.Contains(body, "접속 신청") {
		t.Fatal("거절 뒤 24시간 안에는 다시 신청할 수 없음")
	}
	_ = wt.srv.editUsers(func(d *webUserDB) error {
		old := time.Now().Add(-8 * 24 * time.Hour)
		d.find("u0@example.com").Decided = &old
		d.find("u1@example.com").Requested = &old
		return nil
	})
	if d, _ := wt.srv.readUsers(); d.find("u0@example.com") != nil || d.find("u1@example.com") != nil {
		t.Fatal("오래된 신청·거절은 사라져야 함")
	}
}

// 세션이 남아 있어도 요청마다 명단과 맞는지 본다 (상태, 구글 고유 번호), 어드민을 되돌려도 옛 로그인은 살아나지 않는다.
func TestWebSessionChecks(t *testing.T) {
	wt := newWebTest(t)
	if err := wt.srv.SetWebAdmin("boss@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := wt.srv.SetWebUser("kim@example.com", true); err != nil {
		t.Fatal(err)
	}
	wt.verify(wt.browser(), "boss@example.com", "s-boss")
	wt.verify(wt.browser(), "kim@example.com", "s-kim")
	put := func(user, sub string) *http.Client {
		hc, tok := wt.browser(), randToken(24)
		wt.srv.remote.mu.Lock()
		wt.srv.loadWebSessions()
		wt.srv.remote.web[hashToken(tok)] = webSession{User: user, Sub: sub, Exp: time.Now().Add(time.Hour)}
		wt.srv.remote.mu.Unlock()
		u, _ := url.Parse(wt.base)
		hc.Jar.SetCookies(u, []*http.Cookie{{Name: webCookie, Value: tok, Path: "/", Secure: true}})
		return hc
	}
	boss := put("boss@example.com", "s-boss")
	wt.want(boss, "GET", "/agents", "", 200)
	wt.want(put("boss@example.com", "s-evil"), "GET", "/agents", "", 401)
	wt.want(put("boss@example.com", ""), "GET", "/agents", "", 401)
	wt.want(put("kim@example.com", "s-kim"), "GET", "/view/rooms", "", 200)
	wt.want(put("kim@example.com", "s-evil"), "GET", "/view/rooms", "", 404)
	wt.want(put("", ""), "GET", "/agents", "", 401)
	if err := wt.srv.DecideWebUser("kim@example.com", userBlocked, nil); err != nil {
		t.Fatal(err)
	}
	wt.want(put("kim@example.com", "s-kim"), "GET", "/view/rooms", "", 404)

	for _, a := range []string{"new@example.com", "boss@example.com"} {
		if err := wt.srv.SetWebAdmin(a); err != nil {
			t.Fatal(err)
		}
	}
	wt.verify(wt.browser(), "boss@example.com", "s-boss")
	wt.want(boss, "GET", "/agents", "", 401)
}
