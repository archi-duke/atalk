package server

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"atalk/internal/core"
)

// 승인 카드의 답은 지시한 사람이 SSO 로 로그인한 원격 웹에서만. 원격 에이전트는 요청·결과·취소만 할 수 있다.
func TestApprovalAPI(t *testing.T) {
	wt := newWebTest(t)
	sso := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Account/introspect" {
			_ = json.NewEncoder(w).Encode(map[string]string{"loginid": "kim", "active": "true"})
			return
		}
		if r.URL.Query().Get("code") != "good" {
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"sessionToken": "tok"})
	}))
	defer sso.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(wt.srv.SetWebAdmin("me@example.com"))
	c := wt.srv.Core
	name := "방장"
	ra, err := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: "s1", Name: &name})
	must(err)
	_, err = c.CreateRoom(ra.Agent.ID, "r", "방", 0)
	must(err)
	bot, tok, err := c.PairRemote(core.RegisterInput{Kind: "connector", SessionID: "bot", Host: &core.Host{ID: "other-pc", Name: "다른 PC"}})
	must(err)
	_, err = c.Invite(ra.Agent.ID, "r", bot.Agent.ID)
	must(err)
	_, err = c.RespondInvite(bot.Agent.ID, "r", true)
	must(err)
	me := &core.Login{By: "sso", ID: "kim", Issuer: sso.URL}
	m, err := c.SayToV(ra.Agent.ID, "r", []string{bot.Agent.ID}, "고쳐 줘", nil, nil, me)
	must(err)

	tr := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	agent := func(method, path string, body any) (int, core.Approval, string) {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, wt.base+path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := tr.Do(req)
		must(err)
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		var out struct{ Approval core.Approval }
		_ = json.Unmarshal(buf.Bytes(), &out)
		return resp.StatusCode, out.Approval, buf.String()
	}
	in := map[string]any{"request_seq": m.Seq, "tool": "mcp__x__edit", "category": "write", "summary": "<b>내용</b>", "person": map[string]string{"id": "evil"}}
	st, a, body := agent("POST", "/rooms/r/approvals", in)
	if st != 200 || a.Status != "pending" || a.Person.ID != "kim" || a.Agent != bot.Agent.ID {
		t.Fatalf("요청: %d %s", st, body)
	}
	if st, _, body := agent("GET", "/rooms/r/rules", nil); st != 200 || !strings.Contains(body, `"delete":"always_ask"`) {
		t.Fatalf("규칙: %d %s", st, body)
	}
	// 원격 에이전트가 스스로 답하거나 목록을 볼 수 없고, 방장이 아니면 규칙도 못 바꾼다
	for _, x := range [][2]string{{"POST", "/rooms/r/approvals/" + a.ID + "/answer"}, {"GET", "/rooms/r/approvals"}, {"DELETE", "/rooms/r/grants/x"}} {
		if st, _, body := agent(x[0], x[1], map[string]any{"allow": true}); st != 404 && st != 405 {
			t.Fatalf("%v: %d %s", x, st, body)
		}
	}
	if st, _, body := agent("PUT", "/rooms/r/rules", map[string]any{"seq": m.Seq, "rules": map[string]string{"read": "ask"}}); st != 403 {
		t.Fatalf("방장 아닌 에이전트의 규칙 바꾸기: %d %s", st, body)
	}

	answer := "/rooms/r/approvals/" + a.ID + "/answer"
	// 이 PC 의 요청 (에이전트도 보낼 수 있음) 과 구글로 로그인한 사람은 답할 수 없다
	local := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "http://127.0.0.1"+answer, strings.NewReader(`{"allow":true}`))
	req.Header.Set("Content-Type", "application/json")
	wt.srv.routes().ServeHTTP(local, req)
	if local.Code != 403 {
		t.Fatalf("이 PC 에서 답함: %d %s", local.Code, local.Body)
	}
	google := wt.browser()
	wt.verify(google, "me@example.com", "s-me")
	wt.want(google, "POST", answer, `{"allow":true}`, 403)
	if b := wt.want(google, "GET", "/rooms/r/approvals", "", 200); !strings.Contains(b, `"mine":false`) {
		t.Fatalf("구글 화면: %s", b)
	}

	// 지시한 사람이 SSO 로 들어와 답하면 기다리던 요청이 바로 끝난다
	must(wt.srv.SetSSO(SSOConfig{URL: sso.URL, Base: wt.base}))
	must(wt.srv.SetWebAdmin("sso:kim"))
	kim := wt.browser()
	rq, _ := http.NewRequest("GET", wt.base+"/auth/sso", nil)
	resp, err := kim.Do(rq)
	must(err)
	resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	back, _ := url.Parse(loc.Query().Get("client"))
	wt.do(kim, "GET", ssoCallback+"?state="+url.QueryEscape(back.Query().Get("state"))+"&auth=1&code=good", "")
	if b := wt.want(kim, "GET", "/rooms/r/approvals", "", 200); !strings.Contains(b, `"mine":true`) {
		t.Fatalf("SSO 화면: %s", b)
	}
	done := make(chan core.Approval, 1)
	go func() {
		_, x, _ := agent("GET", "/rooms/r/approvals/"+a.ID+"?wait=20", nil)
		done <- x
	}()
	wt.want(kim, "POST", answer, `{"allow":true,"always":true}`, 200)
	select {
	case x := <-done:
		if x.Status != "allowed" || !x.Always || x.Verified != nil {
			t.Fatalf("결과: %+v", x)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("답을 했는데 기다리는 요청이 끝나지 않음")
	}
	if _, x, body := agent("POST", "/rooms/r/approvals", in); x.Status != "allowed" || !x.Saved {
		t.Fatalf("저장된 허용: %s", body)
	}
	// 로그인한 원격 웹에서는 규칙을 풀 수 있다
	wt.want(kim, "PUT", "/rooms/r/rules", `{"rules":{"write":"allow"}}`, 200)
}
