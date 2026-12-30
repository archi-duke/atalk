package core

import (
	"errors"
	"testing"
	"time"
)

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var e *Error
	if code == "" {
		if err != nil {
			t.Fatalf("오류가 없어야 함: %v", err)
		}
		return
	}
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("%s 여야 함: %v", code, err)
	}
}

func TestRoomRules(t *testing.T) {
	now := time.Now()
	root := t.TempDir()
	c, err := New(Options{Root: root, Now: func() time.Time { return now }})
	wantCode(t, err, "")
	defer func() { c.Close() }()
	reg := func(id string) string {
		r, err := c.Register(RegisterInput{Kind: "claude-code", SessionID: id, Name: &id})
		wantCode(t, err, "")
		return r.Agent.ID
	}
	owner, bot, other := reg("owner"), reg("bot"), reg("other")
	_, err = c.CreateRoom(owner, "r", "방", 0)
	wantCode(t, err, "")
	_, err = c.CreateRoom(other, "loose", "느슨한 방", 0)
	wantCode(t, err, "")
	_, err = c.Invite(owner, "r", bot)
	wantCode(t, err, "")
	_, err = c.RespondInvite(bot, "r", true)
	wantCode(t, err, "")

	kim := &Login{By: "sso", ID: "kim", Issuer: "https://sso"}
	say := func(l *Login, v *Verification) int {
		t.Helper()
		m, err := c.SayToV(owner, "r", []string{bot}, "해 줘", nil, v, l)
		wantCode(t, err, "")
		return m.Seq
	}
	seq := say(kim, nil)
	ask := func(cat string, f func(*ApprovalInput)) (Approval, error) {
		in := ApprovalInput{Agent: bot, RequestSeq: seq, Tool: "mcp__x__" + cat, Category: cat, Summary: "내용"}
		if f != nil {
			f(&in)
		}
		return c.RequestApproval("r", in)
	}
	must := func(a Approval, err error, status string) Approval {
		t.Helper()
		if err != nil || a.Status != status {
			t.Fatalf("%s 여야 함: %+v %v", status, a, err)
		}
		return a
	}

	// 기본 규칙
	v, err := c.RoomRules("r")
	if err != nil || len(v.Rules) != 7 || v.Rules["read"] != RuleAllow || v.Rules["write"] != RuleAsk || v.Rules["unknown"] != RuleAsk || v.Rules["delete"] != RuleAlwaysAsk {
		t.Fatalf("기본 규칙: %+v %v", v, err)
	}

	// 지시한 사람만 답할 수 있다: 로그인 없음, 다른 아이디, 다른 SSO 의 같은 아이디는 안 됨
	a, err := ask("write", nil)
	a = must(a, err, ApprovalPending)
	if a.Person.ID != "kim" || !a.CanAlways {
		t.Fatalf("승인: %+v", a)
	}
	for _, l := range []*Login{nil, {By: "sso", ID: "lee", Issuer: "https://sso"}, {By: "sso", ID: "kim", Issuer: "https://evil"}, {By: "sso", ID: "Kim", Issuer: "https://sso"}} {
		_, err := c.AnswerApproval("r", a.ID, true, true, l, nil)
		wantCode(t, err, "not_requester")
	}
	if rv, _ := c.GetRoom("r"); rv.Approvals != 1 {
		t.Fatalf("기다리는 승인 수: %d", rv.Approvals)
	}
	a, err = c.AnswerApproval("r", a.ID, true, true, kim, nil)
	if a = must(a, err, ApprovalAllowed); !a.Always {
		t.Fatal("항상 허용이 저장되지 않음")
	}
	_, err = c.AnswerApproval("r", a.ID, false, false, kim, nil)
	wantCode(t, err, "approval_done")

	// 저장된 허용: 같은 방·사람·에이전트·도구·종류에만, fresh 면 쓰지 않음
	a, err = ask("write", nil)
	if a = must(a, err, ApprovalAllowed); !a.Saved {
		t.Fatal("저장된 허용이 아님")
	}
	a, err = ask("write", func(in *ApprovalInput) { in.Fresh = true })
	if a = must(a, err, ApprovalPending); a.CanAlways {
		t.Fatal("fresh 에는 항상 허용이 없어야 함")
	}
	_, err = c.AnswerApproval("r", a.ID, true, true, kim, nil)
	wantCode(t, err, "no_always")
	a, err = ask("write", func(in *ApprovalInput) { in.Tool = "mcp__x__other" })
	must(a, err, ApprovalPending)
	a, err = ask("unknown", func(in *ApprovalInput) { in.Tool = "mcp__x__write" }) // 종류가 바뀐 도구
	must(a, err, ApprovalPending)
	leeSeq := say(&Login{By: "sso", ID: "lee", Issuer: "https://sso"}, nil)
	a, err = ask("write", func(in *ApprovalInput) { in.RequestSeq = leeSeq })
	must(a, err, ApprovalPending)

	// 매번 물음과 바로 함: 요청이 오면 카드, 항상 허용 없음
	for _, cat := range []string{"delete", "read"} {
		a, err = ask(cat, nil)
		if a = must(a, err, ApprovalPending); a.CanAlways {
			t.Fatalf("%s 에는 항상 허용이 없어야 함", cat)
		}
	}

	// 같은 request_id 면 같은 승인, 내용이 다르면 거절
	a1, err := ask("delete", func(in *ApprovalInput) { in.RequestID = "p1" })
	must(a1, err, ApprovalPending)
	a2, err := ask("delete", func(in *ApprovalInput) { in.RequestID = "p1" })
	if must(a2, err, ApprovalPending); a1.ID != a2.ID {
		t.Fatal("같은 물음에 카드가 둘")
	}
	_, err = ask("delete", func(in *ApprovalInput) { in.RequestID = "p1"; in.Summary = "다른 내용" })
	wantCode(t, err, "request_id_reused")

	// 받을 수 없는 요청
	noLogin := say(nil, nil)
	for code, f := range map[string]func(*ApprovalInput){
		"no_person":        func(in *ApprovalInput) { in.RequestSeq = noLogin },
		"no_request":       func(in *ApprovalInput) { in.RequestSeq = 9999 },
		"bad_category":     func(in *ApprovalInput) { in.Category = "hack" },
		"bad_tool":         func(in *ApprovalInput) { in.Tool = " " },
		"summary_too_long": func(in *ApprovalInput) { in.Summary = string(make([]byte, maxSummaryLen+1)) },
		"not_member":       func(in *ApprovalInput) { in.Agent = other },
		"not_addressed":    func(in *ApprovalInput) { in.Agent = owner },
	} {
		_, err := ask("write", f)
		wantCode(t, err, code)
	}

	// 취소는 요청한 에이전트만, 만료는 30분
	_, err = c.CancelApproval("r", a1.ID, owner)
	wantCode(t, err, "not_requester")
	a, err = c.CancelApproval("r", a1.ID, bot)
	must(a, err, ApprovalCancelled)
	late, err := ask("delete", nil)
	must(late, err, ApprovalPending)
	now = now.Add(approvalTTL + time.Second)
	_, err = c.AnswerApproval("r", late.ID, true, false, kim, nil)
	wantCode(t, err, "approval_done")
	late, err = c.GetApproval("r", late.ID)
	must(late, err, ApprovalExpired)
	wantCode(t, c.Sweep(), "")
	if rv, _ := c.GetRoom("r"); rv.Approvals != 0 {
		t.Fatalf("만료 뒤에도 남은 승인: %d", rv.Approvals)
	}

	// 규칙 바꾸기: 방장은 자기 사용자의 지시로 조이기만, 풀기·복사는 패스키로 확인된 최근 지시 하나에 한 번
	set := func(agent string, n int, rules map[string]string, from string) error {
		_, err := c.SetRules("r", SetRulesInput{Agent: agent, Seq: n, Rules: rules, CopyFrom: from})
		return err
	}
	tight, open := map[string]string{"write": RuleAlwaysAsk}, map[string]string{"write": RuleAllow}
	pk := &Verification{By: "passkey", Key: "폰"}
	plain := say(kim, nil)
	wantCode(t, set(bot, plain, tight, ""), "not_owner")
	wantCode(t, set(owner, 0, tight, ""), "no_instruction")
	botSay, err := c.SayToV(bot, "r", []string{owner}, "풀어", nil, pk, kim) // 다른 에이전트의 사람이 한 말
	wantCode(t, err, "")
	wantCode(t, set(owner, botSay.Seq, tight, ""), "no_instruction")
	wantCode(t, set(owner, plain, open, ""), "not_verified")
	wantCode(t, set(owner, plain, nil, "loose"), "not_verified")
	wantCode(t, set(owner, plain, map[string]string{"write": "never"}, ""), "bad_rules")
	old := say(kim, pk)
	now = now.Add(loosenWindow + time.Second)
	wantCode(t, set(owner, old, open, ""), "instruction_old")
	wantCode(t, set(owner, plain, tight, ""), "")
	if ap, _ := c.RoomApprovals("r"); len(ap.Grants) != 0 {
		t.Fatalf("매번 물음으로 조이면 저장된 허용이 지워져야 함: %+v", ap.Grants)
	}
	ok := say(kim, pk)
	wantCode(t, set(owner, ok, map[string]string{"write": RuleAsk}, ""), "")
	wantCode(t, set(owner, ok, open, ""), "instruction_used")
	a, err = ask("write", nil) // 다시 풀어도 예전 허용은 살아나지 않음
	a = must(a, err, ApprovalPending)

	// 카드가 떠 있는 동안 조이면 "항상 허용"을 골라도 이번 한 번만
	wantCode(t, set(owner, plain, tight, ""), "")
	a, err = c.AnswerApproval("r", a.ID, true, true, kim, nil)
	if a = must(a, err, ApprovalAllowed); a.Always {
		t.Fatal("조인 뒤에는 저장하지 않아야 함")
	}

	// 사람의 화면: 조이기는 되고, 풀기·복사는 사람이 확인된 화면에서만
	_, err = c.SetRules("r", SetRulesInput{Rules: open})
	wantCode(t, err, "loosen_denied")
	_, err = c.SetRules("r", SetRulesInput{Rules: map[string]string{"read": RuleAsk}})
	wantCode(t, err, "")
	_, err = c.SetRules("r", SetRulesInput{CopyFrom: "loose"})
	wantCode(t, err, "loosen_denied")
	_, err = c.SetRules("r", SetRulesInput{CopyFrom: "loose", CanLoosen: true, Login: kim})
	wantCode(t, err, "")
	ap, err := c.RoomApprovals("r")
	wantCode(t, err, "")
	if v, _ := c.RoomRules("r"); v.Rules["read"] != RuleAllow || v.Rules["write"] != RuleAsk || len(ap.Log) != 5 || ap.Log[0].Copy != "loose" || ap.Log[0].By != "kim(사람)" {
		t.Fatalf("복사한 규칙과 기록: %+v %+v", v, ap.Log)
	}

	// 다시 띄워도 규칙과 허용이 남고, 허용은 거두거나 30일이 지나면 없어진다
	a, err = ask("write", nil)
	a = must(a, err, ApprovalPending)
	_, err = c.AnswerApproval("r", a.ID, true, true, kim, pk)
	wantCode(t, err, "")
	wantCode(t, c.Close(), "")
	c, err = New(Options{Root: root, Now: func() time.Time { return now }})
	wantCode(t, err, "")
	a, err = ask("write", nil)
	must(a, err, ApprovalAllowed)
	ap, _ = c.RoomApprovals("r")
	if len(ap.Grants) != 1 {
		t.Fatalf("허용: %+v", ap.Grants)
	}
	wantCode(t, c.RevokeGrant("loose", ap.Grants[0].ID), "no_grant")
	wantCode(t, c.RevokeGrant("r", ap.Grants[0].ID), "")
	a, err = ask("write", nil)
	a = must(a, err, ApprovalPending)
	_, err = c.AnswerApproval("r", a.ID, true, true, kim, nil)
	wantCode(t, err, "")
	now = now.Add(grantTTL + time.Second)
	a, err = ask("write", nil)
	must(a, err, ApprovalPending)

	// 지운 방의 ID 는 다시 못 쓰고, 휴지통에서 되살린 방에도 옛 승인·기록이 없다
	_, err = c.DeleteRoom("r")
	wantCode(t, err, "")
	_, err = c.CreateRoom(owner, "r", "방", 0)
	wantCode(t, err, "room_id_used")
	_, err = c.RestoreRoom(c.TrashList()[0].ID)
	wantCode(t, err, "")
	if ap, _ := c.RoomApprovals("r"); len(ap.Pending)+len(ap.Grants)+len(ap.Log) != 0 {
		t.Fatalf("옛 승인이 남음: %+v", ap)
	}
}
