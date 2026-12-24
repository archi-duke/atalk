package server

// 재부팅 복구: 재부팅 전에 이 PC 에 떠 있던 에이전트 세션 창을, 데몬이 다시 뜰 때(로그인 시 자동 시작) 그대로 다시 연다.
// - 기억: 살아 있는 세션(창이 있는 이 PC 의 Claude Code·Codex·opencode)을 restore.json 에 계속 적어 둔다.
//   꺼진 세션은 restoreDeadAfter 가 지나면 뺀다 (/exit·창 닫기 등. 재부팅이면 그 전에 데몬도 함께 꺼지므로 남는다).
// - 알아보기: 저장해 둔 OS 부팅 시각과 지금 부팅 시각이 다르면 재부팅 (데몬만 다시 띄운 배포 등은 되살리지 않는다).
// - 되살리기: 깨우기(wake)와 같은 길 — 작업 폴더에서 그 세션을 쓰던 권한 모드로 다시 열고, 방은 카드에 기억된 방으로 스스로 돌아간다.
//   설정 restore: ask(기본) = 화면에 목록과 "다시 열기" 버튼, on = 바로, off = 안 함.

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"atalk/internal/core"
	"atalk/internal/procs"
)

const (
	restoreEvery     = 30 * time.Second
	restoreDeadAfter = 3 * time.Minute // 이보다 오래 꺼져 있던 세션은 재부팅 때문이 아님 (창을 닫음)
	restoreBootSkew  = 2 * time.Minute // 부팅 시각 계산이 흔들리는 폭
	restoreMax       = 12              // 한 번에 다시 여는 창 수 상한
	restoreGap       = 3 * time.Second // 창 사이 간격
)

type restoreEntry struct {
	Agent string `json:"agent"`
	Name  string `json:"name"`
	Cwd   string `json:"cwd,omitempty"`
	Seen  string `json:"seen"` // 마지막으로 살아 있던 때
}

type restoreFile struct {
	Boot     string         `json:"boot"`
	Sessions []restoreEntry `json:"sessions"`
}

type restoreResult struct {
	At     string   `json:"at"`
	Opened []string `json:"opened"`
	Failed []string `json:"failed"`
}

type restoreState struct {
	mu      sync.Mutex
	pending []restoreEntry // 재부팅 뒤 다시 열 후보 (ask: 사람 확인 대기)
	running bool
	last    *restoreResult
}

func (s *Server) restorePath() string { return filepath.Join(s.Core.Root, "restore.json") }

// restorable: 창으로 다시 열 수 있는 이 PC 의 세션인지 (숨김은 데몬이 턴마다 돌리므로 뺀다).
func restorable(v core.AgentView) bool {
	return v.Local && !v.Headless && v.Cwd != nil && *v.Cwd != "" && procs.SafeSession(v.SessionID) &&
		(v.Kind == "claude-code" || v.Kind == "codex" || v.Kind == "opencode")
}

// agentProcName: 에이전트 창의 프로세스 이름 (Claude Code·Codex·opencode, 또는 그것을 돌리는 node·bun).
var agentProcName = regexp.MustCompile(`(?i)^(claude|codex|opencode|node|bun)(\.exe)?$`)

// agentAlive: 카드의 프로세스가 살아 있는지. 시작 시각 표식이 없는 예전 카드는 재부팅 뒤 같은 PID 를
// 다른 프로그램(svchost 등)이 쓸 수 있어, 프로세스 이름도 에이전트의 것인지 본다.
func agentAlive(v core.AgentView) bool {
	if v.Pid == nil || v.Status == "offline" || !core.SameProc(*v.Pid, v.PidStart) {
		return false
	}
	return v.PidStart != "" || agentProcName.MatchString(procs.Name(*v.Pid))
}

// liveSession: 기억할 만한 살아 있는 세션. Claude 는 대화 기록이 있어야 --resume 으로 다시 열 수 있다 —
// 같은 창(PID)을 가리키는 예전 세션 카드(기록 없음)가 진짜 세션 대신 남지 않게, 같은 PID 를 고르기 전에 걸러 낸다.
func liveSession(v core.AgentView) bool {
	return agentAlive(v) && (v.Kind != "claude-code" || claudeTranscript(v.SessionID) != "")
}

