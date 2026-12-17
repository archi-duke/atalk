package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"atalk/internal/core"
)

// 세션 기록에서 작업 폴더 찾기 (Claude Code 는 마지막 cwd, Codex 는 session_meta).
func TestSessionCwd(t *testing.T) {
	cl, cx := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cl)
	t.Setenv("CODEX_HOME", cx)
	// claude --resume 은 프로젝트 폴더로 세션을 찾으므로, 기록된 폴더 중 그 이름이 되고 실제로 있는 것 (나중에 옮겨 간 없는 폴더는 건너뜀)
	work := t.TempDir()
	p := filepath.Join(cl, "projects", claudeProjectName(work))
	_ = os.MkdirAll(p, 0o755)
	line := func(cwd string) string { b, _ := json.Marshal(map[string]string{"type": "user", "cwd": cwd}); return string(b) + "\n" }
	_ = os.WriteFile(filepath.Join(p, "s1.jsonl"), []byte(line(work)+`{"type":"x"}`+"\n"+line(filepath.Join(work, "없는곳"))+line("Q:\\none")), 0o644)
	if got := sessionCwd("claude-code", "s1"); got != work {
		t.Fatalf("프로젝트 폴더와 맞고 있는 폴더: %q", got)
	}
	d := filepath.Join(cx, "sessions", "2026", "12", "17")
	_ = os.MkdirAll(d, 0o755)
	_ = os.WriteFile(filepath.Join(d, "rollout-2026-12-17T10-00-00-th1.jsonl"), []byte(`{"type":"session_meta","payload":{"id":"th1","cwd":"/work/a"}}`+"\n"), 0o644)
	if got := sessionCwd("codex", "th1"); got != "/work/a" {
		t.Fatalf("codex: %q", got)
	}
	if sessionCwd("claude-code", "없음") != "" || sessionCwd("claude-code", "../s1") != "" || sessionCwd("opencode", "s1") != "" {
		t.Fatal("없거나 이상한 id 면 빈 값")
	}
}

func TestRecall(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	srv, err := New(Options{Root: t.TempDir(), Addr: "127.0.0.1:0", MachineID: "host-pc"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	c := srv.Core
	pid := os.Getpid()
	name := "인프라팀"
	ra, err := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: "lead", Pid: &pid})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateRoom(ra.Agent.ID, "r", "", 0); err != nil {
		t.Fatal(err)
	}
	rb, err := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: "infra", Name: &name, Pid: &pid})
	if err != nil {
		t.Fatal(err)
	}
	b := rb.Agent.ID
	if _, err := c.Invite("", "r", b); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Post(b, "r", core.PostInput{Type: "chat", Body: "안녕하세요"}); err != nil {
		t.Fatal(err)
	}
	if id, err := srv.recallTarget("r", "", "인프라팀 퇴장 (자리 비움 유예 시간 초과)"); err != nil || id != b {
		t.Fatalf("이름으로 찾기: %q %v", id, err)
	}
	if _, err := srv.recall("r", b, ""); err == nil || !strings.Contains(err.Error(), "이미") {
		t.Fatalf("이미 방에 있으면 거절: %v", err)
	}
	if err := c.Leave(b, "r"); err != nil {
		t.Fatal(err)
	}
	out, err := srv.recall("r", "", "인프라팀 퇴장 (자리 비움 유예 시간 초과)")
	if err != nil || out["how"] != "invite" {
		t.Fatalf("방 없이 떠 있으면 초대: %v %v", out, err)
	}
	if v, _ := c.GetAgent(b); v.Room == nil || *v.Room != "r" {
		t.Fatal("같은 PC 대기 중이면 바로 입장")
	}
	// 네임카드가 지워졌고 이 PC 에 세션 기록이 없음 → 거절 (카드를 만들지 않음)
	if err := c.Unregister(b); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.recall("r", "", "인프라팀 퇴장"); err == nil || !strings.Contains(err.Error(), "세션 기록") {
		t.Fatalf("기록이 없으면 거절: %v", err)
	}
	if _, err := c.GetAgent(b); err == nil {
		t.Fatal("되살리지 못하면 카드를 남기지 않음")
	}
}

// 다시 불러오기로 LastRoom 을 정해 두면, 그 세션이 다시 등록될 때 그 방으로 들어간다.
func TestSetLastRoomRejoin(t *testing.T) {
	srv, err := New(Options{Root: t.TempDir(), Addr: "127.0.0.1:0", MachineID: "host-pc"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	c := srv.Core
	pid := os.Getpid()
	ra, _ := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: "lead", Pid: &pid})
	if _, err := c.CreateRoom(ra.Agent.ID, "r", "", 0); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rb, _ := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: "infra", Cwd: &dir})
	if err := c.SetLastRoom(rb.Agent.ID, "r"); err != nil {
		t.Fatal(err)
	}
	again, err := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: "infra", Pid: &pid})
	if err != nil || again.Agent.Room == nil || *again.Agent.Room != "r" {
		t.Fatalf("다시 등록되면 그 방으로: %+v %v", again.Agent.Room, err)
	}
}
