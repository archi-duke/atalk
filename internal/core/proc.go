package core

import "strconv"

// ProcMark 는 프로세스가 시작된 시각의 표식. 재부팅 뒤 같은 PID 를 다른 프로그램이 쓰는지 구별한다. 모르면 "".
func ProcMark(pid int) string {
	if raw, _ := ProcStart(pid); raw > 0 {
		return strconv.FormatInt(raw, 10)
	}
	return ""
}

// SameProc 는 pid 가 살아 있고, 표식을 남겼던 그 프로세스인지 (표식이 없거나 확인할 수 없으면 살아 있는지만).
func SameProc(pid int, mark string) bool {
	if !DefaultIsAlive(pid) {
		return false
	}
	now := ProcMark(pid)
	return mark == "" || now == "" || now == mark
}

// alive 는 카드의 프로세스가 아직 그 프로세스로 살아 있는지 (PID 재사용은 죽은 것으로 본다).
func (c *Atalk) alive(card *AgentCard) bool {
	if card.Pid == nil || !c.isAlive(*card.Pid) {
		return false
	}
	now := c.procMark(*card.Pid)
	return card.PidStart == "" || now == "" || now == card.PidStart
}

func (c *Atalk) setPid(card *AgentCard, pid int) { card.Pid, card.PidStart = &pid, c.procMark(pid) }

// SetPid 는 이 PC 카드의 PID 를 지금 창의 것으로 바로잡는다 (훅, 데몬이 찾은 진짜 창). 방 자리·이어받기 상태는 건드리지 않는다.
func (c *Atalk) SetPid(id string, pid int) error {
	return c.guard(func() error {
		card, err := c.requireAgent(id)
		if err != nil {
			return err
		}
		if pid <= 0 || !c.isAlive(pid) {
			return bad("invalid_pid", "실행 중인 프로세스가 아님: %d", pid)
		}
		if !c.isLocal(card) || card.Headless || card.RetiredBy != nil {
			return nil
		}
		if card.Pid != nil && *card.Pid == pid && card.PidStart == c.procMark(pid) {
			return nil
		}
		c.setPid(card, pid)
		card.Shared, card.OfflineSince = false, nil
		c.saveCard(card)
		c.emit(Event{Type: "agent", Data: map[string]any{"agent": id, "action": "update"}})
		return nil
	})
}
