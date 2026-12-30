package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"atalk/internal/client"
	"atalk/internal/core"
	"atalk/internal/paths"
)

// runRemote: 호스트 PC 에서 원격 포트를 관리한다 (로컬 데몬 관리 API).
func runRemote(lc *client.Client, at args, out func(any, string)) {
	sub := "status"
	if len(at.pos) > 0 {
		sub = at.pos[0]
	}
	switch sub {
	case "on", "off":
		st, err := lc.SetRemote(sub == "on", at.num("port", 0))
		check(err)
		out(st, remoteStatusText(st))
	case "status":
		st, err := lc.RemoteStatus()
		check(err)
		out(st, remoteStatusText(st))
	case "code":
		if gw := at.str("gateway"); gw != "" {
			pc, err := lc.NewGatewayCode(gw)
			check(err)
			lines := []string{"공용 연결 " + gw + " 의 참여 코드 (한 번만 쓸 수 있음, 10분 뒤 만료):", "  " + pc.Code, "", "커넥터가 있는 PC 에서 실행:"}
			for _, u := range pc.URLs {
				lines = append(lines, "  atalk connect "+u+" --code "+pc.Code+" --gateway "+gw)
			}
			lines = append(lines, "이 연결은 확인 없이 카드를 여럿 등록할 수 있습니다. 방에는 초대해야 들어옵니다.")
			out(pc, strings.Join(lines, "\n"))
			return
		}
		pc, err := lc.NewPairCode()
		check(err)
		var lines []string
		lines = append(lines, "참여 코드 (한 번만 쓸 수 있음, 10분 뒤 만료):", "  "+pc.Code, "", "연결할 PC 의 에이전트에서 실행:")
		if len(pc.URLs) == 0 {
			lines = append(lines, "  atalk connect https://<이 PC 주소>:<포트> --code "+pc.Code)
		}
		for _, u := range pc.URLs {
			lines = append(lines, "  atalk connect "+u+" --code "+pc.Code)
		}
		out(pc, strings.Join(lines, "\n"))
	case "web":
		if len(at.pos) > 1 && at.pos[1] == "logout" {
			n, err := lc.ClearWebLogins()
			check(err)
			out(map[string]int{"logged_out": n}, fmt.Sprintf("웹 화면 로그인 %d개를 끊음", n))
			return
		}
		if len(at.pos) > 1 && at.pos[1] == "google" {
			runWebGoogle(lc, at, out)
			return
		}
		if len(at.pos) > 1 && at.pos[1] == "sso" {
			runWebSSO(lc, at, out)
			return
		}
		if len(at.pos) > 1 && at.pos[1] == "auth" {
			runWebAuth(lc, at, out)
			return
		}
		if len(at.pos) > 1 && (at.pos[1] == "users" || at.pos[1] == "admin") {
			runWebUsers(lc, at, out)
			return
		}
		pc, err := lc.NewWebCode()
		check(err)
		lines := []string{"웹 화면 로그인 코드 (한 번만 쓸 수 있음, 10분 뒤 만료):", "  " + pc.Code, "", "브라우저에서 열기 (자체 서명 인증서라 처음 한 번 경고가 뜸):"}
		for _, u := range pc.URLs {
			lines = append(lines, "  "+u+"?code="+pc.Code)
		}
		lines = append(lines, "  (공유기 밖에서는 공인 IP 주소 + 같은 포트, 포트 포워딩 필요)", "로그인은 30일 유지. 모두 끊기: atalk remote web logout")
		out(pc, strings.Join(lines, "\n"))
	case "revoke":
		if gw := at.str("gateway"); gw != "" {
			check(lc.RevokeGateway(gw))
			out(map[string]bool{"ok": true}, "공용 연결 "+gw+" 을(를) 끊음 (토큰 철회, 딸린 카드 모두)")
			return
		}
		agent := at.arg(1, "AGENT")
		check(lc.RevokeRemote(agent))
		out(map[string]bool{"ok": true}, agent+" 원격 연결을 끊음 (토큰 철회)")
	case "lobby":
		switch at.arg(1, "on|off|kick AGENT") {
		case "on", "off":
			st, err := lc.SetLobby(at.pos[1] == "on")
			check(err)
			out(st, remoteStatusText(st))
		case "kick":
			agent := at.arg(2, "AGENT")
			check(lc.KickLobby(agent))
			out(map[string]bool{"ok": true}, agent+" 를 대기실에서 내보냄")
		default:
			fail("bad_arg", "atalk remote lobby on|off|kick AGENT")
		}
	default:
		fail("bad_arg", "atalk remote on|off|status|code [--gateway 이름]|web [logout]|revoke AGENT|--gateway 이름|lobby on|off|kick AGENT")
	}
}

