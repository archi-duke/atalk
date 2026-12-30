package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"atalk/internal/client"
	"atalk/internal/core"
)

// 공용 연결의 원격 포트 흐름: 이름 붙인 코드 → 토큰 하나 → 카드 여럿 → 초대로 방용 카드 → 메시지 → 끊기.
func TestGatewayRemote(t *testing.T) {
	t.Setenv("ATALK_CONFIG_DIR", t.TempDir())
	srv, err := New(Options{Root: t.TempDir(), Addr: "127.0.0.1:0", MachineID: "host-pc", RemoteDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	port, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	lc := client.New(fmt.Sprintf("http://127.0.0.1:%d", port))
	rp, err := srv.StartRemote(0)
	must(err)
	url := fmt.Sprintf("https://127.0.0.1:%d", rp)
	lead, err := lc.Register(core.RegisterInput{Kind: "claude-code", SessionID: "lead"})
	must(err)
	L := lead.Agent.ID
	_, err = lc.CreateRoom(L, "r", "방")
	must(err)

	// 코드는 용도대로만: 보통 코드로 공용 연결을, 공용 코드로 다른 이름이나 에이전트 연결을 만들 수 없다
	plain, err := lc.NewPairCode()
	must(err)
	if _, _, err := client.PairGateway(url, plain.Code, "hub"); err == nil {
		t.Fatal("보통 코드로 공용 연결을 만들 수 없음")
	}
	pc, err := lc.NewGatewayCode("hub")
	must(err)
	if _, _, err := client.PairGateway(url, pc.Code, "other"); err == nil {
		t.Fatal("다른 이름으로 쓸 수 없음")
	}
	if _, _, err := client.Pair(client.PairInput{URL: url, Code: pc.Code, Card: core.RegisterInput{Kind: "x", SessionID: "1"}, Host: core.Host{ID: "g"}}); err == nil {
		t.Fatal("공용 코드로 에이전트를 연결할 수 없음")
	}
	g, _, err := client.PairGateway(url, pc.Code, "hub")
	must(err)
	if _, _, err := client.PairGateway(url, pc.Code, "hub"); err == nil {
		t.Fatal("코드는 한 번만")
	}
	if len(client.Conns()) != 0 {
		t.Fatal("공용 연결 파일은 에이전트 연결 목록에 섞이지 않음")
	}

	hc := client.NewRemote(&client.RemoteConn{URL: g.URL, Fingerprint: g.Fingerprint}).HTTP
	do := func(want int, card, method, path string, body any) map[string]any {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, url+path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+g.Token)
		if card != "" {
			req.Header.Set("X-ATalk-Agent", card)
		}
		res, err := hc.Do(req)
		must(err)
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		if res.StatusCode != want {
			t.Fatalf("%s %s → %d (기대 %d) %v", method, path, res.StatusCode, want, out)
		}
		return out
	}
	id := func(m map[string]any) string { return m["agent"].(map[string]any)["id"].(string) }
	A := id(do(200, "", "POST", "/agents", map[string]any{"kind": "agentd", "session_id": "a", "name": "에이"}))
	id(do(200, "", "POST", "/agents", map[string]any{"kind": "agentd", "session_id": "b", "name": "비"}))

	// 헤더가 없거나 남의 카드면 거절
	do(400, "", "GET", "/agents/"+A+"/wait?timeout=1", nil)
	do(403, L, "GET", "/agents/"+L+"/unread", nil)
	do(403, L, "POST", "/rooms/r/messages", map[string]any{"body": "사칭"})
	do(403, A, "GET", "/agents/agentd_b/unread", nil)
	do(403, A, "POST", "/rooms/r/messages", map[string]any{"agent": "agentd_b", "body": "x"})
	do(403, "", "DELETE", "/agents/"+L, nil)
	do(403, A, "POST", "/remote/spawn", map[string]any{"card": map[string]any{"kind": "x", "session_id": "y"}})
	do(409, A, "POST", "/rooms", map[string]any{"room_id": "mine"})
	do(409, "", "POST", "/agents", map[string]any{"kind": "claude-code", "session_id": "lead"})

	// 방장이 초대 → 대표 카드의 wait 에 new_card 초대 → 그 초대로 새 카드
	must(lc.Invite(L, "r", A))
	w := do(200, A, "GET", "/agents/"+A+"/wait?timeout=5&ack=1", nil)
	inv := w["pending"].(map[string]any)["invites"].([]any)[0].(map[string]any)
	if inv["new_card"] != true || inv["agent"] != A || inv["room"] != "r" {
		t.Fatalf("초대: %v", inv)
	}
	do(409, A, "POST", "/rooms/r/invites/respond", map[string]any{"accept": true})
	R := do(200, "", "POST", "/agents", map[string]any{"kind": "agentd", "session_id": "a-r", "invite": map[string]any{"agent": A, "room": "r"}})
	ag := R["agent"].(map[string]any)
	if ag["room"] != "r" || ag["clone_of"] != A || ag["name"] != "에이" {
		t.Fatalf("방용 카드: %v", ag)
	}
	AR := id(R)
	do(200, AR, "POST", "/rooms/r/messages", map[string]any{"body": "안녕하세요"})
	do(403, A, "GET", "/rooms/r/messages", nil) // 대표 카드로는 방을 볼 수 없음
	do(200, AR, "GET", "/rooms/r/messages", nil)
	do(200, AR, "POST", "/agents/"+AR+"/activity", map[string]any{"busy": true})

	st, err := lc.RemoteStatus()
	must(err)
	if len(st.Gateways) != 1 || st.Gateways[0].Cards != 3 || st.Gateways[0].InRooms != 1 {
		t.Fatalf("상태: %+v", st.Gateways)
	}
	do(200, "", "DELETE", "/agents/"+AR, nil)
	if _, err := lc.Agent(AR); err == nil {
		t.Fatal("내린 카드가 남음")
	}
	must(g.Disconnect())
	do(401, A, "GET", "/agents/"+A+"/unread", nil)
	if _, err := client.LoadGateway("hub"); err == nil {
		t.Fatal("연결 파일이 남음")
	}
}
