package server

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"atalk/internal/client"
	"atalk/internal/core"
)

// 내보낸 HTML 에는 이 방과 관계있는 에이전트만, 경로·PID·PC 정보 없이 들어간다.
func TestExportHidesPaths(t *testing.T) {
	srv, err := New(Options{Root: t.TempDir(), Addr: "127.0.0.1:0", MachineID: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	c := srv.Core
	secret := `C:\Users\someone\secret-proj`
	pid := 4321
	a, err := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: "a", Cwd: &secret, Pid: &pid})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Register(core.RegisterInput{Kind: "codex", SessionID: "outsider", Cwd: &secret}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateRoom(a.Agent.ID, "r", "", 0); err != nil {
		t.Fatal(err)
	}
	page, err := srv.ExportHTML("r")
	if err != nil {
		t.Fatal(err)
	}
	s := string(page)
	for _, bad := range []string{"secret-proj", "someone", "4321", "outsider", `"host"`, "workspace_id"} {
		if strings.Contains(s, bad) {
			t.Fatalf("내보낸 파일에 %q 가 들어 있음", bad)
		}
	}
	if !strings.Contains(s, a.Agent.ID) {
		t.Fatal("방 멤버는 들어 있어야 함")
	}
}

func TestHTTPFlow(t *testing.T) {
	srv, err := New(Options{Root: t.TempDir(), Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	port, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	c := client.New(fmt.Sprintf("http://127.0.0.1:%d", port))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	f := false // 초대 → 수락 흐름을 직접 시험 (같은 PC 대기 중 자동 입장 끔)
	if _, err := srv.Core.SetConfig(core.Config{AutoAcceptInvites: &f}); err != nil {
		t.Fatal(err)
	}
	name := "Lead"
	ra, err := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: "s1", Name: &name})
	must(err)
	rb, err := c.Register(core.RegisterInput{Kind: "codex", SessionID: "s2"})
	must(err)
	a, b := ra.Agent.ID, rb.Agent.ID
	_, err = c.CreateRoom(a, "한글방", "테스트")
	must(err)
	must(c.Invite(a, "한글방", b))
	p, err := c.Pending(b)
	must(err)
	if len(p.Invites) != 1 || p.Invites[0].Room != "한글방" {
		t.Fatal(p)
	}
	must(c.RespondInvite(b, "한글방", true))

	done := make(chan client.WaitResult)
	go func() {
		w, err := c.Wait(b, 10, true)
		if err != nil {
			t.Error(err)
		}
		done <- w
	}()
	time.Sleep(100 * time.Millisecond)
	_, err = c.Post(a, "한글방", core.PostInput{Type: "task", To: []string{b}, Body: "PR 리뷰"})
	must(err)
	w := <-done
	if w.Reason != "message" {
		t.Fatal(w.Reason)
	}
	var task *core.InboxMessage
	for i := range w.Messages {
		if w.Messages[i].ForMe {
			task = &w.Messages[i]
		}
	}
	if task == nil || task.Body != "PR 리뷰" {
		t.Fatal("task not delivered", w.Messages)
	}
	must(c.Log(b, "한글방", task.Seq, "received", ""))
	_, err = c.Post(b, "한글방", core.PostInput{Type: "result", ReplyTo: &task.Seq, Body: "LGTM"})
	must(err)
	must(c.Log(b, "한글방", task.Seq, "done", "리뷰 완료"))
	logs, err := c.Logs("한글방", "")
	must(err)
	if len(logs) != 2 || logs[0].State != "received" || logs[1].State != "done" {
		t.Fatal(logs)
	}
	tw, err := c.Wait(b, 1, true)
	must(err)
	if tw.Reason != "timeout" {
		t.Fatal(tw.Reason)
	}
	_, err = c.Post(b, "없는방", core.PostInput{Body: "x"})
	if err == nil || !strings.Contains(err.Error(), "없는 대화방") {
		t.Fatal(err)
	}
	res, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
	must(err)
	html, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(html), "ATalk") {
		t.Fatal("viewer")
	}
}

