package server

import (
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"atalk/internal/core"
)

// 간단히 보기 요약: 긴 메시지만 줄에 넣어 만들고, 만든 요약은 저장해 다시 쓴다 (LLM 은 한 번만).
// 끄면 만들지 않고, 메시지가 지워지면(방 삭제) 요약도 지워진다.
func TestSummaries(t *testing.T) {
	s, err := New(Options{Root: t.TempDir(), MachineID: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var calls atomic.Int32
	s.summary.found = func(string) bool { return true }
	s.summary.run = func(kind, model, body string) (string, error) {
		if kind != "claude-code" || model != "haiku" {
			t.Errorf("엔진: %s %s", kind, model)
		}
		calls.Add(1)
		return "요약:" + string([]rune(body)[:5]), nil
	}
	h := s.routes()
	cwd := t.TempDir()
	if _, err := s.Core.Register(core.RegisterInput{Kind: "claude-code", SessionID: "h1", Cwd: &cwd}); err != nil {
		t.Fatal(err)
	}
	id := "claude-code_h1"
	if _, err := s.Core.CreateRoom(id, "r", "", 0); err != nil {
		t.Fatal(err)
	}
	long, err := s.Core.Post(id, "r", core.PostInput{Body: "윈도우입니다. " + strings.Repeat("로그 데이터 ", 40)})
	if err != nil {
		t.Fatal(err)
	}
	short, _ := s.Core.Post(id, "r", core.PostInput{Body: "짧은 말"})
	call := func(body string) map[string]any {
		r := httptest.NewRequest("POST", "/rooms/r/summaries", strings.NewReader(body))
		r.Header.Set("content-type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	req := `{"seqs":[` + strconv.Itoa(long.Seq) + `,` + strconv.Itoa(short.Seq) + `,9999]}`
	out := call(req)
	if p, _ := out["pending"].([]any); len(p) != 1 || p[0] != float64(long.Seq) {
		t.Fatalf("긴 메시지만 만드는 중이어야 함: %v", out)
	}
	var got map[string]any
	for i := 0; i < 100; i++ {
		out = call(req)
		if got, _ = out["summaries"].(map[string]any); len(got) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got[strconv.Itoa(long.Seq)] != "요약:윈도우입니" || len(got) != 1 {
		t.Fatalf("요약: %v", out)
	}
	call(req)
	if calls.Load() != 1 {
		t.Fatalf("저장한 요약을 다시 써야 함 (LLM %d번)", calls.Load())
	}
	// 끄면 만들지 않음
	off := false
	if _, err := s.Core.SetConfig(core.Config{Summarize: &off}); err != nil {
		t.Fatal(err)
	}
	if out := call(req); out["off"] != true {
		t.Fatalf("꺼짐: %v", out)
	}
	if _, err := s.Core.SetConfig(core.Config{}); err != nil {
		t.Fatal(err)
	}
	// 방을 지웠다가 휴지통에서 되살려도 옛 요약은 붙지 않음 (요약은 다시 만듦)
	if _, err := s.Core.DeleteRoom("r"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Core.RestoreRoom(s.Core.TrashList()[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, done, err := s.Core.SummaryInput("r", []int{long.Seq}); err != nil || len(done) != 0 {
		t.Fatalf("지운 방의 요약이 남음: %v %v", done, err)
	}
}
