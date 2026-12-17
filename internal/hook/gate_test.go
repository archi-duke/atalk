package hook

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"atalk/internal/client"
	"atalk/internal/core"
)

func gateJSON(t *testing.T, v any) string {
	t.Helper()
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// 작업 중에 온 메시지는 도구가 끝날 때 바로 전달되고(한 번만), 긴급 중지는 다음 도구를 막는다 (메시지 대기는 끊지 않음).
func TestGate(t *testing.T) {
	tempOutbox(t)
	root, port := t.TempDir(), freePort(t)
	c := client.New(fmt.Sprintf("http://127.0.0.1:%d", port))
	srv := startDaemon(t, root, port)
	defer srv.Close()
	ra, err := c.Register(core.RegisterInput{Kind: "claude-code", SessionID: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	rb, err := c.Register(core.RegisterInput{Kind: "codex", SessionID: "s2"})
	if err != nil {
		t.Fatal(err)
	}
	a, b := ra.Agent.ID, rb.Agent.ID
	if _, err := c.CreateRoom(a, "r", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.Invite(a, "r", b); err != nil {
		t.Fatal(err)
	}
	_ = c.RespondInvite(b, "r", true)
	pre := Input{SessionID: "s1", HookEventName: "PreToolUse", ToolName: "Bash"}
	post := Input{SessionID: "s1", HookEventName: "PostToolUse", ToolName: "Bash"}

	if out := gate(c, a, post); out != nil {
		t.Fatalf("온 메시지가 없으면 아무것도 넣지 않음: %v", gateJSON(t, out))
	}
	if _, err := c.Post(b, "r", core.PostInput{Type: "chat", To: []string{a}, Body: "방향을 바꿔 주세요"}); err != nil {
		t.Fatal(err)
	}
	if out := gate(c, a, pre); out != nil {
		t.Fatalf("도구 전에는 메시지를 넣지 않음: %v", gateJSON(t, out))
	}
	s := gateJSON(t, gate(c, a, post))
	if !strings.Contains(s, "additionalContext") || !strings.Contains(s, "방향을 바꿔 주세요") || !strings.Contains(s, "작업 중 전달") {
		t.Fatalf("도구가 끝나면 바로 전달: %s", s)
	}
	if out := gate(c, a, post); out != nil {
		t.Fatalf("한 번만 전달: %v", gateJSON(t, out))
	}

	_ = c.Activity(a, false) // 전달하면 처리 중으로 바뀌므로 먼저 쉬게
	if err := c.Stop(a); err == nil {
		t.Fatal("일하지 않으면 긴급 중지 거절")
	}
	if err := c.Activity(a, true); err != nil {
		t.Fatal(err)
	}
	if err := c.Stop(a); err != nil {
		t.Fatal(err)
	}
	if s := gateJSON(t, gate(c, a, pre)); !strings.Contains(s, `"permissionDecision":"deny"`) || !strings.Contains(s, "긴급 중지") || strings.Contains(s, `"continue"`) {
		t.Fatalf("다음 도구를 막음 (continue:false 는 Stop 훅을 건너뛰므로 쓰지 않음): %s", s)
	}
	if s := gateJSON(t, gate(c, a, post)); !strings.Contains(s, "additionalContext") || !strings.Contains(s, "긴급 중지") {
		t.Fatalf("도구가 막 끝났으면 멈추라는 글: %s", s)
	}
	if err := c.Activity(a, false); err != nil { // 응답을 마침 (Stop 훅)
		t.Fatal(err)
	}
	if out := gate(c, a, pre); out != nil {
		t.Fatalf("턴이 끝나면 풀림: %v", gateJSON(t, out))
	}

	if err := c.Activity(b, true); err != nil {
		t.Fatal(err)
	}
	if err := c.Stop(b); err == nil || !strings.Contains(err.Error(), "codex") {
		t.Fatalf("창이 있는 Codex 는 아직 웹에서 못 멈춤: %v", err)
	}
}
