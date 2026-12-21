package hook

import (
	"regexp"
	"strings"

	"atalk/internal/client"
	"atalk/internal/core"
)

// 응답이 질문으로 끝나거나 사람에게 할 일·결정을 부탁하면(사람을 기다리며 턴을 끝냄) 질문 카드를 자동으로 올린다.
// 에이전트가 atalk ask 를 쓰지 않고 글로만 물으면, 새 화면 기준(CLI 기록은 감춤)에서 질문이 묻혀 사람이 놓친다.
// 카드는 상세 보기와 상관없이 늘 보이고 답할 때까지 방 위쪽에 고정되며, 웹에서 답장하거나 CLI 창에 답하면 닫힌다.

// askMax: 카드에 올릴 질문의 최대 글자 수 (넘으면 앞을 줄인다 — 질문은 끝에 있음).
const askMax = 300

var mdNoise = strings.NewReplacer("**", "", "__", "", "`", "")
var paraSplit = regexp.MustCompile(`\n\s*\n`)

// questionOf: 응답 글의 마지막 문단이 질문(물음표로 끝남)이면 그 문단, 아니면 "".
// 코드 블록·표·인용으로 끝나는 글은 질문으로 보지 않는다.
func questionOf(text string) string {
	t := strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if t == "" || strings.HasSuffix(t, "```") {
		return ""
	}
	ps := paraSplit.Split(t, -1)
	p := strings.TrimSpace(ps[len(ps)-1])
	if strings.HasPrefix(p, "|") || strings.HasPrefix(p, ">") {
		return ""
	}
	p = strings.TrimSpace(mdNoise.Replace(p))
	if !strings.HasSuffix(p, "?") && !strings.HasSuffix(p, "？") {
		return ""
	}
	p = strings.Join(strings.Fields(p), " ")
	if r := []rune(p); len(r) > askMax {
		p = "…" + string(r[len(r)-askMax:])
	}
	return p
}

// autoAsk: 턴이 끝날 때(다음 메시지로 이어 가지 않음) 마지막 응답이 질문이면 질문 카드를 올린다.
// 방에 있을 때만, 이미 atalk ask 로 물었으면 하지 않는다.
func autoAsk(c *client.Client, id string, in Input) {
	text := strings.TrimSpace(in.LastAssistantMessage)
	if text == "" {
		if texts, _, _ := turnInfo(in.TranscriptPath); len(texts) > 0 {
			text = texts[len(texts)-1]
		}
	}
	q := questionOf(text)
	if q == "" {
		q = core.HumanRequest(text) // 물음표 없이 사람에게 할 일·결정을 부탁하며 끝낸 글
	}
	if q == "" {
		return
	}
	a, err := c.Agent(id)
	if err != nil || a.Status != "in_room" || a.NeedsInput != "" {
		return
	}
	_ = c.Ask(id, q, nil)
}
