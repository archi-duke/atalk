package core

import "time"

// 긴급 중지 (창이 있는 세션): 사람이 웹에서 누르면 표시만 해 두고, 그 세션의 훅(Claude Code)·플러그인(opencode)이
// 다음 도구 시점에 읽어 턴을 멈춘다. 턴이 끝나면(작업 중이 풀리면) 지운다. 숨김 턴은 서버가 프로세스를 바로 끊는다.

// haltTTL 이 지나도록 아무 훅도 읽지 않으면 (도구를 안 쓰고 끝난 턴 등) 지운다.
const haltTTL = 30 * time.Minute

// RequestHalt 는 일하는 중인 에이전트에게 긴급 중지를 건다.
func (c *Atalk) RequestHalt(agent string) error {
	return c.guard(func() error {
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		if !c.isBusy(agent) {
			return &Error{Status: 409, Code: "not_busy", Message: "일하는 중이 아님"}
		}
		if c.halt == nil {
			c.halt = map[string]time.Time{}
		}
		c.halt[agent] = c.now()
		c.emit(Event{Type: "agent", Data: map[string]any{"agent": agent, "action": "halt", "halting": true}})
		return nil
	})
}

// Halting 은 긴급 중지가 걸려 있는지 (훅이 도구마다 묻는다).
func (c *Atalk) Halting(agent string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.halting(agent)
}

func (c *Atalk) halting(agent string) bool {
	t, ok := c.halt[agent]
	if ok && c.now().Sub(t) > haltTTL {
		delete(c.halt, agent)
		return false
	}
	return ok
}
