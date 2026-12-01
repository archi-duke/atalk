package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"atalk/internal/core"
)

// TestSleepHelper 는 시험용 자식 프로세스 (창 역할).
func TestSleepHelper(t *testing.T) {
	if os.Getenv("ATALK_TEST_SLEEP") == "1" {
		time.Sleep(time.Minute)
	}
}

func startProc(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestSleepHelper$")
	cmd.Env = append(os.Environ(), "ATALK_TEST_SLEEP=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd
}

func writeSession(t *testing.T, dir string, pid int, sid string, fix func(map[string]any)) {
	t.Helper()
	raw, ms := core.ProcStart(pid)
	m := map[string]any{"pid": pid, "sessionId": sid, "startedAt": time.Now().UnixMilli(), "procStart": strconv.FormatInt(raw, 10), "entrypoint": "cli", "status": "idle"}
	if ms == raw { // 맥
		m["procStart"] = "Mon Nov 30 09:35:04 2026"
	}
	if fix != nil {
		fix(m)
	}
	b, _ := json.Marshal(m)
	f := filepath.Join(dir, "sessions", fmt.Sprint(pid)+".json")
	_ = os.MkdirAll(filepath.Dir(f), 0o755)
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func card(sid string, pid int, mark string) (v core.AgentView) {
	v.ID, v.Kind, v.SessionID, v.Local = "claude-code_"+sid, "claude-code", sid, true
	if pid > 0 {
		v.Pid, v.PidStart = &pid, mark
	}
	return
}

func TestSessionWindows(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	a, b, other := startProc(t).Process.Pid, startProc(t).Process.Pid, startProc(t).Process.Pid
	pids := func(v core.AgentView) (out []int) {
		for _, w := range sessionWindows(v, claudeSessions()) {
			out = append(out, w.PID)
		}
		return
	}
	// 파일이 없으면 카드의 PID (시작 시각이 맞을 때만)
	if got := pids(card("s1", a, core.ProcMark(a))); len(got) != 1 || got[0] != a {
		t.Fatal("파일 없음, 표식 맞음", got)
	}
	if got := pids(card("s1", a, "1")); len(got) != 0 {
		t.Fatal("PID 재사용", got)
	}
	if got := pids(card("s1", a, "")); len(got) != 0 {
		t.Fatal("표식 없음 → 닫지 않음", got)
	}
	// 재부팅 전 파일: 같은 PID 를 다른 프로세스가 씀
	writeSession(t, dir, other, "s1", func(m map[string]any) {
		m["procStart"] = "1"
		m["startedAt"] = time.Now().Add(-time.Hour).UnixMilli()
	})
	if got := pids(card("s1", other, "")); len(got) != 0 {
		t.Fatal("낡은 파일", got)
	}
	// 진짜 창: 카드의 PID 가 예전 것이어도 찾는다
	writeSession(t, dir, a, "s1", func(m map[string]any) { m["startedAt"] = time.Now().Add(time.Minute).UnixMilli() })
	if got := pids(card("s1", other, "")); len(got) != 1 || got[0] != a {
		t.Fatal("진짜 창", got)
	}
	// 두 창: 둘 다, 최근에 연 것부터
	writeSession(t, dir, b, "s1", func(m map[string]any) { m["startedAt"] = time.Now().Add(2 * time.Minute).UnixMilli() })
	if got := pids(card("s1", 0, "")); len(got) != 2 || got[0] != b || got[1] != a {
		t.Fatal("두 창", got)
	}
	// 카드의 PID 가 지금은 다른 세션을 연 창이면 닫을 대상이 아님
	writeSession(t, dir, other, "s2", nil)
	if got := pids(card("s3", other, core.ProcMark(other))); len(got) != 0 {
		t.Fatal("다른 세션의 창", got)
	}
}

func TestCloseWindows(t *testing.T) {
	oldClose, oldWait := closeWindow, closeWait
	defer func() { closeWindow, closeWait = oldClose, oldWait }()
	closeWait = 300 * time.Millisecond
	a := startProc(t)
	w := []claudeSession{{PID: a.Process.Pid}}
	closeWindow = func(int) error { return errors.New("access denied") }
	if closeWindows(w) == nil {
		t.Fatal("닫지 못했으면 오류 (새 창을 열면 안 됨)")
	}
	closeWait = 5 * time.Second
	closeWindow = func(int) error { _ = a.Process.Kill(); return errors.New("셸은 못 닫음") }
	if err := closeWindows(w); err != nil {
		t.Fatal("Claude 가 꺼졌으면 됨", err)
	}
}