// nextRestoreList 는 지금 카드들로 기억할 목록을 새로 만든다 (prev 에서 아직 오래되지 않은 꺼진 세션은 남긴다).
func nextRestoreList(prev []restoreEntry, agents []core.AgentView, alive func(core.AgentView) bool, now time.Time) []restoreEntry {
	byID := map[string]core.AgentView{}
	for _, a := range agents {
		byID[a.ID] = a
	}
	var out []restoreEntry
	seen := map[string]bool{}
	byPid := map[int]int{} // 같은 창(PID)을 가리키는 카드가 여럿이면 (예전 세션 카드가 남음) 가장 최근에 갱신된 것 하나만
	for _, a := range agents {
		if !restorable(a) || !alive(a) {
			continue
		}
		e := restoreEntry{Agent: a.ID, Name: a.Name, Cwd: *a.Cwd, Seen: now.UTC().Format(time.RFC3339)}
		pid := 0
		if a.Pid != nil {
			pid = *a.Pid
		}
		if i, dup := byPid[pid]; dup && pid > 0 {
			if byID[out[i].Agent].UpdatedAt >= a.UpdatedAt {
				continue
			}
			delete(seen, out[i].Agent)
			out[i] = e
		} else {
			byPid[pid] = len(out)
			out = append(out, e)
		}
		seen[a.ID] = true
	}
	for _, e := range prev {
		a, ok := byID[e.Agent]
		if seen[e.Agent] || !ok || !restorable(a) {
			continue
		}
		if t, err := time.Parse(time.RFC3339, e.Seen); err == nil && now.Sub(t) <= restoreDeadAfter {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(x, y restoreEntry) int { return strings.Compare(x.Agent, y.Agent) })
	return out
}

// rebooted: 저장해 둔 부팅 시각과 지금이 다른지.
func rebooted(saved string, boot time.Time) bool {
	t, err := time.Parse(time.RFC3339, saved)
	if err != nil {
		return false
	}
	d := boot.Sub(t)
	return d > restoreBootSkew || d < -restoreBootSkew
}

// watchRestore 는 데몬이 떠 있는 동안 목록을 적고, 시작할 때 재부팅이었으면 되살린다 (실제 데몬에서만).
func (s *Server) watchRestore(stop <-chan struct{}) {
	boot, err := procs.BootTime()
	if err != nil {
		log.Printf("재부팅 복구 끔: 부팅 시각을 모름: %v", err)
		return
	}
	var f restoreFile
	if b, err := os.ReadFile(s.restorePath()); err == nil {
		_ = json.Unmarshal(b, &f)
	}
	if rebooted(f.Boot, boot) && len(f.Sessions) > 0 {
		s.startRestore(f.Sessions)
	}
	list := f.Sessions
	write := func() {
		agents, err := s.Core.ListAgents("", "")
		if err != nil {
			return
		}
		next := nextRestoreList(list, agents, liveSession, time.Now())
		nf := restoreFile{Boot: boot.UTC().Format(time.RFC3339), Sessions: next}
		if nf.Boot == f.Boot && slices.Equal(next, list) {
			return
		}
		b, _ := json.MarshalIndent(nf, "", "  ")
		tmp := s.restorePath() + ".tmp"
		if os.WriteFile(tmp, b, 0o600) == nil && os.Rename(tmp, s.restorePath()) == nil {
			f, list = nf, next
		}
	}
	// 되살릴 후보가 있으면 첫 기록은 한 바퀴 뒤로 (아직 다시 열리지 않은 세션이 목록에서 빠져도 후보는 따로 들고 있다)
	t := time.NewTicker(restoreEvery)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			write()
		case <-stop:
			return
		}
	}
}

// startRestore 는 재부팅 전 목록에서 되살릴 후보를 고르고, 설정대로 바로 열거나 확인을 기다린다.
func (s *Server) startRestore(prev []restoreEntry) {
	cands := s.restoreCandidates(prev)
	if len(cands) == 0 {
		return
	}
	cfg, _ := s.Core.GetConfig()
	switch cfg.Restore {
	case "off":
		log.Printf("재부팅 복구: 후보 %d개 (restore off — 열지 않음)", len(cands))
	case "on":
		log.Printf("재부팅 복구: %d개 다시 여는 중", len(cands))
		s.rs.mu.Lock()
		s.rs.pending = cands
		s.rs.mu.Unlock()
		go func() { time.Sleep(10 * time.Second); s.runRestore() }() // 로그인 직후 터미널이 준비되도록 잠깐 기다림
	default:
		log.Printf("재부팅 복구: 후보 %d개 — 화면에서 확인 대기", len(cands))
		s.rs.mu.Lock()
		s.rs.pending = cands
		s.rs.mu.Unlock()
	}
}

// restoreCandidates: 아직 꺼져 있고 다시 열 수 있는 것만, 상한까지.
func (s *Server) restoreCandidates(prev []restoreEntry) []restoreEntry {
	var out []restoreEntry
	for _, e := range prev {
		v, err := s.Core.GetAgent(e.Agent)
		if err != nil || !restorable(v) || agentAlive(v) {
			continue
		}
		if v.Kind == "claude-code" && claudeTranscript(v.SessionID) == "" { // 대화 기록이 없는 세션은 --resume 으로 열 수 없음
			continue
		}
		if st, err := os.Stat(*v.Cwd); err != nil || !st.IsDir() {
			continue
		}
		e.Name = v.Name
		out = append(out, e)
		if len(out) == restoreMax {
			break
		}
	}
	return out
}

// runRestore 는 후보를 차례로 깨운다 (wake: 작업 폴더·권한 모드·방 복귀).
func (s *Server) runRestore() *restoreResult {
	s.rs.mu.Lock()
	if s.rs.running {
		s.rs.mu.Unlock()
		return nil
	}
	cands := s.rs.pending
	s.rs.pending, s.rs.running = nil, true
	s.rs.mu.Unlock()
	res := &restoreResult{At: time.Now().UTC().Format(time.RFC3339), Opened: []string{}, Failed: []string{}}
	for i, e := range cands {
		if i > 0 {
			time.Sleep(restoreGap)
		}
		if _, err := s.wake(e.Agent); err != nil {
			res.Failed = append(res.Failed, e.Name+": "+err.Error())
		} else {
			res.Opened = append(res.Opened, e.Name)
		}
	}
	log.Printf("재부팅 복구: 다시 엶 %d, 실패 %d %v", len(res.Opened), len(res.Failed), res.Failed)
	s.rs.mu.Lock()
	s.rs.running, s.rs.last = false, res
	s.rs.mu.Unlock()
	return res
}

// restoreStatus: 화면·CLI 용 (후보·진행 중·마지막 결과).
func (s *Server) restoreStatus() map[string]any {
	s.rs.mu.Lock()
	defer s.rs.mu.Unlock()
	p := s.rs.pending
	if p == nil {
		p = []restoreEntry{}
	}
	return map[string]any{"pending": p, "running": s.rs.running, "last": s.rs.last}
}
