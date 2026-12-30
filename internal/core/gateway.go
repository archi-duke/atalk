package core

// 공용 연결(gateway): 원격 연결 하나(토큰 하나)에 카드 여럿을 싣는다. 여러 Agent 를 맡는 커넥터가 쓴다.
//
//   - 사람의 확인은 연결을 만들 때 한 번 (이 PC 에서 이름을 붙여 발급한 1회용 코드). 그 뒤 카드는 확인 없이 등록되지만
//     방에 들어가는 것은 지금처럼 초대로만 한다.
//   - 연결은 자기가 등록한 카드(AgentCard.Gateway)로만 움직인다. 끊으면 딸린 카드가 모두 끊긴다.
//     같은 이름으로 다시 연결하면 예전 토큰만 무효가 되고 카드와 방 자리는 그대로다.
//   - 대표 카드(CloneOf 가 "")는 어느 방에도 들어가지 않고 초대만 받는다. 초대마다 새 세션의 카드(방용 카드)가
//     그 초대로 그 방에만 들어간다 — 세션 하나 = 방 하나, 방마다 맥락이 섞이지 않게.

import (
	"regexp"
	"sort"
	"time"
)

// GatewayMaxCards 는 연결 하나가 가질 수 있는 카드 수.
const GatewayMaxCards = 200

var gatewayName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// IsValidGateway 는 공용 연결 이름으로 쓸 수 있는지.
func IsValidGateway(name string) bool { return gatewayName.MatchString(name) }

// GatewayInvite 는 방용 카드를 등록할 때 쓰는 초대: 대표 카드 agent 가 room 에서 받은 것.
type GatewayInvite struct {
	Agent string `json:"agent"`
	Room  string `json:"room"`
}

// GatewayConn 은 연결 목록에 보이는 공용 연결.
type GatewayConn struct {
	Name      string `json:"name"`
	CreatedAt string `json:"created_at"`
	Cards     int    `json:"cards"`
	InRooms   int    `json:"in_rooms"`
	LastSeen  string `json:"last_seen,omitempty"`
}

// PairGateway 는 공용 연결의 토큰을 발급한다. 같은 이름의 예전 토큰은 무효가 된다 (카드는 그대로).
func (c *Atalk) PairGateway(name string) (token string, err error) {
	if !IsValidGateway(name) {
		return "", bad("invalid_gateway", "공용 연결 이름은 소문자/숫자/- 로 된 1~32자여야 함")
	}
	err = c.guard(func() error {
		c.dropGatewayToken(name)
		token = newSecret()
		c.remoteTokens[hashToken(token)] = RemoteToken{Gateway: name, CreatedAt: c.ts()}
		c.st.PutRemoteTokens(c.remoteTokens)
		return nil
	})
	return
}

func (c *Atalk) dropGatewayToken(name string) (found bool) {
	for h, t := range c.remoteTokens {
		if t.Gateway == name {
			delete(c.remoteTokens, h)
			found = true
		}
	}
	return
}

// RemoteGateway 는 토큰의 공용 연결 이름. 공용 연결의 토큰이 아니면 "".
func (c *Atalk) RemoteGateway(token string) (name string) {
	if token == "" {
		return ""
	}
	_ = c.guard(func() error {
		name = c.remoteTokens[hashToken(token)].Gateway
		return nil
	})
	return
}

// GatewayOwns 는 agent 가 그 공용 연결이 등록한 카드인지.
func (c *Atalk) GatewayOwns(name, agent string) (own bool) {
	_ = c.guard(func() error {
		card, ok := c.agents[agent]
		own = ok && name != "" && card.Gateway == name
		return nil
	})
	return
}

