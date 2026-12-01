package server

// 세션의 진짜 창 찾기: Claude Code 는 실행 중인 세션마다 ~/.claude/sessions/<PID>.json 에 PID·세션 ID·시작 시각을 남긴다.
// 비정상 종료하면 파일이 남으므로, 그 PID 의 프로세스가 파일을 쓴 그 프로세스인지 시작 시각으로 확인한다.
// 파일이 없으면(예전 버전) 카드의 PID 를, 시작 시각이 맞을 때만 쓴다.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"atalk/internal/core"
	"atalk/internal/procs"
)

type claudeSession struct {
	PID        int    `json:"pid"`
	SessionID  string `json:"sessionId"`
	StartedAt  int64  `json:"startedAt"`
	ProcStart  string `json:"procStart"`
	Entrypoint string `json:"entrypoint"`
	Status     string `json:"status"`
}

// live 는 이 파일을 쓴 프로세스가 아직 살아 있는지 (같은 PID 를 다른 프로그램이 쓰면 아님).
func (s claudeSession) live() bool {
	if s.PID <= 0 || !core.DefaultIsAlive(s.PID) {
		return false
	}
	raw, ms := core.ProcStart(s.PID)
	if raw == 0 {
		n := strings.ToLower(procs.Name(s.PID)) // 시작 시각을 볼 권한이 없음 (관리자 권한 창 등) → 이름으로. 닫히지 않으면 새 창을 열지 않으므로 안전한 쪽
		return strings.Contains(n, "claude") || strings.Contains(n, "node")
	}
	if n, err := strconv.ParseInt(s.ProcStart, 10, 64); err == nil && ms != raw { // Windows·Linux: 원래 값 그대로
		return n == raw
	}
	// 파일을 쓴 뒤에 시작된 프로세스면 PID 가 다시 쓰인 것
	return s.StartedAt > 0 && ms > 0 && ms <= s.StartedAt+2000
}

func claudeDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}

// claudeSessions 는 지금 실행 중인 Claude Code 세션들 (최근에 연 것부터).
func claudeSessions() (out []claudeSession) {
	files, _ := filepath.Glob(filepath.Join(claudeDir(), "sessions", "*.json"))
	for _, f := range files {
		var s claudeSession
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &s) == nil && s.SessionID != "" && s.live() {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b claudeSession) int { return int((b.StartedAt - a.StartedAt) / 1000) })
	return
}

// sessionWindows 는 이 카드의 세션을 실행 중인 프로세스들 (최근에 연 것부터. 같은 세션을 두 창에서 열면 둘).
func sessionWindows(v core.AgentView, all []claudeSession) (out []claudeSession) {
	known := false // 카드의 PID 가 어느 세션인지 파일로 아는가
	for _, s := range all {
		if s.SessionID == v.SessionID {
			out = append(out, s)
		}
		known = known || v.Pid != nil && s.PID == *v.Pid
	}
	if v.Pid != nil && !known && v.PidStart != "" && core.SameProc(*v.Pid, v.PidStart) {
		out = append(out, claudeSession{PID: *v.Pid, SessionID: v.SessionID})
	}
	return
}

var (
	closeWindow = procs.CloseAgentWindow // 시험에서 바꿈
	closeWait   = 5 * time.Second
)

// closeWindows 는 창들을 닫고 정말 꺼졌는지 확인한다. 하나라도 남아 있으면 오류 (그때는 새 창을 열면 안 된다: 같은 세션이 두 개가 됨).
func closeWindows(wins []claudeSession) error {
	for _, w := range wins {
		mark := core.ProcMark(w.PID)
		err := closeWindow(w.PID)
		for end := time.Now().Add(closeWait); core.SameProc(w.PID, mark); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(end) {
				return errors.Join(fmt.Errorf("예전 창(pid %d)을 닫지 못해 새 창을 열지 않음 — 관리자 권한으로 연 창이면 직접 닫아야 함", w.PID), err)
			}
		}
	}
	return nil
}
