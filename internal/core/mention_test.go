package core

import (
	"strings"
	"testing"
)

func TestSplitMentions(t *testing.T) {
	names := []string{"오픈", "오픈 1", "리뷰어", "Test Bot", "a,b"}
	for in, want := range map[string]string{
		"안녕":             "|안녕",
		"@오픈 1 안녕":       "오픈 1|안녕",
		"@오픈 2 안녕":       "오픈|2 안녕",
		"@\"오픈\" 1 안녕":   "오픈|1 안녕",
		"@\"오픈 1\"안녕":    "오픈 1|안녕",
		"@오픈 1 @리뷰어 둘 다": "오픈 1;리뷰어|둘 다",
		"@오픈 1,리뷰어 둘 다":  "오픈 1;리뷰어|둘 다",
		"@오픈 1, 안녕":      "오픈 1|안녕",
		"@리뷰어,@오픈 안녕":    "리뷰어;오픈|안녕",
		"@test bot hi":   "test bot|hi",
		"@오픈 1\n안녕":      "오픈 1|안녕",
		"@오픈 10 안녕":      "오픈|10 안녕",
		"@a,b 안녕":        "a,b|안녕",
		"@모두 안녕":         "모두|안녕",
		"@없음 hi":         "없음|hi",
		"@ 안녕":           "|안녕",
		"@\"닫지 않음 hi":    "\"닫지|않음 hi",
		"메일은 a@b.c 로":    "|메일은 a@b.c 로",
		"@오픈 1":          "오픈 1|",
	} {
		m, body := SplitMentions(in, names...)
		if got := strings.Join(m, ";") + "|" + body; got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

func TestSayTo(t *testing.T) {
	c := newEnv(t).core()
	a, b, x := setup(t, c)
	ok(c.CreateRoom(a, "w", "", 0))
	ok(c.Invite(a, "w", b))
	ok(c.RespondInvite(b, "w", true))
	ok(c.UpdateCard(b, CardPatch{Name: ptr("오픈 1")}))
	if m := ok(c.SayTo(a, "w", []string{b, b}, " @오픈 1 은 글자 그대로 ", nil)); len(m.To) != 1 || m.To[0] != b || m.Body != "@오픈 1 은 글자 그대로" || m.Human == "" {
		t.Fatalf("%+v", m)
	}
	if m := ok(c.SayTo(a, "w", []string{}, "모두", nil)); len(m.To) != 0 {
		t.Fatalf("방 전체: %v", m.To)
	}
	if _, err := c.SayTo(a, "w", []string{x}, "hi", nil); err == nil {
		t.Fatal("방에 없는 에이전트")
	}
	if _, err := c.SayTo(a, "w", []string{b}, " ", nil); err == nil {
		t.Fatal("빈 글")
	}
	if m := ok(c.Say(a, "w", "@오픈 1 안녕")); len(m.To) != 1 || m.To[0] != b || m.Body != "안녕" {
		t.Fatalf("%+v", m)
	}
}
