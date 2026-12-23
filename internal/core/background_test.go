package core

import (
	"testing"
	"time"
)

func TestBackgroundTasks(t *testing.T) {
	e := newEnv(t)
	c := e.core()
	a, _, _ := setup(t, c)
	check(t, c.BgStart(a, "b1", "측정 20회", ""))
	check(t, c.BgStart(a, "b2", "CI 기다림", ""))
	check(t, c.BgStart(a, "b1", "측정 20회 (다시)", "")) // 같은 번호는 하나로
	if bg := ok(c.GetAgent(a)).Background; len(bg) != 2 || bg[1].ID != "b1" || bg[1].Text != "측정 20회 (다시)" {
		t.Fatalf("시작: %+v", bg)
	}
	check(t, c.BgDone(a, []string{"b1", "zz"}, false))
	if bg := ok(c.GetAgent(a)).Background; len(bg) != 1 || bg[0].ID != "b2" {
		t.Fatalf("끝남: %+v", bg)
	}
	e.clock = e.clock.Add(25 * time.Hour) // 완료 알림을 놓친 작업은 하루 뒤 보이지 않음
	if bg := ok(c.GetAgent(a)).Background; len(bg) != 0 {
		t.Fatalf("오래된 작업: %+v", bg)
	}
	check(t, c.BgStart(a, "b3", "x", ""))
	check(t, c.BgDone(a, nil, true))
	if bg := ok(c.GetAgent(a)).Background; len(bg) != 0 {
		t.Fatalf("전부 지움: %+v", bg)
	}
	nok(t, c.BgStart(a, " ", "x", ""), "작업 번호")
}

// 질문 카드는 그 카드에 답장한 말이나 CLI 창에 친 말로만 닫힌다 (웹에서 따로 보낸 "진행 상황 보고해" 로는 닫히지 않음).
func TestAskClosedOnlyByAnswer(t *testing.T) {
	c := newEnv(t).core()
	a, _, _ := setup(t, c)
	ok(c.CreateRoom(a, "q", "", 0))
	check(t, c.Ask(a, "머지할까요?", []string{"머지", "아직"}))
	card := ok(c.ReadMessages("q", 0, 1000))
	cardSeq := card[len(card)-1].Seq
	ok(c.SayTo(a, "q", []string{a}, "지금 진행 상황 보고해", nil))
	if !c.Asking(a) || ok(c.GetAgent(a)).NeedsInput == "" {
		t.Fatal("다른 말로 질문이 닫히면 안 됨")
	}
	ok(c.SayTo(a, "q", []string{a}, "머지해", &cardSeq))
	if c.Asking(a) || ok(c.GetAgent(a)).NeedsInput != "" {
		t.Fatal("카드에 답장하면 닫혀야 함")
	}
	check(t, c.Ask(a, "측정할까요?", []string{"예", "아니오"}))
	ok(c.EchoPrompt(a, "응 측정해"))
	if c.Asking(a) {
		t.Fatal("CLI 창에 친 답으로 닫혀야 함")
	}
	check(t, c.Ask(a, "파일에 저장해 둘까요?", nil)) // 선택지 없는 질문(자동 카드)은 그 에이전트에게 한 말이면 답
	ok(c.SayTo(a, "q", []string{a}, "그래", nil))
	if c.Asking(a) || ok(c.GetAgent(a)).NeedsInput != "" {
		t.Fatal("글로 물은 질문은 사람의 말로 닫혀야 함")
	}
}

// 데몬을 다시 띄워도 백그라운드 작업 기록이 남는다.
func TestBackgroundSurvivesRestart(t *testing.T) {
	e := newEnv(t)
	c := e.core()
	a, _, _ := setup(t, c)
	check(t, c.BgStart(a, "b1", "측정", ""))
	check(t, c.Close())
	c2 := e.core()
	if bg := ok(c2.GetAgent(a)).Background; len(bg) != 1 || bg[0].ID != "b1" {
		t.Fatalf("재시작 뒤: %+v", bg)
	}
	check(t, c2.BgDone(a, []string{"b1"}, false))
	check(t, c2.Close())
	if bg := ok(e.core().GetAgent(a)).Background; len(bg) != 0 {
		t.Fatalf("지운 뒤 재시작: %+v", bg)
	}
}