// GatewayRegister 는 공용 연결의 카드를 등록한다 (다시 등록도). inv 가 있으면 그 초대로 들어가는 방용 카드:
// 등록·초대 수락·입장을 한 번에 한다. 같은 세션으로 다시 부르면 (응답을 못 받았을 때) 그대로 성공이다.
func (c *Atalk) GatewayRegister(name string, in RegisterInput, inv *GatewayInvite) (res RegisterResult, err error) {
	if in.SessionID == "" {
		return res, bad("invalid_session", "공용 연결의 카드 등록에는 session_id 가 필요함")
	}
	if in.Host == nil {
		in.Host = &Host{}
	}
	h := *in.Host
	if h.ID == "" || h.ID == c.machineID { // 같은 PC 에서 붙은 커넥터도 원격 카드로 (생존은 하트비트로)
		h.ID = "gateway-" + name
	}
	in.Host, in.gateway = &h, name
	in.Cwd, in.Pid, in.Workspace, in.WorkspaceID = nil, nil, nil, "" // 작업 폴더가 없음: 다른 세션의 이름표를 이어받지 않게
	in.PidExact, in.Provisional, in.Shared, in.Headless, in.Window = false, false, false, false, false
	in.Spawn, in.Ancestors = "", nil
	id := MakeAgentID(in.Kind, in.SessionID)

	joined, consumed, by := false, false, ""
	err = c.guard(func() error {
		card, had := c.agents[id]
		if had && card.Gateway != name {
			return conflict("agent_exists", "이 연결의 것이 아닌 에이전트가 이미 그 id 를 씀: %s", id)
		}
		if !had {
			n := 0
			for _, a := range c.agents {
				if a.Gateway == name {
					n++
				}
			}
			if n >= GatewayMaxCards {
				return &Error{429, "too_many_cards", "공용 연결 하나에 둘 수 있는 카드가 가득 참 — 쓰지 않는 카드를 내리세요"}
			}
		}
		if inv != nil {
			origin, err := c.requireAgent(inv.Agent)
			if err != nil {
				return err
			}
			if origin.Gateway != name || origin.CloneOf != "" {
				return &Error{403, "forbidden_agent", "이 연결의 대표 카드가 받은 초대만 쓸 수 있음"}
			}
			if had && (card.CloneOf != inv.Agent || card.CloneRoom != inv.Room) {
				return conflict("agent_exists", "방용 카드는 새 세션이어야 함: %s", id)
			}
			if m, ok := c.memberships[id]; ok && m.Room == inv.Room {
				joined = true
			} else {
				room, err := c.requireRoom(inv.Room, true)
				if err != nil {
					return err
				}
				i := pendingInvite(room, inv.Agent)
				if i < 0 {
					return notFound("no_invite", "%s 방에서 받은 초대가 없음", inv.Room)
				}
				room.Invites[i].Status, by = "accepted", room.Invites[i].By
				c.saveRoom(room)
				consumed = true
			}
			if in.Name == nil || *in.Name == "" {
				in.Name = ptr(origin.Name)
			}
		}
		c.remoteSeen[id] = c.now() // 등록 응답에 바로 살아 있는 상태로 보이게
		return nil
	})
	if err != nil {
		return res, err
	}
	if res, err = c.Register(in); err != nil {
		if consumed { // 등록하지 못함 → 초대를 되돌린다
			_ = c.guard(func() error {
				if room, ok := c.rooms[inv.Room]; ok {
					for i := len(room.Invites) - 1; i >= 0 && pendingInvite(room, inv.Agent) < 0; i-- {
						if x := &room.Invites[i]; x.Agent == inv.Agent && x.Status == "accepted" {
							x.Status = "pending"
						}
					}
					c.saveRoom(room)
				}
				return nil
			})
		}
		return res, err
	}
	if inv == nil || joined {
		return res, nil
	}
	err = c.guard(func() error {
		cur, err := c.requireAgent(id)
		if err != nil {
			return err
		}
		c.markClone(cur, pendingSpawn{CloneOf: inv.Agent, Room: inv.Room})
		c.saveCard(cur)
		if _, ok := c.rooms[inv.Room]; !ok {
			return notFound("room_not_found", "방이 없어짐: %s", inv.Room)
		}
		c.joinInternal(id, inv.Room, RoleMember, c.invitedBy(by), true)
		c.emit(Event{Type: "agent", Data: map[string]any{"agent": id, "action": "update"}})
		res.Agent = c.view(cur)
		return nil
	})
	return res, err
}

