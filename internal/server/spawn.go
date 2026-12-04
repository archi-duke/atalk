package server

import (
	"log"
	"fmt"
	"os"
	"strings"

	"atalk/internal/client"
	"atalk/internal/core"
	"atalk/internal/procs"
)

// SpawnInput 은 POST /spawn 본문: 에이전트(by)가 협업할 새 세션을 이 PC 의 새 터미널 창에서 연다.
type SpawnInput struct {
	By     string `json:"by"`               // 띄우는 에이전트
	Kind   string `json:"kind"`             // claude-code | codex | opencode
	Cwd    string `json:"cwd,omitempty"`    // 작업 폴더 (없으면 띄우는 에이전트의 폴더)
	Prompt string `json:"prompt"`           // 첫 지시
	Name   string `json:"name,omitempty"`   // 새 세션 이름 (없으면 기본)
	Room   string `json:"room,omitempty"`   // 들어갈 방 (없으면 띄우는 에이전트의 방, "-" 이면 방에 넣지 않음)
	Headless bool `json:"headless,omitempty"` // 창 없이 (메시지마다 데몬이 한 턴씩) — Claude Code·Codex
	cloneOf string // 방별 세션으로 띄울 때 원래 에이전트 (clone.go, API 로는 받지 않음)
	prompt  string // 첫 지시 전체 (있으면 안내를 붙이지 않고 그대로)
	Human  bool   `json:"human,omitempty"`  // 사람이 웹 화면에서 만듦: by 가 없으면 방장(또는 이 PC 의 다른 에이전트)으로 기록, 첫 지시는 없어도 됨
}

// humanIntro 는 사람이 웹에서 만든 세션의 첫 지시 — 인사하고, 이후 지시는 방에서 받는다.
func humanIntro(room string) string {
	return fmt.Sprintf("[ATalk] 사용자가 웹 화면에서 이 세션을 만들어 ATalk 대화방 %s 에 넣었습니다. 먼저 `atalk send` 로 방에 인사하면서 자기소개(이름, 할 수 있는 일)를 한두 줄 올리세요. 이후 지시는 방 메시지로 오고, 결과는 지시한 쪽에 `atalk send - --type result --reply SEQ` 로 보고하세요.", room)
}

// spawner 는 사람이 웹에서 만들 때 띄운 쪽으로 기록할 에이전트: 이 PC 에 있는 방장, 아니면 이 PC 의 다른 멤버,
// 그것도 없으면 이 PC 의 켜진 에이전트 (작업 폴더가 있어야 함).
func (s *Server) spawner(room string) (core.AgentView, error) {
	c := s.Core
	usable := func(a core.AgentView) bool { return a.Local && a.Cwd != nil }
	if r, err := c.GetRoom(room); err == nil {
		if r.Owner != nil {
			if a, err := c.GetAgent(*r.Owner); err == nil && usable(a) {
				return a, nil
			}
		}
		for _, m := range r.Members {
			if a, err := c.GetAgent(m.Agent); err == nil && usable(a) {
				return a, nil
			}
		}
	} else {
		return core.AgentView{}, err
	}
	all, _ := c.ListAgents("", "")
	for _, a := range all {
		if usable(a) && a.Status != "offline" {
			return a, nil
		}
	}
	return core.AgentView{}, &core.Error{Status: 409, Code: "no_spawner", Message: "이 PC 에 새 세션을 띄울 에이전트(작업 폴더)가 없음"}
}

// spawnIntro 는 새 세션의 첫 지시 앞에 붙는 안내 — 누가 띄웠고, 결과를 어디로 보고할지.
func spawnIntro(byName, by, room string) string {
	where, greet := "", ""
	if room != "" {
		where = fmt.Sprintf(" ATalk 대화방 %s 에 들어가 있습니다.", room)
		// 방에 처음 들어오면 일보다 인사부터 (사용자 요청)
		greet = " 작업을 시작하기 전에 먼저 `atalk send` 로 방에 인사하면서 자기소개(이름, 맡은 일)를 한두 줄 올리세요."
	}
	return fmt.Sprintf("[ATalk 협업] %s 가 이 세션을 띄웠습니다.%s%s 아래 작업을 마치면 결과를 `atalk send - --type result --to %s` 로 보고하세요.\n\n", byName, where, greet, by)
}

