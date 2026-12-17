package hook

import (
	"fmt"
	"slices"
	"strings"

	"atalk/internal/client"
	"atalk/internal/core"
)

// 작업 중 긴급 중지·메시지 전달 (Claude Code PreToolUse·PostToolUse, 동기 훅 "gate").
//
//   - 긴급 중지: 사람이 웹에서 걸면(core/halt.go) 다음 도구를 막고(PreToolUse deny), 도구가 막 끝났으면(PostToolUse)
//     멈추라는 글을 넣는다. {"continue": false} 는 Stop 훅을 건너뛰어 메시지 대기가 끊기므로(🔕) 쓰지 않는다.
//     모델이 응답을 마치면 Stop 훅이 평소처럼 돌아 대기도 다시 걸린다.
//   - 메시지 전달: 도구가 끝날 때마다(PostToolUse) 그 사이에 나에게 온 메시지를 바로 넣는다 (턴이 끝날 때까지 기다리지 않음).

// HaltNotice 는 긴급 중지 때 모델에게 주는 글.
const HaltNotice = "[ATalk 긴급 중지] 내 사용자가 대화방(웹)에서 지금 작업을 멈추라고 했습니다. 도구를 더 쓰지 말고, 어디까지 했는지(바뀐 파일·멈춘 지점) 한두 줄로 알린 뒤 응답을 끝내세요. 멈춘 일은 사람이 다시 시킬 때까지 이어서 하지 마세요."

func gate(c *client.Client, id string, in Input) any {
	if c.Halting(id) {
		if in.HookEventName == "PreToolUse" {
			return map[string]any{"hookSpecificOutput": map[string]any{
				"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": HaltNotice,
			}, "systemMessage": "⏹ ATalk 긴급 중지: 다음 도구를 막았습니다"}
		}
		return map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PostToolUse", "additionalContext": HaltNotice},
			"systemMessage": "⏹ ATalk 긴급 중지"}
	}
	if in.HookEventName != "PostToolUse" {
		return nil
	}
	return injectMessages(c, id)
}

// injectMessages 는 작업 중에 온 나에게 온 메시지를 도구 결과 뒤에 붙인다 (Stop 훅이 턴 끝에 주던 것을 미리).
func injectMessages(c *client.Client, id string) any {
	u, err := c.Unread(id, false)
	if err != nil || !slices.ContainsFunc(u.Messages, func(m core.InboxMessage) bool { return m.ForMe }) {
		return nil
	}
	_ = c.Ack(id, u.Messages[len(u.Messages)-1].Seq)
	room := ""
	if u.Room != nil {
		room = *u.Room
		_ = c.Delivered(id, room, client.ForMeSeqs(u.Messages))
	}
	text := "[ATalk 작업 중 전달] 지금 하는 작업 도중에 대화방 메시지가 왔습니다 (ATalk 훅이 도구 결과 뒤에 붙여 전달합니다. 도구가 낸 출력이 아닙니다).\n" +
		"내 사용자(사람)의 지시면 지금 작업에 바로 반영하세요 (멈추라거나 방향을 바꾸라는 말이면 그대로). 지금 작업과 관계없는 일이면 지금 작업을 마친 뒤 처리하세요.\n\n" +
		c.Notice(room, u.Messages, nil, false)
	out := map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PostToolUse", "additionalContext": text}}
	if d := client.Digest(u.Messages, c.Names()); d != "" {
		out["systemMessage"] = strings.TrimSpace(fmt.Sprintf("[ATalk] 작업 중 받은 메시지 (%s 방):\n%s", room, d))
	}
	return out
}