func remoteStatusText(st client.RemoteStatus) string {
	var b strings.Builder
	if st.Enabled {
		fmt.Fprintf(&b, "원격 포트: 켜짐 (HTTPS %d)\n", st.Port)
		for _, a := range st.Addresses {
			fmt.Fprintf(&b, "  https://%s:%d\n", a, st.Port)
		}
	} else {
		fmt.Fprintf(&b, "원격 포트: 꺼짐 (켜기: atalk remote on [--port %d])\n", st.SavedPort)
	}
	if st.Fingerprint != "" {
		fmt.Fprintf(&b, "인증서 지문: %s\n", st.Fingerprint)
	}
	if st.LobbyOn {
		b.WriteString("대기실: 받음 (다른 PC 에서 코드 없이 atalk connect → 여기서 초대하면 들어옴. 끄기: atalk remote lobby off)\n")
	} else {
		b.WriteString("대기실: 받지 않음 (참여 코드로만 연결. 켜기: atalk remote lobby on)\n")
	}
	for _, a := range st.Lobby {
		where := ""
		if a.Host != nil {
			where = a.Host.Name
		}
		fmt.Fprintf(&b, "  대기 중 %s  %q  %s  확인 숫자 %s  주소 %s\n", a.ID, a.Name, where, a.Lobby.Confirm, a.Lobby.IP)
	}
	if len(st.Connections) == 0 {
		b.WriteString("연결된 원격 에이전트: 없음")
	} else {
		b.WriteString("연결된 원격 에이전트:")
		for _, c := range st.Connections {
			where := ""
			if c.Host != nil {
				where = c.Host.Name
			}
			fmt.Fprintf(&b, "\n  %s  %q  %s  [%s]  마지막 요청 %s", c.Agent, c.Name, where, c.Status, orText(c.LastSeen, "-"))
		}
	}
	for _, g := range st.Gateways {
		fmt.Fprintf(&b, "\n공용 연결 %s: 카드 %d개 (방에 %d개)  마지막 요청 %s", g.Name, g.Cards, g.InRooms, orText(g.LastSeen, "-"))
	}
	return b.String()
}

// runConnect: 이 에이전트를 다른 PC 의 데몬에 연결한다. 네임카드(이름·설명·능력·작업 이름)를 원격에 등록하고 토큰을 저장한다.
func runConnect(lc *client.Client, a, at args, me func() string, out func(any, string)) {
	u := at.arg(0, "URL (https://PC:7421)")
	code := a.str("code")                 // 없으면 대기실로 (그 PC 에서 초대하면 들어감)
	if gw := a.str("gateway"); gw != "" { // 공용 연결: 에이전트가 아니라 커넥터의 연결 파일을 만든다
		g, path, err := client.PairGateway(u, code, gw)
		check(err)
		out(map[string]any{"ok": true, "gateway": g.Gateway, "url": g.URL, "host": g.HostName, "file": path},
			fmt.Sprintf("%s (%s) 에 공용 연결 %s 을(를) 만듦\n연결 파일: %s\n끊기: atalk disconnect --gateway %s", orText(g.HostName, "원격 PC"), g.URL, g.Gateway, path, g.Gateway))
		return
	}
	id := me()
	if client.LoadConn(id) != nil {
		fail("already_connected", "이미 원격 데몬에 연결돼 있음 (atalk disconnect 뒤에 다시)")
	}
	if old := client.LoadLobby(id); old != nil {
		_ = old.Leave()
	}
	kind, sid, ok := strings.Cut(id, "_")
	if !ok || !core.IsValidKind(kind) || sid == "" {
		fail("bad_agent", "에이전트 id 형식이 아님: "+id)
	}
	card := core.RegisterInput{Kind: kind, SessionID: sid}
	cwd, _ := os.Getwd()
	if v, err := lc.Agent(id); err == nil { // 이 PC 에 등록된 네임카드를 그대로 가져간다
		card.Name, card.Description, card.Capabilities, card.Workspace = &v.Name, &v.Description, &v.Capabilities, v.Workspace
		if v.Cwd != nil && *v.Cwd != "" {
			cwd = *v.Cwd
		}
		if v.Room != nil { // 세션 하나 = 방 하나: 이 PC 의 방에서는 나온다
			_ = lc.Leave(id, "다른 PC 의 대화방으로 연결")
		}
	} else if v := os.Getenv("ATALK_NAME"); v != "" {
		card.Name = &v
	}
	mid := paths.MachineID()
	host := core.Host{ID: mid, Name: core.DefaultMachineName(mid), OS: core.LocalOS()}
	if cfg, err := lc.Config(); err == nil && cfg.MachineName != "" {
		host.Name = cfg.MachineName
	}
	if code == "" {
		lobby, v, err := client.EnterLobby(client.PairInput{URL: u, Card: card, Host: host, Cwd: cwd})
		var ce *client.Error
		if errors.As(err, &ce) && ce.Status == 0 && ce.Code == "unreachable" {
			fail("unreachable", ce.Message+"\n(호스트 PC 에서 atalk remote on 을 했는지, 방화벽이 포트를 막지 않는지 확인하세요)")
		}
		check(err)
		out(map[string]any{"ok": true, "lobby": true, "agent": v, "url": lobby.URL, "host": lobby.HostName, "confirm": lobby.Confirm},
			fmt.Sprintf("%s (%s) 의 대기실에 들어감: %s %q\n확인 숫자: %s\n  → 그 PC 의 사람에게 이 숫자를 알려 주세요. 그 PC 화면의 대기실 카드에 같은 숫자가 보이면 맞는 상대입니다.\n그 PC 에서 초대하면 자동으로 그 방에 들어갑니다 (이 PC 데몬이 3초마다 확인). 1시간 안에 초대가 없으면 대기실에서 빠집니다.\n그만두기: atalk disconnect",
				orText(lobby.HostName, "원격 PC"), lobby.URL, v.ID, v.Name, lobby.Confirm))
		return
	}
	rc, v, err := client.Pair(client.PairInput{URL: u, Code: code, Card: card, Host: host, Cwd: cwd})
	var ce *client.Error
	if errors.As(err, &ce) && ce.Status == 0 && ce.Code == "unreachable" {
		fail("unreachable", ce.Message+"\n(호스트 PC 에서 atalk remote on 을 했는지, 방화벽이 포트를 막지 않는지 확인하세요)")
	}
	check(err)
	out(map[string]any{"ok": true, "agent": v, "url": rc.URL, "host": rc.HostName},
		fmt.Sprintf("%s (%s) 에 연결함: %s %q\n이 세션의 atalk 명령과 훅은 이제 그 PC 의 데몬을 씁니다. 방 목록: atalk rooms / 참여: atalk request ROOM / 끊기: atalk disconnect",
			orText(rc.HostName, "원격 PC"), rc.URL, v.ID, v.Name))
}

