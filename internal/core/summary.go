package core

// 간단히 보기의 요약: 상세 보기를 끈 웹 화면은 에이전트끼리 주고받은 긴 메시지를 LLM 요약(맥락만)으로 보인다.
// 요약은 서버(server/summary.go)가 만들어 여기 저장한다. 메시지가 지워지면(한도·방 삭제) 요약도 함께 지운다.

import "regexp"

// summaryModelRe 는 요약 모델 이름 (명령 인자로 넘기므로 셸에 뜻이 있는 글자는 받지 않음).
var summaryModelRe = regexp.MustCompile(`^[A-Za-z0-9._:/@-]{1,100}$`)

// SummaryInput 은 요약할 메시지들과 이미 만든 요약.
func (c *Atalk) SummaryInput(r string, seqs []int) (msgs map[int]Message, done map[int]string, err error) {
	err = c.guard(func() error {
		if _, err := c.requireRoom(r, false); err != nil {
			return err
		}
		msgs = c.st.MessagesBySeq(r, seqs)
		done = c.st.Summaries(r, seqs)
		return nil
	})
	return
}

// PutSummary 는 만든 요약을 저장한다 (그 사이 메시지가 지워졌으면 저장하지 않음).
func (c *Atalk) PutSummary(r string, seq int, text string) error {
	return c.guard(func() error {
		if _, err := c.requireRoom(r, false); err != nil {
			return err
		}
		if _, ok := c.st.MessagesBySeq(r, []int{seq})[seq]; !ok {
			return nil
		}
		c.st.PutSummary(r, seq, text)
		return nil
	})
}
