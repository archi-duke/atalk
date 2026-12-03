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
