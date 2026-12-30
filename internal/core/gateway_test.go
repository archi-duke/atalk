package core

import (
	"testing"
	"time"
)

func gwCard(sid, name string) RegisterInput {
	return RegisterInput{Kind: "agentd", SessionID: sid, Name: s(name), Host: &Host{ID: "server", Name: "서버", OS: "linux"}, WorkspaceID: "ws1"}
}

// 공용 연결: 토큰 하나로 카드 여럿, 초대마다 그 방용 새 카드. 대표 카드는 옮겨 가지 않는다.
func TestGateway(t *testing.T) {
	e := newEnv(t)
	c := e.core()
	_, err := c.PairGateway("Bad Name")
	wantCode(t, err, "invalid_gateway")
	tok := ok(c.PairGateway("hub"))
	if c.RemoteGateway(tok) != "hub" || c.RemoteAgent(tok) != "" || c.RemoteGateway("x") != "" {
		t.Fatal("토큰 확인")
	}
	lead := ok(c.Register(RegisterInput{Kind: "claude-code", SessionID: "lead", Pid: i(100)})).Agent.ID
	for _, r := range []string{"r1", "r2"} { // 방장은 방 하나에만 있으므로 r2 는 다른 방장
		o := lead
		if r == "r2" {
			o = ok(c.Register(RegisterInput{Kind: "claude-code", SessionID: "lead2", Pid: i(200)})).Agent.ID
		}
		ok(c.CreateRoom(o, r, r, 0))
	}
	base := ok(c.GatewayRegister("hub", gwCard("zero", "ZeroOne"), nil)).Agent
	other := ok(c.GatewayRegister("hub", gwCard("jira", "GoJIRA"), nil)).Agent
	if base.Local || base.Gateway != "hub" || base.Room != nil || base.Status != "waiting" || base.WorkspaceID != "" {
		t.Fatalf("대표 카드: %+v", base)
	}
	// 남의 카드는 등록할 수 없고, 다른 연결도 이 카드를 가져갈 수 없다
	_, err = c.GatewayRegister("hub", RegisterInput{Kind: "claude-code", SessionID: "lead"}, nil)
	wantCode(t, err, "agent_exists")
	_, err = c.GatewayRegister("hub2", gwCard("zero", "x"), nil)
	wantCode(t, err, "agent_exists")
	_, _, err = c.PairRemote(gwCard("zero", "x"))
	wantCode(t, err, "agent_exists")
	_, err = c.EnterLobby(gwCard("zero", "x"), "0123456789abcdef", "123456", "1.1.1.1")
	wantCode(t, err, "agent_exists")

	// 초대 없이는 방에 들어갈 수 없다
	inv := func(room string) *GatewayInvite { return &GatewayInvite{Agent: base.ID, Room: room} }
	_, err = c.GatewayRegister("hub", gwCard("z-r1", ""), inv("r1"))
	wantCode(t, err, "no_invite")
	if _, err := c.GetAgent("agentd_z-r1"); err == nil {
		t.Fatal("초대가 없으면 카드도 만들지 않아야 함")
	}
	_, err = c.RequestJoin(base.ID, "r1", "")
	wantCode(t, err, "invite_only")
	_, err = c.CreateRoom(base.ID, "mine", "", 0)
	wantCode(t, err, "invite_only")

	ok(c.Invite("", "r1", base.ID))
	p := ok(c.Pending(base.ID))
	if len(p.Invites) != 1 || !p.Invites[0].NewCard || p.Invites[0].Agent != base.ID {
		t.Fatalf("초대 표시: %+v", p.Invites)
	}
	_, err = c.RespondInvite(base.ID, "r1", true)
	wantCode(t, err, "new_card_required")
	// 다른 연결·다른 대표 카드는 이 초대를 쓸 수 없다
	_, err = c.GatewayRegister("hub2", gwCard("evil", ""), inv("r1"))
	wantCode(t, err, "forbidden_agent")
	_, err = c.GatewayRegister("hub", gwCard("evil", ""), &GatewayInvite{Agent: other.ID, Room: "r1"})
	wantCode(t, err, "no_invite")
	_, err = c.GatewayRegister("hub", gwCard("jira", ""), inv("r1"))
	wantCode(t, err, "agent_exists")

	in := gwCard("z-r1", "")
	in.Name = nil
	c1 := ok(c.GatewayRegister("hub", in, inv("r1"))).Agent
	if c1.Room == nil || *c1.Room != "r1" || c1.CloneOf != base.ID || c1.CloneRoom != "r1" || c1.Name != "ZeroOne" || !c1.Intro {
		t.Fatalf("방용 카드: %+v", c1)
	}
	if ms := ok(c.ReadMessages("r1", 0, 100)); ms[len(ms)-1].Body != "ZeroOne 입장 (사용자 초대)" {
		t.Fatalf("입장 줄: %q", ms[len(ms)-1].Body)
	}
	if v := ok(c.GetAgent(base.ID)); v.Room != nil {
		t.Fatal("대표 카드는 방에 들어가지 않음")
	}
	ok(c.GatewayRegister("hub", in, inv("r1"))) // 응답을 못 받아 다시 불러도 성공
	_, err = c.GatewayRegister("hub", gwCard("z-again", ""), inv("r1"))
	wantCode(t, err, "no_invite") // 초대 하나로 카드 하나
	_, err = c.Invite("", "r1", base.ID)
	wantCode(t, err, "already_member")

	// 방용 카드를 다른 방에서 초대 → 대표 카드 앞으로, 그 카드는 그대로
	ok(c.Invite("claude-code_lead2", "r2", c1.ID))
	c2 := ok(c.GatewayRegister("hub", gwCard("z-r2", "ZeroOne"), inv("r2"))).Agent
	if *c2.Room != "r2" || *ok(c.GetAgent(c1.ID)).Room != "r1" {
		t.Fatal("방마다 카드 하나씩")
	}
	_, err = c.RequestJoin(c1.ID, "r2", "")
	wantCode(t, err, "invite_only")

	// 등록이 실패하면 초대가 남아 있다
	ok(c.Invite(lead, "r1", other.ID))
	bad := gwCard("j-r1", "")
	bad.Kind = "BAD KIND"
	if _, err = c.GatewayRegister("hub", bad, &GatewayInvite{Agent: other.ID, Room: "r1"}); err == nil {
		t.Fatal("잘못된 kind")
	}
	ok(c.GatewayRegister("hub", gwCard("j-r1", ""), &GatewayInvite{Agent: other.ID, Room: "r1"}))

	// 카드 내리기: 자기 것만
	wantCode(t, c.GatewayRemove("hub2", c1.ID), "forbidden_agent")
	wantCode(t, c.GatewayRemove("hub", lead), "forbidden_agent")
	check(t, c.GatewayRemove("hub", c1.ID))
	ok(c.Invite("", "r1", base.ID)) // 내린 뒤 다시 초대하면 새 카드로
	ok(c.GatewayRegister("hub", gwCard("z-r1", ""), inv("r1")))

	// 데몬을 다시 시작해도 그대로, 다시 연결하면 예전 토큰만 무효
	_ = c.Close()
	c = e.core()
	if c.RemoteGateway(tok) != "hub" || !c.GatewayOwns("hub", "agentd_z-r1") {
		t.Fatal("다시 시작한 뒤에도 연결·카드가 남아야 함")
	}
	tok2 := ok(c.PairGateway("hub"))
	if c.RemoteGateway(tok) != "" || c.RemoteGateway(tok2) != "hub" || ok(c.GetAgent("agentd_z-r1")).Room == nil {
		t.Fatal("다시 연결")
	}
	if g := ok(c.Gateways()); len(g) != 1 || g[0].Cards != 5 || g[0].InRooms != 3 {
		t.Fatalf("목록: %+v", g)
	}
	// 끊으면 딸린 카드가 모두 끊긴다
	check(t, c.RevokeGateway("hub"))
	if c.RemoteGateway(tok2) != "" || ok(c.GetAgent(base.ID)).Status != "offline" || ok(c.GetAgent("agentd_z-r1")).Status != "away" {
		t.Fatal("끊기")
	}
	wantCode(t, c.RevokeGateway("hub"), "not_connected")
}