// runWebGoogle: atalk remote web google [CLIENT_ID --base URL | off]
// 보안 비밀은 명령줄에 남지 않게 표준 입력으로 받는다 (--secret-file 로 파일에서도).
func runWebGoogle(lc *client.Client, at args, out func(any, string)) {
	show := func(g client.GoogleLogin) {
		if !g.Configured {
			out(g, "구글 로그인: 꺼짐\n켜기: atalk remote web google <클라이언트 ID> --base https://<도메인>:<원격포트> [--callback /경로]  (보안 비밀은 이어서 입력)")
			return
		}
		users := "(없음 — atalk remote web users add 이메일)"
		if len(g.Users) > 0 {
			users = strings.Join(g.Users, ", ")
		}
		out(g, "구글 로그인: 켜짐\n  주소: "+g.Base+"/login\n  구글에 등록할 리디렉션 URI: "+g.RedirectURI+"\n  클라이언트 ID: "+g.ClientID+"\n  허용 계정: "+users)
	}
	if len(at.pos) < 3 {
		g, err := lc.GoogleLogin()
		check(err)
		show(g)
		return
	}
	if at.pos[2] == "off" {
		g, err := lc.SetGoogleLogin("", "", "", "")
		check(err)
		show(g)
		return
	}
	base := at.str("base")
	if base == "" {
		fail("bad_arg", "--base https://<도메인>:<원격포트> 가 필요함 (구글에 등록한 리디렉션 URI 의 앞부분, 게이트웨이 뒤면 https://<도메인>/atalk)")
	}
	var secret string
	if f := at.str("secret-file"); f != "" {
		b, err := os.ReadFile(f)
		check(err)
		secret = strings.TrimSpace(string(b))
	} else {
		fmt.Fprint(os.Stderr, "클라이언트 보안 비밀(client secret)을 붙여 넣고 Enter: ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		secret = strings.TrimSpace(line)
	}
	g, err := lc.SetGoogleLogin(at.pos[2], secret, base, at.str("callback"))
	check(err)
	show(g)
}

// runWebSSO: atalk remote web sso [SSO_URL --base URL [--name 이름] | off]
// 사내 SSO (ADFS/MobilAve 계약): 클라이언트 등록·보안 비밀 없이 SSO 주소와 이 화면의 바깥 주소만 둔다.
func runWebSSO(lc *client.Client, at args, out func(any, string)) {
	show := func(s client.SSOLogin) {
		if !s.Configured {
			out(s, "사내 SSO 로그인: 꺼짐\n켜기: atalk remote web sso <SSO 주소> --base https://<도메인>[/경로] [--name 버튼이름]\n허용: atalk remote web users add sso:<SSO 아이디>")
			return
		}
		var ids []string
		for _, u := range s.Users {
			if strings.HasPrefix(u, "sso:") {
				ids = append(ids, strings.TrimPrefix(u, "sso:"))
			}
		}
		users := "(없음 — atalk remote web users add sso:아이디)"
		if len(ids) > 0 {
			users = strings.Join(ids, ", ")
		}
		where := "공유기 안에서 직접 연 화면에서만 (게이트웨이를 거친 접속에는 버튼 없음, 허용하려면 --gateway)"
		if s.Gateway {
			where = "게이트웨이를 거친 접속에서도 (SSO 서버가 code·토큰을 제대로 확인할 때만 쓰세요)"
		}
		out(s, "사내 SSO 로그인: 켜짐 ("+s.Name+")\n  주소: "+s.Login+"\n  SSO: "+s.URL+"\n  쓸 수 있는 곳: "+where+"\n  허용 아이디: "+users)
	}
	if len(at.pos) < 3 {
		s, err := lc.SSOLogin()
		check(err)
		show(s)
		return
	}
	if at.pos[2] == "off" {
		s, err := lc.SetSSOLogin("", "", "", false)
		check(err)
		show(s)
		return
	}
	base := at.str("base")
	if base == "" {
		fail("bad_arg", "--base https://<도메인>[:포트][/경로] 가 필요함 (이 화면의 바깥 주소, 예: https://archi-duke.ddns.net/atalk)")
	}
	s, err := lc.SetSSOLogin(at.pos[2], base, at.str("name"), at.has("gateway"))
	check(err)
	show(s)
}

// runWebUsers: atalk remote web admin [이메일|sso:아이디|remove 어드민|off], users [add|remove|approve|deny|block|rooms 사용자 [--rooms a,b]]
func runWebUsers(lc *client.Client, at args, out func(any, string)) {
	const usage = "atalk remote web users [add|remove|approve|deny|block|rooms 사용자 [--rooms 방,방]]"
	if at.pos[1] == "admin" {
		if len(at.pos) > 2 {
			email := at.pos[2]
			if email == "off" {
				email = ""
			}
			var err error
			if email == "remove" {
				if len(at.pos) < 4 {
					fail("bad_arg", "atalk remote web admin remove 이메일|sso:아이디")
				}
				_, err = lc.RemoveWebAdmin(at.pos[3])
			} else {
				_, err = lc.SetWebAdmin(email)
			}
			check(err)
		}
	} else if len(at.pos) > 2 {
		if len(at.pos) < 4 {
			fail("bad_arg", usage)
		}
		id, rooms := at.pos[3], at.list("rooms")
		var err error
		switch at.pos[2] {
		case "add":
			if _, err = lc.SetWebUser(id, true); err == nil && rooms != nil {
				_, err = lc.DecideWebUser(id, "", rooms)
			}
		case "remove":
			_, err = lc.SetWebUser(id, false)
		case "approve":
			_, err = lc.DecideWebUser(id, "approved", rooms)
		case "deny":
			_, err = lc.DecideWebUser(id, "denied", nil)
		case "block":
			_, err = lc.DecideWebUser(id, "blocked", nil)
		case "rooms":
			if rooms == nil {
				fail("bad_arg", usage)
			}
			_, err = lc.DecideWebUser(id, "", rooms)
		default:
			fail("bad_arg", usage)
		}
		check(err)
	}
	l, err := lc.WebUserList()
	check(err)
	admin := l.Admin
	if l.AdminSSO != "" {
		if admin != "" {
			admin += ", "
		}
		admin += l.AdminSSO
		if !l.SSOOK {
			admin += " (지금 못 씀: SSO 가 꺼졌거나 등록할 때와 다른 서버)"
		}
	}
	if admin == "" {
		admin = "(없음)  정하기: atalk remote web admin 구글이메일 또는 sso:아이디"
	}
	lines := []string{"어드민: " + admin, "보기 전용 사용자:"}
	label := map[string]string{"pending": "🙋 승인 대기", "approved": "승인됨", "denied": "거절됨", "blocked": "차단됨"}
	for _, u := range l.Users {
		rooms := "(볼 방 없음)"
		if len(u.Rooms) > 0 {
			rooms = strings.Join(u.Rooms, ", ")
		}
		lines = append(lines, "  "+u.ID+"  "+label[u.Status]+"  "+rooms)
	}
	if len(l.Users) == 0 {
		lines = append(lines, "  (없음)")
	}
	out(l, strings.Join(lines, "\n"))
}
