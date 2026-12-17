package core

import (
	"testing"
	"time"
)

// 사람의 요청을 처리하다 다른 에이전트에게 넘긴 작업은 그 요청에 이어 붙는다 (결과가 방 화면에서 접히지 않게).
func TestDelegatedTaskLinksHumanRequest(t *testing.T) {
	e := newEnv(t)
	c := e.core()
	noAutoAccept(c)
	a, b, d := setup(t, c)
	ok(c.CreateRoom(a, "r", "", 0))
	ok(c.Invite(a, "r", b))
	ok(c.RespondInvite(b, "r", true))
	ok(c.Invite(a, "r", d))
	ok(c.RespondInvite(d, "r", true))

	req := ok(c.SayTo(a, "r", []string{b}, "측정해봐", nil)).Seq // a 의 사람이 b 에게
	ok(c.Log(b, "r", req, "received", ""))
	task := ok(c.Post(b, "r", PostInput{Type: "task", To: []string{d}, Body: "측정 실행 부탁"}))
	if task.ReplyTo == nil || *task.ReplyTo != req {
		t.Fatalf("처리 중인 사람의 요청에 이어 붙어야 함: %+v", task.ReplyTo)
	}
	if !equal(task.To, []string{d}) {
		t.Fatalf("받는 대상은 그대로: %v", task.To)
	}
	// 직접 지정한 답장 대상은 바꾸지 않는다
	other := ok(c.Post(d, "r", PostInput{Type: "chat", Body: "참고"})).Seq
	if m := ok(c.Post(b, "r", PostInput{Type: "task", To: []string{d}, ReplyTo: &other, Body: "x"})); *m.ReplyTo != other {
		t.Fatal("지정한 reply 유지")
	}
	// chat 은 붙이지 않는다
	if m := ok(c.Post(b, "r", PostInput{Type: "chat", To: []string{d}, Body: "y"})); m.ReplyTo != nil {
		t.Fatal("chat 은 그대로")
	}
	// 끝낸 요청에는 붙이지 않는다
	ok(c.Log(b, "r", req, "done", ""))
	if m := ok(c.Post(b, "r", PostInput{Type: "task", To: []string{d}, Body: "z"})); m.ReplyTo != nil {
		t.Fatalf("끝난 요청: %v", *m.ReplyTo)
	}
	// 에이전트 메시지만 처리 중이면 붙이지 않는다
	ag := ok(c.Post(d, "r", PostInput{Type: "task", To: []string{b}, Body: "w"})).Seq
	ok(c.Log(b, "r", ag, "received", ""))
	if m := ok(c.Post(b, "r", PostInput{Type: "task", To: []string{d}, Body: "v"})); m.ReplyTo != nil {
		t.Fatal("에이전트 요청")
	}
	// 오래된(끝 기록을 빠뜨린) 요청에는 붙이지 않는다
	req2 := ok(c.SayTo(a, "r", []string{b}, "또 해봐", nil)).Seq
	ok(c.Log(b, "r", req2, "received", ""))
	e.clock = e.clock.Add(7 * time.Hour)
	if m := ok(c.Post(b, "r", PostInput{Type: "task", To: []string{d}, Body: "u"})); m.ReplyTo != nil {
		t.Fatal("오래된 요청")
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