// 커넥터를 다시 띄우면 방용 카드를 초대 없이 같은 session_id 로 다시 등록해 돌아온다.
// id 는 session_id 로 정해지므로 카드가 지워졌어도 같은 id 가 온다 — 돌아왔는지는 응답의 room 으로 본다.
func TestGatewayRoomCardReturns(t *testing.T) {
	e := newEnv(t)
	c := e.core()
	lead := ok(c.Register(RegisterInput{Kind: "claude-code", SessionID: "lead", Pid: i(100)})).Agent.ID
	ok(c.CreateRoom(lead, "r1", "", 0))
	ok(c.PairGateway("hub"))
	base := ok(c.GatewayRegister("hub", gwCard("zero", "ZeroOne"), nil)).Agent.ID
	ok(c.Invite("", "r1", base))
	card := gwCard("z-r1", "ZeroOne")
	id := ok(c.GatewayRegister("hub", card, &GatewayInvite{Agent: base, Room: "r1"})).Agent.ID
	back := func(when string) {
		t.Helper()
		res := ok(c.GatewayRegister("hub", card, nil))
		v := ok(c.GetAgent(id))
		if res.Created || res.Agent.ID != id || v.Room == nil || *v.Room != "r1" || v.Status != "in_room" || v.CloneOf != base || v.CloneRoom != "r1" {
			t.Fatalf("%s: created=%v %+v", when, res.Created, v)
		}
	}
	check(t, c.MarkAway(id, "connector_stop"))
	if v := ok(c.GetAgent(id)); v.Status != "away" {
		t.Fatalf("자리 비움: %s", v.Status)
	}
	back("자리 비움에서 복귀")
	ms := ok(c.ReadMessages("r1", 0, 100))
	if b := ms[len(ms)-1].Body; b != "ZeroOne 복귀" {
		t.Fatalf("복귀 줄: %q", b)
	}
	back("이미 방에 있을 때")
	// 유예가 지나 자동 퇴장 → last_room 이 남고, 다시 등록하면 그 방으로
	check(t, c.MarkAway(id, "connector_stop"))
	e.clock = e.clock.Add(2 * time.Minute)
	check(t, c.Sweep())
	if v := ok(c.GetAgent(id)); v.Room != nil || v.LastRoom != "r1" {
		t.Fatalf("자동 퇴장: room=%v last_room=%q", v.Room, v.LastRoom)
	}
	back("자동 퇴장 뒤")
	// 직접 나갔으면 last_room 이 비고, 다시 등록해도 방에 들어가지 않는다
	check(t, c.Leave(id, "내보냄"))
	if v := ok(c.GetAgent(id)); v.LastRoom != "" {
		t.Fatalf("나감: last_room=%q", v.LastRoom)
	}
	if res := ok(c.GatewayRegister("hub", card, nil)); res.Agent.Room != nil {
		t.Fatal("나간 방으로는 돌아가지 않음")
	}
	// 카드를 내린 뒤 → 같은 id 의 새 카드, 방에는 없음
	check(t, c.GatewayRemove("hub", id))
	if res := ok(c.GatewayRegister("hub", card, nil)); !res.Created || res.Agent.ID != id || res.Agent.Room != nil {
		t.Fatalf("내린 카드: created=%v %+v", res.Created, res.Agent)
	}
}
