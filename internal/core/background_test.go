package core

import (
	"testing"
	"time"
)

func TestBackgroundTasks(t *testing.T) {
	e := newEnv(t)
	c := e.core()
	a, _, _ := setup(t, c)
	check(t, c.BgStart(a, "b1", "측정 20회"))
	check(t, c.BgStart(a, "b2", "CI 기다림"))
	check(t, c.BgStart(a, "b1", "측정 20회 (다시)")) // 같은 번호는 하나로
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
	check(t, c.BgStart(a, "b3", "x"))
	check(t, c.BgDone(a, nil, true))
	if bg := ok(c.GetAgent(a)).Background; len(bg) != 0 {
		t.Fatalf("전부 지움: %+v", bg)
	}
	nok(t, c.BgStart(a, " ", "x"), "작업 번호")
}