// 자기 사람에게 보낸 답에 부탁하는 문장이 있으면 질문 카드, 다른 에이전트에게 보낸 것·이미 카드가 있으면 그대로
func TestAskIfRequest(t *testing.T) {
	srv, err := New(Options{Root: t.TempDir(), Addr: "127.0.0.1:0", MachineID: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	// 가짜 판정: "여쭙겠습니다"(예고)는 묻는 것이 아님, 그 밖에는 글 모양대로
	var mu sync.Mutex
	judged := 0
	srv.askJ.found = func(string) bool { return true }
	srv.askJ.run = func(kind, model, text string) (askVerdict, error) {
		mu.Lock()
		judged++
		mu.Unlock()
		if strings.Contains(text, "판정 실패") {
			return askVerdict{}, errors.New("x")
		}
		if strings.Contains(text, "여쭙겠습니다") {
			return askVerdict{}, nil
		}
		q := core.AutoQuestion(text)
		return askVerdict{Ask: q != "", Question: q, Options: []string{"예", "아니요"}}, nil
	}
	c := srv.Core
	ra, _ := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: "a"})
	rb, _ := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: "b"})
	a, b := ra.Agent.ID, rb.Agent.ID
	if _, err := c.CreateRoom(a, "r", "", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Invite(a, "r", b); err != nil {
		t.Fatal(err)
	}
	needs := func(id string) string { v, _ := c.GetAgent(id); return v.NeedsInput }
	post := func(from string, to []string, body string) {
		m, err := c.Post(from, "r", core.PostInput{Type: "result", To: to, Body: body})
		if err != nil {
			t.Fatal(err)
		}
		srv.askIfRequest(m)
		for i := 0; i < 400 && srv.askJ.done.Load() < srv.askJ.sent.Load(); i++ { // 판정은 뒤에서
			time.Sleep(5 * time.Millisecond)
		}
	}
	post(a, []string{a}, "끝났습니다. 반영했습니다.")
	if needs(a) != "" || judged != 0 {
		t.Fatal("후보가 아니면 판정도 카드도 없음")
	}
	post(a, []string{b}, "리뷰해 주세요.")
	if needs(a) != "" {
		t.Fatal("다른 에이전트에게 한 부탁은 사람 카드가 아님")
	}
	post(a, []string{a}, "PR 올렸습니다. 윈도우 화면 PR이 오면 둘을 함께 보고 머지할지 여쭙겠습니다.")
	if needs(a) != "" || judged != 1 {
		t.Fatalf("예고는 카드가 아님 (판정 %d): %q", judged, needs(a))
	}
	post(a, []string{a}, "PR 올렸습니다.\n머지·반영은 말씀 주시면 하겠습니다.")
	if q := needs(a); q != "머지·반영은 말씀 주시면 하겠습니다. (예 / 아니요)" {
		t.Fatalf("카드: %q", q)
	}
	post(a, []string{a}, "다른 것도 정해 주세요.")
	if q := needs(a); !strings.HasPrefix(q, "머지·반영은") {
		t.Fatalf("이미 카드가 있으면 그대로: %q", q)
	}
	// 판정이 실패하면 글 모양으로
	_ = c.SetNeedInput(a, "")
	post(a, []string{a}, "판정 실패 시험. 머지할까요?")
	if q := needs(a); q != "머지할까요?" {
		t.Fatalf("실패하면 글 모양: %q", q)
	}
	// 판정을 끄면 LLM 없이 글 모양으로
	_ = c.SetNeedInput(a, "")
	off := false
	if _, err := c.SetConfig(core.Config{AskJudge: &off}); err != nil {
		t.Fatal(err)
	}
	n := judged
	post(a, []string{a}, "PR이 오면 여쭙겠습니다. 배포할까요?")
	if q := needs(a); q != "배포할까요?" || judged != n {
		t.Fatalf("끄면 글 모양으로 바로: %q (판정 %d→%d)", q, n, judged)
	}
}
