package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"atalk/internal/core"
)

// 헤드리스 허가 요청: 확인 카드가 뜨고(Approval 표시), 웹에서 허용하면 기다리던 요청이 allow 로 끝난다.
func TestApproval(t *testing.T) {
	s, err := New(Options{Root: t.TempDir(), MachineID: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := s.routes()
	cwd := t.TempDir()
	if _, err := s.Core.Register(core.RegisterInput{Kind: "claude-code", SessionID: "h1", Cwd: &cwd}); err != nil {
		t.Fatal(err)
	}
	id := "claude-code_h1"
	call := func(path, body string) map[string]any {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("content-type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	done := make(chan map[string]any, 1)
	go func() { done <- call("/approval", `{"agent":"`+id+`","text":"Bash 실행 허가: go test"}`) }()
	for i := 0; i < 100; i++ {
		if v, _ := s.Core.GetAgent(id); v.Approval {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if v, _ := s.Core.GetAgent(id); !v.Approval || v.NeedsInput == "" {
		t.Fatalf("허가 요청 표시: %+v", v)
	}
	if out := call("/agents/"+id+"/approval", `{"allow":true}`); out["ok"] != true {
		t.Fatalf("답: %v", out)
	}
	select {
	case out := <-done:
		if out["allow"] != true || out["decided"] != true {
			t.Fatalf("허용이어야 함: %v", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("답을 받지 못함")
	}
	if v, _ := s.Core.GetAgent(id); v.Approval || v.NeedsInput != "" {
		t.Fatalf("끝나면 표시가 풀려야 함: %+v", v)
	}
	if out := call("/agents/"+id+"/approval", `{"allow":true}`); out["ok"] == true {
		t.Fatal("기다리는 요청이 없으면 오류")
	}
	// CLI 에서 먼저 답함: 에이전트가 일을 이어 가 확인 필요 표시가 풀리면 decided=false 로 끝난다
	go func() { done <- call("/approval", `{"agent":"`+id+`","text":"질문 (A / B)","question":true}`) }()
	for i := 0; i < 100; i++ {
		if v, _ := s.Core.GetAgent(id); v.Approval {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	check := s.Core.SetActivity(id, true)
	_ = check
	select {
	case out := <-done:
		if out["decided"] != false {
			t.Fatalf("CLI 에서 답하면 decided=false: %v", out)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("CLI 답을 알아채지 못함")
	}
	_ = http.StatusOK
}

// 선택 질문 창(AskUserQuestion)으로 기다리는데 사람이 웹에서 확인 카드에 답장하면, 그 답장이 창의 답이 된다.
// 도구 실행 허가 창은 답장으로 풀지 않는다 ([허용]/[거부] 로만).
func TestApprovalCardReply(t *testing.T) {
	s, err := New(Options{Root: t.TempDir(), MachineID: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := s.routes()
	cwd := t.TempDir()
	if _, err := s.Core.Register(core.RegisterInput{Kind: "claude-code", SessionID: "h1", Cwd: &cwd}); err != nil {
		t.Fatal(err)
	}
	id := "claude-code_h1"
	if _, err := s.Core.CreateRoom(id, "r", "", 0); err != nil {
		t.Fatal(err)
	}
	call := func(path, body string) map[string]any {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("content-type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	cardSeq := func() int {
		ms, err := s.Core.ReadMessages("r", 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for i := len(ms) - 1; i >= 0; i-- {
			if ms[i].Type == "status" && strings.HasPrefix(ms[i].Body, "🙋") {
				return ms[i].Seq
			}
		}
		t.Fatal("확인 카드가 없음")
		return 0
	}
	wait := func() {
		for i := 0; i < 100; i++ {
			if v, _ := s.Core.GetAgent(id); v.Approval {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("확인 요청이 뜨지 않음")
	}
	done := make(chan map[string]any, 1)

	// 도구 허가 창: 카드에 답장해도 그대로 기다림
	go func() { done <- call("/approval", `{"agent":"`+id+`","text":"Bash 실행 허가: rm x"}`) }()
	wait()
	seq := cardSeq()
	if _, err := s.Core.SayTo(id, "r", []string{id}, "해", &seq); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-done:
		t.Fatalf("허가 창은 답장으로 풀리면 안 됨: %v", out)
	case <-time.After(300 * time.Millisecond):
	}
	call("/agents/"+id+"/approval", `{"allow":false}`)
	<-done

	// 선택 질문 창: 카드에 단 답장이 답
	go func() {
		done <- call("/approval", `{"agent":"`+id+`","text":"어떻게 할까요? (새 그룹 (권장) / 보류)","question":true}`)
	}()
	wait()
	seq = cardSeq()
	if _, err := s.Core.SayTo(id, "r", []string{id}, "권장으로 진행", &seq); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-done:
		if out["decided"] != true || out["allow"] != true || out["answer"] != "권장으로 진행" {
			t.Fatalf("답장이 답이어야 함: %v", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("답장을 답으로 받지 못함")
	}
	if v, _ := s.Core.GetAgent(id); v.Approval || v.NeedsInput != "" {
		t.Fatalf("답하면 표시가 풀려야 함: %+v", v)
	}
}
