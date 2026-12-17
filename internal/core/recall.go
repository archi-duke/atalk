package core

// SetLastRoom 은 이 세션이 다시 등록(복귀)하면 들어갈 방을 정한다 (Register 의 LastRoom 복귀와 같은 길).
// 화면에서 "다시 불러오기" 로 꺼진 세션을 그 방으로 되살릴 때 쓴다 (server/recall.go).
func (c *Atalk) SetLastRoom(id, room string) error {
	return c.guard(func() error {
		card, err := c.requireAgent(id)
		if err != nil {
			return err
		}
		if _, err := c.requireRoom(room, true); err != nil {
			return err
		}
		card.LastRoom = room
		c.saveCard(card)
		return nil
	})
}