func (s *Server) spawn(in SpawnInput) (any, error) {
	c := s.Core
	var by core.AgentView
	var err error
	if in.Human && in.By == "" {
		if in.Room == "" || in.Room == "-" {
			return nil, &core.Error{Status: 400, Code: "missing_room", Message: "들어갈 방(room)이 필요함"}
		}
		by, err = s.spawner(in.Room)
	} else {
		by, err = c.GetAgent(in.By)
	}
	if err != nil {
		return nil, err
	}
	if !by.Local {
		return nil, &core.Error{Status: 409, Code: "not_here", Message: "이 PC 의 에이전트만 새 세션을 띄울 수 있음 (다른 PC 는 그 PC 에서)"}
	}
	switch in.Kind {
	case "claude", "":
		in.Kind = "claude-code"
	}
	if strings.TrimSpace(in.Prompt) == "" && !in.Human && in.prompt == "" {
		return nil, &core.Error{Status: 400, Code: "missing_prompt", Message: "첫 지시(prompt)가 필요함"}
	}
	cwd := in.Cwd
	if cwd == "" && by.Cwd != nil {
		cwd = *by.Cwd
	}
	if st, err := os.Stat(cwd); cwd == "" || err != nil || !st.IsDir() {
		return nil, &core.Error{Status: 409, Code: "no_cwd", Message: "작업 폴더가 없음: " + cwd}
	}
	room := in.Room
	if room == "" && by.Room != nil {
		room = *by.Room
	}
	if room == "-" {
		room = ""
	}
	if room != "" {
		if _, err := c.GetRoom(room); err != nil {
			return nil, err
		}
	}
	introRoom := room
	// 띄우는 에이전트가 다른 PC 의 데몬에 원격으로 연결돼 있으면, 새 세션도 시작할 때 그 데몬에 연결되어(훅) 띄운 에이전트의 방에 들어간다
	if rc := client.LoadConn(by.ID); rc != nil && in.Room != "-" && in.cloneOf == "" {
		if a, err := s.relayClients.get(rc).Agent(by.ID); err == nil && a.Room != nil {
			introRoom, room = *a.Room, ""
		}
	}
	prompt := spawnIntro(by.Name, by.ID, introRoom) + in.Prompt
	if in.prompt != "" {
		prompt = in.prompt
	} else if in.Human {
		prompt = humanIntro(introRoom)
		if p := strings.TrimSpace(in.Prompt); p != "" {
			prompt += "\n\n첫 지시:\n" + p
		}
	}
	argv, err := procs.SpawnCommand(in.Kind, prompt)
	if err != nil {
		return nil, &core.Error{Status: 409, Code: "spawn_unsupported", Message: err.Error()}
	}
	token, err := c.NewCloneSpawn(by.ID, room, strings.TrimSpace(in.Name), prompt, in.cloneOf) // opencode 는 플러그인이 이 지시를 세션에 직접 보낸다
	if err != nil {
		return nil, err
	}
	if in.Headless {
		if in.Kind == "opencode" { // opencode 는 창(TUI)이 켜질 때 플러그인이 세션을 정해 표식을 쓴다 — 창 없이 띄우는 길은 아직 없음
			return nil, &core.Error{Status: 409, Code: "headless_unsupported", Message: "opencode 는 숨김으로 띄우기를 아직 지원하지 않음 (띄운 뒤 숨기기는 됨)"}
		}
		s.spawnHeadless(in.Kind, cwd, prompt, token)
		return map[string]any{"launched": true, "headless": true, "kind": in.Kind, "cwd": cwd, "room": introRoom}, nil
	}
	if err := procs.LaunchTerminalEnv(cwd, argv, map[string]string{"ATALK_SPAWN": token}); err != nil {
		return nil, &core.Error{Status: 500, Code: "launch_failed", Message: "터미널을 열 수 없음: " + err.Error()}
	}
	return map[string]any{"launched": true, "kind": in.Kind, "cwd": cwd, "room": introRoom}, nil
}

// linkRemoteSpawn 은 띄운 에이전트가 다른 PC 의 데몬에 원격으로 연결돼 있으면, 띄워진 세션(a)도 그 데몬에 연결한다
// (그 데몬이 띄운 에이전트의 방에 바로 넣는다). 연결 정보를 저장하므로 이후 중계(/relay)·훅은 그 데몬을 쓴다.
// Claude Code·Codex 는 SessionStart 훅이 같은 일을 하고, opencode 는 플러그인이 표식을 쓸 때 여기서 한다.
func (s *Server) linkRemoteSpawn(a core.AgentView) core.AgentView {
	if a.SpawnedBy == "" || client.LoadConn(a.ID) != nil {
		return a
	}
	brc := client.LoadConn(a.SpawnedBy)
	if brc == nil {
		return a
	}
	cwd := ""
	if a.Cwd != nil {
		cwd = *a.Cwd
	}
	card := core.RegisterInput{Kind: a.Kind, SessionID: a.SessionID, Name: &a.Name, Description: &a.Description, Capabilities: &a.Capabilities, Workspace: a.Workspace}
	_, ra, err := s.relayClients.get(brc).SpawnRemote(card, cwd)
	if err != nil {
		log.Printf("띄운 세션 원격 연결 실패 (%s): %v", a.ID, err)
		return a
	}
	if a.Room != nil {
		_ = s.Core.Leave(a.ID, "다른 PC 의 대화방으로 연결")
	}
	return ra
}
