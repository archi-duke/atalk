package server

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"atalk/internal/core"
	"atalk/internal/daemon"
	"atalk/internal/procs"
)

// wakeWait 는 깨운 세션이 다시 등록(훅·플러그인)될 때까지 기다리는 시간. 그 뒤 창을 앞으로 가져온다.
const wakeWait = 60 * time.Second

// focusPid 는 그 프로세스의 터미널 창을 맨 앞으로 (도우미 프로세스 atalk focus-window).
func focusPid(pid int) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "focus-window", "--pid", strconv.Itoa(pid))
	daemon.HideCmd(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return &core.Error{Status: 409, Code: "focus_failed", Message: strings.TrimSpace(string(out))}
	}
	return nil
}

func (s *Server) wake(id string) (any, error) {
	c := s.Core
	v, err := c.GetAgent(id)
	if err != nil {
		return nil, err
	}
	if !v.Local {
		return nil, &core.Error{Status: 409, Code: "not_here", Message: "이 PC 의 에이전트만 깨울 수 있음 (다른 PC 는 그 PC 에서)"}
	}
	if v.Shared && v.Pid != nil && core.DefaultIsAlive(*v.Pid) {
		return nil, &core.Error{Status: 409, Code: "shared_server", Message: "이 Codex 세션은 공유 백그라운드 서버에서 실행 중이라 창을 찾을 수 없음 — codex --no-daemon 으로 열면 됨"}
	}
	if v.Kind == "claude-code" && !v.Headless { // 카드의 PID 가 예전 것이어도 그 세션의 창이 떠 있으면 새로 열지 않는다 (같은 세션이 두 개가 됨)
		if wins := sessionWindows(v, claudeSessions()); len(wins) > 0 {
			_ = c.SetPid(id, wins[0].PID)
			return map[string]any{"launched": false}, focusPid(wins[0].PID)
		}
	}
	if v.Pid != nil && v.Status != "offline" && (v.Kind != "claude-code" || (v.PidStart == "" && len(claudeSessions()) == 0)) && core.SameProc(*v.Pid, v.PidStart) { // 이미 떠 있음 → 창만 앞으로 (방에 있다가 꺼진 세션은 자리 비움이라 PID 로 확인)
		return map[string]any{"launched": false}, focusPid(*v.Pid)
	}
	if v.Cwd == nil || *v.Cwd == "" {
		return nil, &core.Error{Status: 409, Code: "no_cwd", Message: "작업 폴더를 몰라 다시 띄울 수 없음"}
	}
	if st, err := os.Stat(*v.Cwd); err != nil || !st.IsDir() {
		return nil, &core.Error{Status: 409, Code: "no_cwd", Message: "작업 폴더가 없음: " + *v.Cwd}
	}
	argv, err := procs.ResumeCommand(v.Kind, v.SessionID)
	if err != nil {
		return nil, &core.Error{Status: 409, Code: "wake_unsupported", Message: err.Error()}
	}
	argv = s.withWakeMode(v, argv)
	before := 0
	if v.Pid != nil {
		before = *v.Pid
	}
	if err := procs.LaunchTerminal(*v.Cwd, argv); err != nil {
		return nil, &core.Error{Status: 500, Code: "launch_failed", Message: "터미널을 열 수 없음: " + err.Error()}
	}
	// 세션이 다시 등록되면(새 PID) 그 창을 앞으로. 새 창은 보통 이미 앞에 있지만, 백그라운드 데몬이 연 창은
	// Windows 가 앞으로 못 오게 막을 때가 있어 한 번 더 올린다.
	go func() {
		for deadline := time.Now().Add(wakeWait); time.Now().Before(deadline); time.Sleep(time.Second) {
			if a, err := c.GetAgent(id); err == nil && a.Pid != nil && (*a.Pid != before || a.PidStart != v.PidStart) && a.Status != "offline" {
				time.Sleep(500 * time.Millisecond)
				_ = focusPid(*a.Pid)
				return
			}
		}
	}()
	return map[string]any{"launched": true, "command": strings.Join(argv, " ")}, nil
}

// withWakeMode 는 Claude Code 를 다시 여는 명령에 권한 모드를 붙인다: 설정(wake_permission_mode)이 있으면 그것,
// 없으면 그 세션이 마지막으로 쓰던 모드 (bypassPermissions 로 일하던 세션이 기본 모드로 돌아와 허가를 묻고 멈추지 않게).
func (s *Server) withWakeMode(v core.AgentView, argv []string) []string {
	if v.Kind != "claude-code" {
		return argv
	}
	var m string
	if s.Core != nil {
		if cfg, err := s.Core.GetConfig(); err == nil {
			m = cfg.WakePermissionMode
		}
	}
	if m == "" {
		m = lastPermissionMode(v.SessionID)
	}
	return addPermissionMode(argv, m)
}

// addPermissionMode: claude 명령 바로 뒤에 --permission-mode 를 넣는다 (기본 모드면 붙이지 않음).
func addPermissionMode(argv []string, mode string) []string {
	if mode == "" || mode == "default" || len(argv) == 0 || !slices.Contains(core.HeadlessModes, mode) {
		return argv
	}
	return append([]string{argv[0], "--permission-mode", mode}, argv[1:]...)
}