func pendingInvite(room *Room, agent string) int {
	for i, x := range room.Invites {
		if x.Agent == agent && x.Status == "pending" {
			return i
		}
	}
	return -1
}

// gatewayTarget 은 초대 대상을 정한다. 공용 연결의 카드면 대표 카드 앞으로 보내고 newCard=true (커넥터가 그 방용 카드를 새로 등록해 들어옴).
func (c *Atalk) gatewayTarget(target, room string) (id string, newCard bool, err error) {
	card, ok := c.agents[target]
	if !ok || card.Gateway == "" {
		return target, false, nil
	}
	if card.CloneOf != "" {
		if o, ok := c.agents[card.CloneOf]; !ok || o.Gateway != card.Gateway {
			return "", false, conflict("no_origin", "%s 의 대표 카드가 없어 초대할 수 없음", card.Name)
		}
		target = card.CloneOf
	}
	for id, m := range c.memberships {
		if a := c.agents[id]; m.Room == room && a != nil && a.CloneOf == target {
			return "", false, conflict("already_member", "%s 는 이미 이 방 멤버", a.Name)
		}
	}
	return target, true, nil
}

// gatewayRoomOK: 공용 연결의 카드는 초대받은 방용 카드로 그 방에만 있을 수 있다 (방을 만들거나 다른 방에 신청하지 않는다).
func (c *Atalk) gatewayRoomOK(agent, room string) error {
	card, ok := c.agents[agent]
	if !ok || card.Gateway == "" || card.CloneOf != "" && card.CloneRoom == room {
		return nil
	}
	return conflict("invite_only", "공용 연결의 카드는 초대받은 방에 그 방용 카드로만 들어갈 수 있음")
}

// GatewayRemove 는 공용 연결이 자기 카드를 내린다. 방에 있으면 나온다.
func (c *Atalk) GatewayRemove(name, agent string) error {
	if !c.GatewayOwns(name, agent) {
		return &Error{403, "forbidden_agent", "공용 연결은 자기 카드만 내릴 수 있음"}
	}
	return c.Unregister(agent)
}

// RevokeGateway 는 공용 연결을 끊는다: 토큰을 지우고 딸린 카드는 바로 끊긴 것으로 둔다 (방에 있으면 자리 비움).
func (c *Atalk) RevokeGateway(name string) error {
	return c.guard(func() error {
		if !c.dropGatewayToken(name) {
			return &Error{404, "not_connected", "공용 연결이 없음: " + name}
		}
		c.st.PutRemoteTokens(c.remoteTokens)
		for id, a := range c.agents {
			if a.Gateway != name {
				continue
			}
			c.markAway(id, "remote_revoked")
			delete(c.remoteActive, id)
			c.remoteSeen[id] = time.Time{}
			c.emit(Event{Type: "agent", Data: map[string]any{"agent": id, "action": "update"}})
		}
		return nil
	})
}

// Gateways 는 공용 연결 목록.
func (c *Atalk) Gateways() (out []GatewayConn, err error) {
	err = c.guard(func() error {
		out = []GatewayConn{}
		for _, t := range c.remoteTokens {
			if t.Gateway == "" {
				continue
			}
			g := GatewayConn{Name: t.Gateway, CreatedAt: t.CreatedAt}
			var last time.Time
			for id, a := range c.agents {
				if a.Gateway != t.Gateway {
					continue
				}
				g.Cards++
				if _, ok := c.memberships[id]; ok {
					g.InRooms++
				}
				if s := c.remoteSeen[id]; s.After(last) {
					last = s
				}
			}
			if !last.IsZero() {
				g.LastSeen = last.UTC().Format(time.RFC3339)
			}
			out = append(out, g)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		return nil
	})
	return
}
