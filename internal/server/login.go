package server

// Claude 로그인 만료 (에이전트 쪽 PC): Claude Code 의 로그인이 만료되면 턴이 API 오류(authentication_failed)로 끝나고
// StopFailure 훅이 불린다. 훅은 대화방에 "🔑 로그인 필요" 를 알리고 이 PC 의 데몬에 로그인 창을 부탁한다 (POST /login/open).
//
//   - 로그인 창(새 터미널 창의 atalk login-run → claude auth login → 브라우저)은 한 번만 띄운다.
//     같은 PC 의 세션들은 로그인 정보를 함께 쓰므로, 여러 세션이 함께 만료돼도 창은 하나. 띄운 뒤 loginPending 동안은
//     다시 띄우지 않는다 (로그인을 마치거나 그 시간이 지나야 다음 만료에 다시 띄움).
//   - 로그인을 마치면(login-run 이 POST /login/done, 또는 사람이 직접 로그인해 로그인 정보 파일이 바뀜)
//     로그인 만료로 멈춰 있던 세션을 새 창에서 이어서 연다 (reviveClaude → resumeAfterLogin).
//   - 로그인 링크·코드는 대화방이나 다른 에이전트를 거치지 않는다. 브라우저는 그 PC 에서만 열린다.

import (
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"atalk/internal/core"
	"atalk/internal/procs"
)

const (
	loginPending = 15 * time.Minute // 로그인 창을 띄운 뒤 이 시간 동안은 다시 띄우지 않는다
	loginSettle  = 5 * time.Second  // 로그인을 마친 뒤 로그인 정보가 저장될 때까지 잠깐 기다렸다가 다시 연다
	// loginResumePrompt 는 로그인 뒤 다시 연 세션의 첫 입력 (따옴표·줄바꿈·셸 특수 문자 없이 — revivePrompt 와 같은 이유)
	loginResumePrompt = "[ATalk] Claude 로그인이 만료되어 멈춰 있던 세션을 로그인 뒤 데몬이 다시 열었습니다. 멈추기 전에 하던 일을 이어서 하고, atalk unread 로 온 메시지도 확인하세요."
)

type loginState struct {
	mu       sync.Mutex
	openedAt time.Time // 로그인 창을 띄운 시각 (로그인을 마치면 지움)
	doneAt   time.Time // 마지막으로 로그인을 마친 시각 (login-run 의 알림)
}

// launchLogin 은 새 터미널 창에서 atalk login-run 을 연다 (시험에서 바꿔 끼움).
var launchLogin = func() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	return procs.LaunchTerminal(home, []string{exe, "login-run"})
}

// openLogin 은 로그인 창을 띄운다. 이미 띄워 둔 창이 있으면(loginPending 안) 띄우지 않고 false.
func (s *Server) openLogin() (bool, error) {
	s.login.mu.Lock()
	defer s.login.mu.Unlock()
	if !s.login.openedAt.IsZero() && time.Since(s.login.openedAt) < loginPending {
		return false, nil
	}
	if err := launchLogin(); err != nil {
		return false, err
	}
	s.login.openedAt = time.Now()
	log.Printf("claude 로그인 만료: 로그인 창을 띄움")
	return true, nil
}

// loginDone 은 login-run 이 끝났음을 받는다. 성공이면 멈춘 세션을 다시 열 수 있게 하고, 다음 만료에 창을 다시 띄울 수 있게 한다.
// 실패(창을 닫음 등)면 loginPending 이 지날 때까지 다시 띄우지 않는다.
func (s *Server) loginDone(ok bool) {
	s.login.mu.Lock()
	defer s.login.mu.Unlock()
	if ok {
		s.login.doneAt, s.login.openedAt = time.Now(), time.Time{}
	}
	log.Printf("claude 로그인 창 끝남 (성공 %v)", ok)
}

// loginDoneAt 은 마지막으로 로그인을 마친 시각: login-run 의 알림, 또는 로그인 정보 파일이 바뀐 시각 (사람이 /login 을 직접 함).
// macOS 는 로그인 정보를 키체인에 두므로 파일이 없을 수 있다 — 그때는 login-run 의 알림만 쓴다.
func (s *Server) loginDoneAt() time.Time {
	s.login.mu.Lock()
	t := s.login.doneAt
	s.login.mu.Unlock()
	if st, err := os.Stat(filepath.Join(claudeDir(), ".credentials.json")); err == nil && st.ModTime().After(t) {
		t = st.ModTime()
	}
	return t
}

// resumeAfterLogin 은 로그인 만료로 멈춘 세션이면 true. 그 뒤에 로그인을 마쳤으면 그 세션을 새 창에서 이어서 연다.
// 로그인 전이면 아무것도 하지 않는다 (메시지가 와서 되살려도 또 같은 오류로 멈추므로).
func (s *Server) resumeAfterLogin(v core.AgentView, wins []claudeSession) bool {
	tp := claudeTranscript(v.SessionID)
	if tp == "" {
		return false
	}
	stalled, at := loginStalled(tp)
	if !stalled {
		return false
	}
	done := s.loginDoneAt()
	if done.IsZero() || !done.After(at) || time.Since(done) < loginSettle {
		return true
	}
	if v.Status == "offline" || v.Cwd == nil || !procs.SafeSession(v.SessionID) || !reopenable(v, wins) {
		return true
	}
	s.revive.mu.Lock()
	defer s.revive.mu.Unlock()
	if s.revive.last == nil {
		s.revive.last = map[string]time.Time{}
	}
	if t, ok := s.revive.last[v.ID]; ok && time.Since(t) < reviveCooldown {
		return true
	}
	s.revive.last[v.ID] = time.Now()
	if err := reopen(v, wins, loginResumePrompt); err != nil {
		log.Printf("로그인 뒤 다시 열기 실패 (%s): %v", v.ID, err)
	} else {
		log.Printf("로그인 뒤 다시 열기: %s 를 새 창에서 이어서 엶 (로그인 만료로 멈춰 있었음)", v.ID)
	}
	return true
}
