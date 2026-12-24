package server

import (
	"testing"
	"time"

	"atalk/internal/core"
)

func TestNextRestoreList(t *testing.T) {
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	cwd := t.TempDir()
	card := func(id string, local, headless bool) core.AgentView {
		v := core.AgentView{}
		v.ID, v.Name, v.Kind, v.SessionID, v.Local, v.Headless, v.Cwd = id, id, "claude-code", "s-"+id, local, headless, &cwd
		return v
	}
	agents := []core.AgentView{
		card("a-live", true, false),
		card("b-dead-recent", true, false),
		card("c-dead-old", true, false),
		card("d-remote", false, false),
		card("e-headless", true, true),
	}
	alive := map[string]bool{"a-live": true, "d-remote": true, "e-headless": true}
	prev := []restoreEntry{
		{Agent: "b-dead-recent", Seen: now.Add(-time.Minute).Format(time.RFC3339)},
		{Agent: "c-dead-old", Seen: now.Add(-10 * time.Minute).Format(time.RFC3339)},
		{Agent: "gone", Seen: now.Format(time.RFC3339)},
	}
	got := nextRestoreList(prev, agents, func(v core.AgentView) bool { return alive[v.ID] }, now)
	var ids []string
	for _, e := range got {
		ids = append(ids, e.Agent)
	}
	if len(ids) != 2 || ids[0] != "a-live" || ids[1] != "b-dead-recent" {
		t.Fatalf("%v", ids)
	}
	if got[0].Seen != now.Format(time.RFC3339) {
		t.Errorf("살아 있는 세션의 시각 갱신: %s", got[0].Seen)
	}
}

func TestRebooted(t *testing.T) {
	boot := time.Date(2026, 12, 24, 8, 30, 0, 0, time.UTC)
	cases := []struct {
		saved string
		want  bool
	}{
		{boot.Add(30 * time.Second).Format(time.RFC3339), false}, // 계산이 흔들린 것
		{boot.Add(-5 * time.Hour).Format(time.RFC3339), true},
		{"", false}, // 처음 (기록 없음)
	}
	for _, tc := range cases {
		if got := rebooted(tc.saved, boot); got != tc.want {
			t.Errorf("%q → %v", tc.saved, got)
		}
	}
}

func TestAgentProcName(t *testing.T) {
	for name, want := range map[string]bool{"claude.exe": true, "claude": true, "node": true, "opencode.exe": true, "svchost.exe": false, "": false, "claude-helper": false} {
		if agentProcName.MatchString(name) != want {
			t.Errorf("%q", name)
		}
	}
}

func TestNextRestoreListSamePid(t *testing.T) {
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	cwd := t.TempDir()
	pid := 4242
	card := func(id, updated string) core.AgentView {
		v := core.AgentView{}
		v.ID, v.Name, v.Kind, v.SessionID, v.Local, v.Cwd, v.Pid, v.UpdatedAt = id, id, "claude-code", "s-"+id, true, &cwd, &pid, updated
		return v
	}
	agents := []core.AgentView{card("old", "2026-12-20T00:00:00Z"), card("new", "2026-12-24T08:00:00Z")}
	got := nextRestoreList(nil, agents, func(core.AgentView) bool { return true }, now)
	if len(got) != 1 || got[0].Agent != "new" {
		t.Fatalf("%v", got)
	}
}
