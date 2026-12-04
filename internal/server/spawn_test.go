package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"atalk/internal/core"
)

// 웹에서 사람이 새 에이전트를 만들 때: 띄운 쪽은 방장(없으면 이 PC 의 다른 에이전트), 첫 지시는 없어도 된다.
func TestHumanSpawn(t *testing.T) {
	s, err := New(Options{Root: t.TempDir(), MachineID: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := s.routes()
	cwd := t.TempDir()
	for _, sid := range []string{"o", "x"} {
		if _, err := s.Core.Register(core.RegisterInput{Kind: "claude-code", SessionID: sid, Cwd: &cwd}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Core.CreateRoom("claude-code_o", "r1", "방", 0); err != nil {
		t.Fatal(err)
	}
	call := func(body string) (int, string) {
		r := httptest.NewRequest("POST", "/spawn", strings.NewReader(body))
		r.Header.Set("content-type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out struct {
			Error struct{ Code string } `json:"error"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out.Error.Code
	}

	if a, err := s.spawner("r1"); err != nil || a.ID != "claude-code_o" {
		t.Fatalf("방장이 띄운 쪽이어야 함: %v %v", a.ID, err)
	}
	if _, err := s.spawner("없는방"); err == nil {
		t.Fatal("없는 방은 실패해야 함")
	}
	if code, ec := call(`{"human":true,"kind":"claude-code","name":"새"}`); code != 400 || ec != "missing_room" {
		t.Fatalf("방 없이: %d %s", code, ec)
	}
	// 첫 지시 없이도 검사를 통과한다 (실제로 띄우지 않게 없는 폴더로 멈춘다)
	if code, ec := call(`{"human":true,"room":"r1","kind":"claude-code","name":"새","cwd":"` + strings.ReplaceAll(cwd, `\`, `\\`) + `/없음"}`); ec != "no_cwd" {
		t.Fatalf("첫 지시 없이: %d %s", code, ec)
	}
	// 사람이 아니면 첫 지시가 필요하다
	if _, ec := call(`{"by":"claude-code_o","room":"r1","kind":"claude-code"}`); ec != "missing_prompt" {
		t.Fatalf("에이전트가 띄울 때: %s", ec)
	}
	// 방장이 나가 방이 닫혀도 이 PC 의 다른 에이전트로 띄운다
	if err := s.Core.Leave("claude-code_o", "시험"); err != nil {
		t.Fatal(err)
	}
	if a, err := s.spawner("r1"); err != nil || !a.Local || a.Cwd == nil {
		t.Fatalf("닫힌 방: %v %v", a.ID, err)
	}
	if p := humanIntro("r1"); !strings.Contains(p, "r1") || !strings.Contains(p, "인사") {
		t.Fatal(p)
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
	tok, err := c.NewCloneSpawn(b, "r2", "비·r2", "", b)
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
