package server

import (
	"fmt"

	"atalk/internal/core"
)

// 여러 방 참여: 세션 하나는 방 하나에만 있으므로, 다른 방에 있는 에이전트를 초대하면 그 세션을 빼 오지 않고
// 같은 종류·같은 작업 폴더로 이 방 전용 세션(방별 세션)을 새로 띄운다. 같은 에이전트를 같은 방에 다시 초대하면
// 전에 띄운 그 방별 세션이 들어온다 (core.CloneFor).

// cloneIntro 는 방별 세션의 첫 지시: 누구의 방별 세션인지, 원래 세션의 맥락은 모른다는 것, 그리고 인사.
func cloneIntro(origin core.AgentView, room string) string {
	desc := ""
	if origin.Description != "" {
		desc = " 원래 에이전트의 소개: " + origin.Description
	}
	return fmt.Sprintf("[ATalk] 이 세션은 에이전트 %q 의 방별 세션입니다. %s 는 다른 대화방에서 일하고 있어서, ATalk 대화방 %s 에 참여하려고 같은 작업 폴더에서 새로 띄웠습니다. 원래 세션의 대화 맥락은 이어받지 않았습니다.%s\n먼저 `atalk send` 로 방에 인사하면서 자기소개(이름, 할 수 있는 일)를 한두 줄 올리세요. 이후 지시는 방 메시지로 오고, 결과는 지시한 쪽에 `atalk send - --type result --reply SEQ` 로 보고하세요.", origin.Name, origin.Name, room, desc)
}

// inviteOrClone 은 POST /rooms/{r}/invites: 대상이 이 PC 에서 다른 방에 있으면 방별 세션으로, 아니면 보통 초대.
// owner 가 "" 이면 사람(화면·터미널)의 초대.
func (s *Server) inviteOrClone(owner, room, target string) (map[string]any, error) {
	c := s.Core
	t, err := c.GetAgent(target)
	if err != nil || !t.Local || t.Room == nil || *t.Room == room || t.Cwd == nil {
		rv, err := c.Invite(owner, room, target)
		return map[string]any{"room": rv}, err
	}
	origin := t
	if t.CloneOf != "" { // 방별 세션을 초대하면 원래 에이전트 기준으로
		if o, err := c.GetAgent(t.CloneOf); err == nil {
			origin = o
		}
	}
	r, err := c.GetRoom(room)
	if err != nil {
		return nil, err
	}
	if owner != "" && (r.ClosedAt != nil || r.Owner == nil || *r.Owner != owner) {
		return nil, &core.Error{Status: 403, Code: "not_owner", Message: "방장만 초대할 수 있음"}
	}
	if cl, ok := c.CloneFor(origin.ID, room); ok {
		if cl.Room != nil && *cl.Room == room {
			return nil, &core.Error{Status: 409, Code: "already_member", Message: cl.Name + " 는 이미 이 방 멤버"}
		}
		// 창으로 띄웠다가 닫힌 방별 세션은 숨김으로 이어 간다 (opencode 는 숨김으로 못 돌려 깨우기로)
		if cl.Status == "offline" && cl.Kind != "opencode" {
			if _, err := c.SetHeadless(cl.ID, true); err != nil {
				return nil, err
			}
		}
		rv, err := c.Invite(owner, room, cl.ID)
		return map[string]any{"room": rv, "clone": cl.ID, "reused": true}, err
	}
	if origin.Cwd == nil {
		rv, err := c.Invite(owner, room, target)
		return map[string]any{"room": rv}, err
	}
	title := r.Title
	if title == "" {
		title = room
	}
	name := origin.Name + "·" + title
	if rs := []rune(name); len(rs) > 32 {
		name = string(rs[:32])
	}
	out, err := s.spawn(SpawnInput{By: origin.ID, Kind: origin.Kind, Cwd: *origin.Cwd, Name: name, Room: room,
		Headless: origin.Kind != "opencode", cloneOf: origin.ID, prompt: cloneIntro(origin, room)})
	if err != nil {
		return nil, err
	}
	return map[string]any{"room": r, "spawned": out, "clone_of": origin.ID}, nil
}
