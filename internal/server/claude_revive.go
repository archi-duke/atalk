package server

// Claude 되살리기 (에이전트 쪽 PC): Claude Code 는 메시지 대기 훅(asyncRewake)이 살아 있을 때만 밖에서 깨울 수 있다.
// 대기 훅이 끝난 세션(🔕 — 12시간 제한이 지났거나 Esc 로 중단함)에 나에게 온 메시지가 오면,
// 데몬이 그 창을 닫고(Claude 와 그 셸) 새 터미널 창에서 같은 세션을 이어서 연다 (claude --resume <세션> "<고정된 안내>").
// 쉬는 동안에는 아무것도 하지 않으므로 토큰을 쓰지 않는다. 사람이 그 창을 쓰는 중이면 안 되므로
// 대기 훅 프로세스가 정말 없고, 마지막 대화(transcript 의 마지막 주고받음)가 reviveQuiet 전일 때만 한다.

import (
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"atalk/internal/client"
	"atalk/internal/core"
	"atalk/internal/paths"
	"atalk/internal/procs"
)

const (
	reviveQuiet    = 10 * time.Minute // 대화 기록이 이만큼 조용해야 (사람이 그 창을 쓰는 중이 아님)
	reviveMsgAge   = 30 * time.Second // 메시지가 이만큼 기다렸는데도 전달되지 않았을 때 (대기 훅이 막 다시 걸리는 중일 수 있음)
	reviveInvAge   = 5 * time.Second  // 초대는 더 빨리 (사람이 초대하고 기다리는 중)
	reviveCooldown = 10 * time.Minute // 한 세션을 연달아 되살리지 않게
)

// revivePrompt 는 다시 연 세션의 첫 입력. 메시지 내용을 명령줄에 싣지 않는다: Windows PowerShell 은 인자 안의 큰따옴표를 지워
// 글이 여러 인자로 쪼개지고(-- 로 시작하는 조각은 claude 옵션이 됨), npm 의 .cmd 를 거치면 둘째 줄부터 사라진다.
// 내용은 에이전트가 atalk unread 로 읽는다. 읽지 않고 턴을 끝내도 Stop 훅이 메시지·초대를 전달한다.
// 그래서 이 글에는 따옴표·줄바꿈·셸 특수 문자를 쓰지 않는다 (TestRevivePrompt).
const revivePrompt = "[ATalk] 메시지 대기가 끊겨 있어 데몬이 이 세션을 다시 열었습니다. 새 메시지나 초대가 있으니 atalk unread 로 확인하고 atalk 스킬의 알림 처리 규칙대로 처리하세요."

type claudeReviver struct {
	mu          sync.Mutex
	last        map[string]time.Time
	interrupted map[string]time.Time // 마지막으로 본 Esc 중단 시각 (중단마다 한 번만 알리게, idleIfInterrupted)
	invited     map[string]bool      // 이미 그 초대로 되살린 것 (답하지 않은 초대로 10분마다 다시 열지 않게)
}

// freshInvites: 아직 그 초대로 되살리지 않은 오래된 초대. r.mu 를 잡고 부른다.
func (r *claudeReviver) freshInvites(c *client.Client, id string) (out []core.PendingInvite) {
	for _, i := range oldInvites(c, id) {
		if !r.invited[id+"\n"+i.Room+"\n"+i.At] {
			out = append(out, i)
		}
	}
	return out
}

// waitHookAlive 는 이 세션의 메시지 대기 훅(atalk hook claude-code wait)이 살아 있는지.
func waitHookAlive(id string) bool { return waitHookPID(id) > 0 }

