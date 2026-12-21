package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoginStalled(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	w := func(lines ...string) bool {
		_ = os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
		ok, _ := loginStalled(p)
		return ok
	}
	user := `{"type":"user","message":{"content":"해줘"}}`
	fail := `{"type":"assistant","timestamp":"2026-12-19T05:21:36.815Z","error":"authentication_failed","isApiErrorMessage":true,"apiErrorParams":{"login_expired":true},"message":{"content":[{"type":"text","text":"Login reached its time limit · Please run /login"}]}}`
	rate := `{"type":"assistant","error":"rate_limit","message":{"content":[{"type":"text","text":"API Error"}]}}`
	say := `{"type":"assistant","message":{"content":[{"type":"text","text":"끝"}]}}`
	sys := `{"type":"system","subtype":"away_summary"}`
	if !w(user, fail) || !w(user, fail, sys) || w(user, fail, user) || w(user, fail, user, say) || w(user, rate) || w(user, say) {
		t.Fatal("로그인 만료로 멈춤 판단")
	}
	w(user, fail)
	if _, at := loginStalled(p); at.Format("15:04:05") != "05:21:36" {
		t.Fatalf("멈춘 시각 %v", at)
	}
	if ended, _ := turnEnded(p); !ended {
		t.Fatal("오류로 끝난 응답도 끝난 턴")
	}
}

// 로그인 창은 한 번만: 띄운 뒤 loginPending 동안은 다시 띄우지 않고, 로그인을 마치면 다음 만료에 다시 띄운다
func TestOpenLoginOnce(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	n := 0
	old := launchLogin
	launchLogin = func() error { n++; return nil }
	defer func() { launchLogin = old }()
	s := &Server{}
	for i := 0; i < 3; i++ {
		opened, err := s.openLogin()
		if err != nil || opened != (i == 0) {
			t.Fatalf("%d: %v %v", i, opened, err)
		}
	}
	s.loginDone(false) // 창을 닫음 → 그래도 다시 띄우지 않음
	if opened, _ := s.openLogin(); opened || n != 1 {
		t.Fatal("실패 뒤에도 한 번만", n)
	}
	if !s.loginDoneAt().IsZero() {
		t.Fatal("로그인하지 않음")
	}
	s.loginDone(true)
	if s.loginDoneAt().IsZero() {
		t.Fatal("로그인 마침")
	}
	if opened, _ := s.openLogin(); !opened || n != 2 {
		t.Fatal("로그인을 마친 뒤 다음 만료에는 다시", n)
	}
	s.login.openedAt = time.Now().Add(-loginPending - time.Second)
	if opened, _ := s.openLogin(); !opened || n != 3 {
		t.Fatal("시간이 지나면 다시", n)
	}
}

// 사람이 직접 로그인해 로그인 정보 파일이 바뀌어도 로그인을 마친 것으로 본다
func TestLoginDoneAtCredentials(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	s := &Server{}
	_ = os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte("{}"), 0o600)
	if s.loginDoneAt().IsZero() {
		t.Fatal("파일 시각")
	}
}

func TestLoginResumePrompt(t *testing.T) {
	if strings.ContainsAny(loginResumePrompt, "\"'`\r\n%!^&|<>$;\\") || strings.HasPrefix(loginResumePrompt, "-") {
		t.Fatal(loginResumePrompt)
	}
}

func TestInterruptedAt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	w := func(lines ...string) bool {
		_ = os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
		_, ok := interruptedAt(p)
		return ok
	}
	user := `{"type":"user","timestamp":"2026-12-21T03:00:00Z","message":{"content":"해줘"}}`
	esc := `{"type":"user","timestamp":"2026-12-21T03:00:05Z","message":{"content":[{"type":"text","text":"[Request interrupted by user]"}]}}`
	escTool := `{"type":"user","timestamp":"2026-12-21T03:00:05Z","message":{"content":[{"type":"tool_result","content":"x"},{"type":"text","text":"[Request interrupted by user for tool use]"}]}}`
	say := `{"type":"assistant","timestamp":"2026-12-21T03:00:01Z","message":{"content":[{"type":"text","text":"끝"}]}}`
	if !w(user, say, esc) || !w(user, escTool) || w(user, say) || w(user, esc, user) {
		t.Fatal("Esc 중단 판단")
	}
	w(user, esc)
	if at, _ := interruptedAt(p); at.Format("15:04:05") != "03:00:05" {
		t.Fatalf("중단 시각 %v", at)
	}
}
