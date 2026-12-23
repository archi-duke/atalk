package hook

import (
	"errors"
	"strings"

	"atalk/internal/client"
	"atalk/internal/core"
)

// 응답이 사람에게 묻거나 할 일·결정을 부탁하며 끝나면(사람을 기다리며 턴을 끝냄) 질문 카드를 자동으로 올린다.
// 에이전트가 atalk ask 를 쓰지 않고 글로만 물으면, 새 화면 기준(CLI 기록은 감춤)에서 질문이 묻혀 사람이 놓친다.
// 카드는 상세 보기와 상관없이 늘 보이고 답할 때까지 방 위쪽에 고정되며, 웹에서 답장하거나 CLI 창에 답하면 닫힌다.
// 묻는 글인지는 데몬이 판단한다 (LLM, server/ask_judge.go). 그 기능이 없는 예전 데몬이면 글 모양으로 여기서 판단한다.

// questionOf: 응답 글이 질문으로 끝나면 그 질문, 아니면 "" (core.TrailingQuestion).
func questionOf(text string) string { return core.TrailingQuestion(text) }

// autoAsk: 턴이 끝날 때(다음 메시지로 이어 가지 않음) 마지막 응답을 데몬에 넘겨 질문이면 카드를 올리게 한다.
func autoAsk(c *client.Client, id string, in Input) {
	text := strings.TrimSpace(in.LastAssistantMessage)
	if text == "" {
		if texts, _, _ := turnInfo(in.TranscriptPath); len(texts) > 0 {
			text = texts[len(texts)-1]
		}
	}
	if text == "" || !core.AskCandidate(text) {
		return
	}
	err := c.AutoAsk(id, text)
	var ce *client.Error
	if err == nil || !errors.As(err, &ce) || ce.Code != "no_route" {
		return
	}
	// 예전 데몬 (판정 없음): 글 모양으로
	q := core.AutoQuestion(text)
	if q == "" {
		return
	}
	a, err := c.Agent(id)
	if err != nil || a.Status != "in_room" || a.NeedsInput != "" {
		return
	}
	_ = c.Ask(id, q, nil)
}