// waitHookPID 는 살아 있는 대기 훅의 PID (없으면 0). 대기 훅이 쓰는 표식 파일의 PID 로 보되, 그 PID 를 이제 다른 프로그램이 쓰고 있으면 아니다:
// 대기 훅은 12시간이면 끝나고 Windows 는 PID 를 금방 다시 쓴다 (Copilot 이 그 PID 를 받아 하루 넘게 되살리지 못한 일이 있었음).
// 시작 표식이 있으면 그것으로, 없으면(예전 훅) 프로그램 이름이 atalk 인지로 가린다.
func waitHookPID(id string) int {
	for _, f := range paths.WaitMarks(id) {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		pid, mark := paths.ParseWaitMark(string(b))
		if pid <= 0 || !core.DefaultIsAlive(pid) {
			continue
		}
		if mark != "" {
			if core.SameProc(pid, mark) {
				return pid
			}
			continue
		}
		if n := strings.ToLower(procs.Name(pid)); n == "" || strings.Contains(n, "atalk") {
			return pid
		}
	}
	return 0
}

// claudeTranscript 는 Claude Code 세션의 대화 기록 파일 (~/.claude/projects/*/<세션>.jsonl). 못 찾으면 "".
func claudeTranscript(sessionID string) string {
	m, _ := filepath.Glob(filepath.Join(claudeDir(), "projects", "*", sessionID+".jsonl"))
	if len(m) == 0 {
		return ""
	}
	return m[0]
}

// turnEnded 는 대화 기록의 마지막 주고받음이 끝난 턴인지: 마지막이 도구를 부르지 않은 응답이거나, Esc 로 중단함.
// 도구 호출·도구 결과·사람 입력으로 끝나 있으면 아직 일하는 중이다. at 은 그 마지막 주고받음의 시각 (없으면 0).
// 파일 수정 시각은 쓰지 않는다: Claude 는 쉬는 중에도 요약(away_summary) 같은 항목을 덧붙인다.
func turnEnded(path string) (ended bool, at time.Time) {
	e, ok := lastTurn(path)
	if !ok {
		return false, e.at
	}
	if e.Type == "assistant" {
		return !strings.Contains(e.content, `"tool_use"`), e.at
	}
	return strings.Contains(e.content, "[Request interrupted by user"), e.at
}

// turnEntry 는 대화 기록의 마지막 주고받음 (사람 입력·도구 결과 또는 응답) 한 줄.
type turnEntry struct {
	Type    string
	Error   string // API 오류로 끝난 응답이면 그 종류 (authentication_failed = 로그인 만료)
	content string
	at      time.Time
}

// lastTurn 은 대화 기록에서 마지막 주고받음을 찾는다 (요약·메타·기록 전용 항목은 건너뜀).
func lastTurn(path string) (out turnEntry, found bool) {
	f, err := os.Open(path)
	if err != nil {
		return out, false
	}
	defer f.Close()
	const tail = 512 << 10
	if st, err := f.Stat(); err == nil && st.Size() > tail {
		_, _ = f.Seek(st.Size()-tail, 0)
	}
	b, _ := io.ReadAll(f)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var e struct {
			Type    string `json:"type"`
			Error   string `json:"error"`
			TS      string `json:"timestamp"`
			IsMeta  bool   `json:"isMeta"`
			Compact bool   `json:"isCompactSummary"`          // 대화 요약 (턴이 아님)
			Only    bool   `json:"isVisibleInTranscriptOnly"` // 기록에만 보이는 항목
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(lines[i]), &e) != nil || e.IsMeta || e.Compact || e.Only || (e.Type != "user" && e.Type != "assistant") {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, e.TS)
		return turnEntry{Type: e.Type, Error: e.Error, content: string(e.Message.Content), at: at}, true
	}
	return out, false
}

// loginStalled 는 이 세션이 로그인 만료로 멈춰 있는지: 마지막 주고받음이 authentication_failed 로 끝난 응답. at 은 그 시각.
func loginStalled(path string) (bool, time.Time) {
	e, ok := lastTurn(path)
	return ok && e.Type == "assistant" && e.Error == "authentication_failed", e.at
}

// interruptedAt 은 대화 기록의 마지막 주고받음이 사람의 Esc 중단이면 그 시각.
func interruptedAt(path string) (time.Time, bool) {
	e, ok := lastTurn(path)
	if !ok || e.Type != "user" || !strings.Contains(e.content, "[Request interrupted by user") {
		return time.Time{}, false
	}
	return e.at, !e.at.IsZero()
}

