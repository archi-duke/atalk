package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"atalk/internal/core"
)

// 화면에서 에이전트 복제 (POST /agents/{id}/clone): 방에 없는 에이전트도 방별 세션으로 고른 방에 넣는다.
func TestCloneAgent(t *testing.T) {
	s, err := New(Options{Root: t.TempDir(), MachineID: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := s.Core
	h := s.routes()
	cwd, gone := t.TempDir(), t.TempDir()+"/없음"
	reg := func(sid, dir string) string {
		r, err := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: sid, Cwd: &dir})
		if err != nil {
			t.Fatal(err)
		}
		return r.Agent.ID
	}
	o, w := reg("o", cwd), reg("w", gone)
	if _, err := c.CreateRoom(o, "r1", "방1", 0); err != nil {
		t.Fatal(err)
	}
	call := func(id, body string) (int, map[string]any) {
		r := httptest.NewRequest("POST", "/agents/"+id+"/clone", strings.NewReader(body))
		r.Header.Set("content-type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	code := func(out map[string]any) string {
		e, _ := out["error"].(map[string]any)
		s, _ := e["code"].(string)
		return s
	}
	if st, out := call(o, `{}`); st != 400 || code(out) != "missing_room" {
		t.Fatalf("방 없이: %d %v", st, out)
	}
	if st, out := call(o, `{"room":"r1"}`); st != 409 || code(out) != "already_member" {
		t.Fatalf("이미 그 방: %d %v", st, out)
	}
	// 방에 없는(대기 중) 에이전트도 보통 초대가 아니라 방별 세션으로 (작업 폴더가 없어 띄우기 직전에 멈춤)
	if _, err := s.cloneAgent(w, "r1"); err == nil || !strings.Contains(err.Error(), "작업 폴더") {
		t.Fatalf("복제 길이어야 함: %v", err)
	}
	if v, _ := c.GetAgent(w); v.Room != nil {
		t.Fatal("원래 에이전트는 그대로 (방에 들어가지 않음)")
	}
	// 전에 만든 방별 세션이 있으면 그 세션이 다시 들어온다
	tok, err := c.NewCloneSpawn(w, "r1", "대기·방1", "", w, "")
	if err != nil {
		t.Fatal(err)
	}
	cl, err := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: "cl", Cwd: &cwd, Spawn: tok})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Leave(cl.Agent.ID, "시험"); err != nil {
		t.Fatal(err)
	}
	if st, out := call(w, `{"room":"r1"}`); st != 200 || out["clone"] != cl.Agent.ID {
		t.Fatalf("다시 쓰기: %d %v", st, out)
	}
	// 방별 세션을 복제해도 원래 에이전트 기준: 이미 r1 에 방별 세션이 있음
	if st, out := call(cl.Agent.ID, `{"room":"r1"}`); st != 409 || code(out) != "already_member" {
		t.Fatalf("이미 멤버: %d %v", st, out)
	}
	// 원래 에이전트가 있는 방으로 그 방별 세션을 복제하면 안 됨
	if _, err := c.CreateRoom(w, "r2", "방2", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.cloneAgent(cl.Agent.ID, "r2"); err == nil || !strings.Contains(err.Error(), "이미") {
		t.Fatalf("원래 에이전트가 있는 방: %v", err)
	}
}

// 다른 방에 있는 에이전트 초대: 방별 세션이 있으면 그 세션이 들어오고, 없으면 새로 띄우는 길로 간다.
func TestInviteOrClone(t *testing.T) {
	s, err := New(Options{Root: t.TempDir(), MachineID: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := s.Core
	cwd, gone := t.TempDir(), t.TempDir()+"/없음"
	reg := func(sid, dir string) string {
		r, err := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: sid, Cwd: &dir})
		if err != nil {
			t.Fatal(err)
		}
		return r.Agent.ID
	}
	o1, o2, b := reg("o1", cwd), reg("o2", cwd), reg("b", gone)
	for _, x := range [][2]string{{o1, "r1"}, {o2, "r2"}} {
		if _, err := c.CreateRoom(x[0], x[1], x[1], 0); err != nil {
			t.Fatal(err)
		}
	}
	// 방에 없는 에이전트: 보통 초대 (같은 PC 대기 중 → 바로 입장)
	if _, err := s.inviteOrClone(o1, "r1", b); err != nil {
		t.Fatal(err)
	}
	if v, _ := c.GetAgent(b); v.Room == nil || *v.Room != "r1" {
		t.Fatal("보통 초대로 들어와야 함")
	}
	// 방장이 아니면 안 됨
	if _, err := s.inviteOrClone(o2, "r1", o2); err == nil {
		t.Fatal("방장이 아닌 초대")
	}
	// r1 에 있는 b 를 r2 에 초대 → 방별 세션을 새로 띄우는 길 (작업 폴더가 없어 여기서 멈춤)
	if _, err := s.inviteOrClone(o2, "r2", b); err == nil || !strings.Contains(err.Error(), "작업 폴더") {
		t.Fatalf("새로 띄우는 길이어야 함: %v", err)
	}
	if v, _ := c.GetAgent(b); v.Room == nil || *v.Room != "r1" {
		t.Fatal("원래 세션은 r1 에 그대로")
	}
	// 전에 띄운 방별 세션이 있으면 그 세션이 들어온다
	tok, err := c.NewCloneSpawn(b, "r2", "비·r2", "", b, "")
	if err != nil {
		t.Fatal(err)
	}
	cl, err := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: "cl", Cwd: &cwd, Spawn: tok})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Leave(cl.Agent.ID, "시험"); err != nil {
		t.Fatal(err)
	}
	out, err := s.inviteOrClone(o2, "r2", b)
	if err != nil || out["clone"] != cl.Agent.ID {
		t.Fatalf("방별 세션 다시 쓰기: %v %v", out, err)
	}
	if v, _ := c.GetAgent(cl.Agent.ID); v.Room == nil || *v.Room != "r2" {
		t.Fatal("방별 세션이 r2 에 들어와야 함")
	}
	if _, err := s.inviteOrClone(o2, "r2", b); err == nil {
		t.Fatal("이미 멤버")
	}
}
