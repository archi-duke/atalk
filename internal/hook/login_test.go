package hook

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"atalk/internal/client"
)

// StopFailure: 작업 중 표시를 풀고, 로그인 만료면 이 PC 의 데몬에 로그인 창을 부탁한 뒤 "🔑" 알림. 다른 오류면 알림 없음
func TestStopFailure(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	opened := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, r.URL.Path+" "+strings.TrimSpace(string(b)))
		o := opened
		mu.Unlock()
		if r.URL.Path == "/login/open" {
			_ = json.NewEncoder(w).Encode(map[string]any{"opened": o})
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	t.Setenv("ATALK_URL", srv.URL)
	c := client.New(srv.URL)
	got := func() string {
		mu.Lock()
		defer mu.Unlock()
		s := strings.Join(calls, "\n")
		calls = nil
		return s
	}

	stopFailure(c, "a1", Input{Error: "rate_limit"})
	if s := got(); !strings.Contains(s, "/agents/a1/activity {\"busy\":false}") || strings.Contains(s, "/login/open") || strings.Contains(s, "need-input") {
		t.Fatalf("다른 오류: %s", s)
	}
	stopFailure(c, "a1", Input{Error: "authentication_failed"})
	if s := got(); !strings.Contains(s, "/login/open") || !strings.Contains(s, "로그인 창을 띄웠습니다") {
		t.Fatalf("로그인 만료: %s", s)
	}
	mu.Lock()
	opened = false
	mu.Unlock()
	stopFailure(c, "a2", Input{Error: "authentication_failed"})
	if s := got(); !strings.Contains(s, "이미 로그인 창이 떠 있습니다") {
		t.Fatalf("이미 띄움: %s", s)
	}
}
