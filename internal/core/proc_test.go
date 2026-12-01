package core

import (
	"os"
	"testing"
)

func TestProcMark(t *testing.T) {
	pid := os.Getpid()
	m := ProcMark(pid)
	if m == "" || !SameProc(pid, m) || SameProc(pid, "1") || !SameProc(pid, "") || ProcMark(999999999) != "" {
		t.Fatal(m)
	}
}

// 재부팅 뒤: 카드의 PID(100)를 다른 프로그램이 쓰고, 세션은 200 으로 다시 열림.
func TestReusedPid(t *testing.T) {
	c := newEnv(t).core()
	mark := map[int]string{100: "A", 200: "B"}
	c.procMark = func(p int) string { return mark[p] }
	reg := func(pid int, exact bool) AgentView {
		return ok(c.Register(RegisterInput{Kind: "claude-code", SessionID: "s", Pid: &pid, PidExact: exact})).Agent
	}
	a := reg(100, true)
	if *a.Pid != 100 || a.PidStart != "A" {
		t.Fatalf("%+v", a)
	}
	if a = reg(200, false); *a.Pid != 100 {
		t.Fatal("살아 있는 PID 는 MCP 등이 덮어쓰지 않음")
	}
	mark[100] = "X" // 재사용
	if v := ok(c.GetAgent(a.ID)); v.Status != "offline" {
		t.Fatal("재사용된 PID 는 죽은 것", v.Status)
	}
	if a = reg(200, false); *a.Pid != 200 || a.PidStart != "B" {
		t.Fatalf("재사용된 PID 는 바꿈 %+v", a)
	}
	if a = reg(100, true); *a.Pid != 100 || a.PidStart != "X" {
		t.Fatal("훅이 찾은 PID 는 항상 바꿈")
	}
	// 예전 버전이 남긴 카드(표식 없음)도 훅이 바로잡는다
	c.agents[a.ID].PidStart = ""
	check(t, c.SetPid(a.ID, 200))
	if v := ok(c.GetAgent(a.ID)); *v.Pid != 200 || v.PidStart != "B" {
		t.Fatalf("%+v", v)
	}
	nok(t, c.SetPid(a.ID, 999), "실행 중인")
}
