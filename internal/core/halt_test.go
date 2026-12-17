package core

import (
	"errors"
	"testing"
)

func TestHalt(t *testing.T) {
	e := newEnv(t)
	c := e.core()
	a, _, _ := setup(t, c)
	var ce *Error
	if err := c.RequestHalt(a); !errors.As(err, &ce) || ce.Code != "not_busy" {
		t.Fatalf("일하지 않으면 거절: %v", err)
	}
	check(t, c.SetActivity(a, true))
	check(t, c.RequestHalt(a))
	if !c.Halting(a) || !ok(c.GetAgent(a)).Halting {
		t.Fatal("긴급 중지가 걸려야 함")
	}
	check(t, c.SetDoing(a, "Bash: go test")) // 일을 이어 가도 그대로
	if !c.Halting(a) {
		t.Fatal("도구를 써도 턴이 끝날 때까지 유지")
	}
	check(t, c.SetActivity(a, false))
	if c.Halting(a) || ok(c.GetAgent(a)).Halting {
		t.Fatal("턴이 끝나면 풀림")
	}
}