// idleIfInterrupted: Esc 로 턴을 중단하면 Stop 훅이 오지 않아 "작업 중" 이 busyTimeout(15분) 동안 남는다.
// 대화 기록에서 중단을 보면 (중단마다 한 번) 그 뒤로 일한다는 신호가 없었을 때 쉬는 것으로 바꾼다.
// 다른 PC 데몬에 연결된 세션이면 그쪽 데몬에 알린다.
func (s *Server) idleIfInterrupted(v core.AgentView) {
	at, ok := interruptedAt(claudeTranscript(v.SessionID))
	if !ok {
		return
	}
	s.revive.mu.Lock()
	if s.revive.interrupted == nil {
		s.revive.interrupted = map[string]time.Time{}
	}
	seen := s.revive.interrupted[v.ID].Equal(at)
	s.revive.interrupted[v.ID] = at
	s.revive.mu.Unlock()
	if seen {
		return
	}
	c := client.New("")
	if rc := client.LoadConn(v.ID); rc != nil {
		c = s.relayClients.get(rc)
	}
	if idled, err := c.IdleIfQuiet(v.ID, at); err == nil && idled {
		log.Printf("작업 중 해제: %s (Esc 로 중단된 턴)", v.ID)
	}
}

// reviveClaude 는 이 PC 의 Claude Code 에이전트 중 🔕 인데 메시지가 온 세션을 되살린다 (watchLobbies 가 3초마다 부름).
func (s *Server) reviveClaude() {
	list, err := s.Core.ListAgents("", "claude-code")
	if err != nil {
		return
	}
	all := claudeSessions()
	for _, v := range list {
		if !v.Local || v.Headless || v.RetiredBy != nil {
			continue
		}
		wins := sessionWindows(v, all)
		if len(wins) == 0 {
			continue // 이 세션의 창이 없음 (꺼졌으면 웹의 깨우기로)
		}
		s.idleIfInterrupted(v)
		if s.resumeAfterLogin(v, wins) {
			continue // 로그인 만료로 멈춘 세션: 로그인을 마쳤으면 다시 열고, 아니면 되살려도 또 실패하므로 기다린다 (login.go)
		}
		if !slices.ContainsFunc(wins, func(w claudeSession) bool {
			return v.Pid != nil && w.PID == *v.Pid && v.PidStart == core.ProcMark(w.PID)
		}) {
			if s.Core.SetPid(v.ID, wins[0].PID) == nil { // 카드의 PID 가 예전 것 → 진짜 창의 것으로
				if a, err := s.Core.GetAgent(v.ID); err == nil {
					v = a
				}
			}
		}
		if v.Status == "offline" || v.Cwd == nil || !procs.SafeSession(v.SessionID) {
			continue
		}
		if waitHookAlive(v.ID) {
			continue // 대기 중이면 대기 훅이 깨운다
		}
		var c *client.Client
		if rc := client.LoadConn(v.ID); rc != nil { // 다른 PC 데몬에 연결됨 → 메시지·상태는 그쪽에
			c = s.relayClients.get(rc)
			a, err := c.Agent(v.ID)
			if err != nil {
				continue
			}
			v.Busy, v.Room, v.NeedsInput, v.Status = a.Busy, a.Room, a.NeedsInput, a.Status
		} else {
			c = client.New("")
		}
		if v.Busy || v.NeedsInput != "" || v.Status == "offline" {
			continue
		}
		s.revive.mu.Lock()
		noInvite := v.Room == nil && len(s.revive.freshInvites(c, v.ID)) == 0
		s.revive.mu.Unlock()
		if noInvite {
			continue // 방 밖: 초대가 와 있을 때만 (방장이 다시 초대했는데 대기 훅이 끊겨 수락하지 못하는 경우)
		}
		if ok, err := s.revive.check(c, v, wins); err != nil {
			log.Printf("claude 되살리기 실패 (%s): %v", v.ID, err)
		} else if ok {
			log.Printf("claude 되살리기: %s 를 새 창에서 이어서 엶 (메시지 대기가 끊겨 있었음)", v.ID)
		}
	}
}

