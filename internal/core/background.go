package core

import (
	"slices"
	"strings"
	"time"
)

// BgTask 는 에이전트가 백그라운드로 걸어 둔 작업 하나 (Claude Code 의 run_in_background 명령·백그라운드 에이전트·Monitor).
// 턴을 끝내고 결과를 기다리는 동안에도 "대기" 가 아니라 무엇을 기다리는지 보이게 한다. 메모리에만 둔다.
type BgTask struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Since string `json:"since"`
}

// bgMaxAge: 끝났다는 알림을 놓친 작업이 화면에 계속 남지 않게 하는 상한.
const bgMaxAge = 24 * time.Hour

// BgStart 는 백그라운드 작업이 시작됐음을 기록한다 (훅: 도구 결과에 백그라운드 작업 번호가 있을 때).
func (c *Atalk) BgStart(agent, id, text string) error {
	return c.guard(func() error {
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		id = strings.TrimSpace(id)
		if id == "" {
			return bad("invalid_task", "작업 번호가 비어 있음")
		}
		text = strings.TrimSpace(strings.ReplaceAll(text, "\n", " "))
		if r := []rune(text); len(r) > 120 {
			text = string(r[:120]) + "…"
		}
		if c.bg == nil {
			c.bg = map[string][]BgTask{}
		}
		list := slices.DeleteFunc(slices.Clone(c.bg[agent]), func(t BgTask) bool { return t.ID == id })
		c.bg[agent] = append(list, BgTask{ID: id, Text: text, Since: c.now().UTC().Format(time.RFC3339)})
		c.emit(Event{Type: "agent", Data: map[string]any{"agent": agent, "action": "background"}})
		return nil
	})
}

// BgDone 은 끝난 백그라운드 작업을 지운다 (훅: 완료 알림을 transcript 에서 찾았을 때). all 이면 전부 (세션이 끝남·새로 시작).
func (c *Atalk) BgDone(agent string, ids []string, all bool) error {
	return c.guard(func() error {
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		before := len(c.bg[agent])
		if all {
			delete(c.bg, agent)
		} else if before > 0 {
			c.bg[agent] = slices.DeleteFunc(c.bg[agent], func(t BgTask) bool { return slices.Contains(ids, t.ID) })
			if len(c.bg[agent]) == 0 {
				delete(c.bg, agent)
			}
		}
		if len(c.bg[agent]) != before {
			c.emit(Event{Type: "agent", Data: map[string]any{"agent": agent, "action": "background"}})
		}
		return nil
	})
}

// bgOf: 화면에 보일 백그라운드 작업 (오래된 것은 뺀다).
func (c *Atalk) bgOf(agent string) []BgTask {
	var out []BgTask
	for _, t := range c.bg[agent] {
		if at, err := time.Parse(time.RFC3339, t.Since); err == nil && c.now().Sub(at) > bgMaxAge {
			continue
		}
		out = append(out, t)
	}
	return out
}