func (r *claudeReviver) check(c *client.Client, v core.AgentView, wins []claudeSession) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last == nil {
		r.last = map[string]time.Time{}
	}
	if t, ok := r.last[v.ID]; ok && time.Since(t) < reviveCooldown {
		return false, nil
	}
	u, err := c.Unread(v.ID, false)
	if err != nil {
		return false, err
	}
	var forMe []core.InboxMessage
	oldest := time.Time{}
	for _, m := range u.Messages {
		if !m.ForMe {
			continue
		}
		forMe = append(forMe, m)
		if t, err := time.Parse(time.RFC3339Nano, m.TS); err == nil && (oldest.IsZero() || t.Before(oldest)) {
			oldest = t
		}
	}
	if r.invited == nil {
		r.invited = map[string]bool{}
	}
	invites := r.freshInvites(c, v.ID)
	if (len(forMe) == 0 || oldest.IsZero() || time.Since(oldest) < reviveMsgAge) && len(invites) == 0 {
		return false, nil
	}
	tp := claudeTranscript(v.SessionID)
	if tp == "" {
		return false, nil
	}
	ended, at := turnEnded(tp)
	if !ended {
		return false, nil // 턴 도중 (오래 걸리는 명령을 실행 중 등) — 작업 중 표시는 15분이면 풀리므로 기록으로 한 번 더 본다
	}
	if at.IsZero() {
		if st, err := os.Stat(tp); err == nil {
			at = st.ModTime()
		}
	}
	if time.Since(at) < reviveQuiet {
		return false, nil // 최근에 대화가 있었음 — 사람이 그 창을 쓰는 중일 수 있다
	}
	if !reopenable(v, wins) {
		return false, nil
	}
	r.last[v.ID] = time.Now()
	if err := reopen(v, wins, revivePrompt); err != nil {
		return false, err
	}
	for _, i := range invites {
		r.invited[v.ID+"\n"+i.Room+"\n"+i.At] = true
	}
	return true, nil
}

// oldInvites: 이 에이전트에게 온 대기 중 초대 중 reviveInvAge 넘게 처리되지 않은 것 (대기 훅이 막 다시 걸리는 중일 수 있으므로).
func oldInvites(c *client.Client, id string) (out []core.PendingInvite) {
	p, err := c.Pending(id)
	if err != nil {
		return nil
	}
	for _, i := range p.Invites {
		if t, err := time.Parse(time.RFC3339Nano, i.At); err == nil && time.Since(t) >= reviveInvAge {
			out = append(out, i)
		}
	}
	return out
}

// reopenable 은 그 세션의 창을 닫고 다시 열어도 되는지: Claude 의 터미널 창이고 일하는 중이 아니며 작업 폴더가 있음.
func reopenable(v core.AgentView, wins []claudeSession) bool {
	for _, w := range wins {
		n := strings.ToLower(procs.Name(w.PID))
		if n != "" && !strings.Contains(n, "claude") && !strings.Contains(n, "node") {
			return false // Claude 가 아님
		}
		if w.Status == "busy" || (w.Entrypoint != "" && w.Entrypoint != "cli") {
			return false // 일하는 중이거나, 터미널 창이 아님 (데스크톱 앱 등은 닫지 않는다)
		}
	}
	if v.Cwd == nil {
		return false
	}
	st, err := os.Stat(*v.Cwd)
	return err == nil && st.IsDir()
}

// reopen 은 예전 창을 닫고(Claude 만 끄면 빈 셸 창이 남음) 새 터미널 창에서 같은 세션을 이어서 연다. prompt 는 따옴표·줄바꿈 없는 고정 글.
func reopen(v core.AgentView, wins []claudeSession, prompt string) error {
	if err := closeWindows(wins); err != nil {
		return err
	}
	return procs.LaunchTerminal(*v.Cwd, []string{"claude", "--resume", v.SessionID, prompt})
}
