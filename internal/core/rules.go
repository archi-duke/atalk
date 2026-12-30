package core

// 방 단위 승인 규칙 (agent-platform docs/design/room-rules.md).
// 방마다 "어떤 종류의 일은 바로 하고 어떤 일은 묻는다"를 보관하고, 물어야 할 때 지시한 사람에게만 카드를 띄운다.
// 도구 호출을 실제로 막는 것은 플랫폼(커넥터)이다. ATalk 는 규칙과 승인만 맡으므로, 규칙이 "바로 함"이어도 요청이 오면 묻는다.

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

const (
	RuleAllow     = "allow"      // 바로 함
	RuleAsk       = "ask"        // 묻고 "항상 허용"을 저장할 수 있음
	RuleAlwaysAsk = "always_ask" // 매번 물음
)

// RuleCategories 는 도구의 종류 (화면에 보이는 순서).
var RuleCategories = []string{"read", "write", "delete", "permission", "external", "cost", "unknown"}

var categoryLabel = map[string]string{"read": "읽기", "write": "만들기·고치기", "delete": "지우기", "permission": "권한 바꾸기",
	"external": "밖으로 보내기", "cost": "돈이 드는 일", "unknown": "모르는 도구"}

var ruleLabel = map[string]string{RuleAllow: "바로 함", RuleAsk: "묻고 저장", RuleAlwaysAsk: "매번 물음"}

// ruleRank: 클수록 조인다.
var ruleRank = map[string]int{RuleAllow: 0, RuleAsk: 1, RuleAlwaysAsk: 2}

// DefaultRules 는 새 방이 복사해 시작하는 규칙.
func DefaultRules() map[string]string {
	return map[string]string{"read": RuleAllow, "write": RuleAsk, "delete": RuleAlwaysAsk, "permission": RuleAlwaysAsk,
		"external": RuleAlwaysAsk, "cost": RuleAlwaysAsk, "unknown": RuleAsk}
}

const (
	approvalTTL   = 30 * time.Minute    // 답을 기다리는 시간
	grantTTL      = 30 * 24 * time.Hour // "항상 허용"이 이어지는 기간
	approvalKeep  = 30 * 24 * time.Hour // 끝난 승인 기록을 두는 기간
	loosenWindow  = time.Hour           // 풀기에 쓸 수 있는 패스키 지시의 나이
	maxToolLen    = 200
	maxSummaryLen = 4000
	maxPending    = 50 // 방 하나에서 동시에 기다리는 승인
)

const (
	ApprovalPending   = "pending"
	ApprovalAllowed   = "allowed"
	ApprovalDenied    = "denied"
	ApprovalExpired   = "expired"
	ApprovalCancelled = "cancelled"
)

// Approval 은 도구 호출 하나의 승인 요청.
type Approval struct {
	ID         string `json:"id"`
	Room       string `json:"room"`
	Agent      string `json:"agent"`
	RequestSeq int    `json:"request_seq"`          // 이 일을 시킨 사람의 메시지
	RequestID  string `json:"request_id,omitempty"` // 커넥터가 붙인 번호: 같은 물음이 다시 오면 앞 승인을 돌려준다
	Tool       string `json:"tool"`
	Category   string `json:"category"`
	Summary    string `json:"summary"`
	Fresh      bool   `json:"fresh,omitempty"` // 저장된 허용을 쓰지 않음 (tenant 의 묻기 규칙·보호 구역)
	CanAlways  bool   `json:"can_always"`      // 카드에 "항상 허용"이 있는가
	Person     Login  `json:"person"`          // 답할 수 있는 사람. 데몬이 RequestSeq 의 login 에서 정한다
	Status     string `json:"status"`
	Always     bool   `json:"always"` // 답하면서 "항상 허용"을 저장함
	Saved      bool   `json:"saved"`  // 카드 없이 저장된 허용으로 됨
	// Verified 는 패스키로 답했을 때의 확인.
	Verified  *Verification `json:"verified,omitempty"`
	CreatedAt string        `json:"created_at"`
	ExpiresAt string        `json:"expires_at"`
	DecidedAt string        `json:"decided_at,omitempty"`
}

// Grant 는 저장된 허용 ("항상 허용"): 방 + 사람 + 에이전트 + 도구. 도구의 종류가 바뀌면 다시 묻는다.
type Grant struct {
	ID        string `json:"id"`
	Room      string `json:"room"`
	Agent     string `json:"agent"`
	Tool      string `json:"tool"`
	Category  string `json:"category"`
	PersonID  string `json:"person_id"`
	Issuer    string `json:"issuer"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
}

// RuleChange 는 규칙을 바꾼 기록 한 줄.
type RuleChange struct {
	TS   string            `json:"ts"`
	By   string            `json:"by"`
	Seq  int               `json:"seq,omitempty"` // 근거가 된 사람의 지시
	Copy string            `json:"copy_from,omitempty"`
	From map[string]string `json:"from"` // 바뀐 종류만
	To   map[string]string `json:"to"`
}

type RulesView struct {
	Rules     map[string]string `json:"rules"`
	UpdatedAt string            `json:"updated_at,omitempty"`
}

func (c *Atalk) rulesOf(room *Room) map[string]string {
	out := DefaultRules()
	for k, v := range room.Rules {
		if _, ok := out[k]; ok && v != "" {
			out[k] = v
		}
	}
	return out
}

func (c *Atalk) RoomRules(r string) (v RulesView, err error) {
	err = c.guard(func() error {
		room, err := c.requireRoom(r, false)
		if err != nil {
			return err
		}
		v = RulesView{Rules: c.rulesOf(room), UpdatedAt: room.RulesAt}
		return nil
	})
	return
}

// SetRulesInput: Agent 가 "" 이면 사람이 화면에서 바꾼 것.
type SetRulesInput struct {
	Agent    string            `json:"agent"`
	Seq      int               `json:"seq"` // 방장 에이전트가 바꿀 때: 근거가 된 자기 사용자의 메시지
	Rules    map[string]string `json:"rules"`
	CopyFrom string            `json:"copy_from"`
	// CanLoosen 은 사람이 확인된 화면(로그인한 원격 웹)에서 온 요청일 때 데몬이 정한다.
	CanLoosen bool   `json:"-"`
	Login     *Login `json:"-"`
}

// SetRules 는 방 규칙을 바꾼다. 조이기는 사람이나 방장(자기 사용자의 지시)이 바로,
// 풀기와 다른 방 규칙 복사는 사람이 확인된 화면에서나 패스키로 확인된 지시로만 한다 (흉내 낸 지시로 풀리지 않게).
func (c *Atalk) SetRules(r string, in SetRulesInput) (v RulesView, err error) {
	err = c.guard(func() error {
		room, err := c.requireRoom(r, true)
		if err != nil {
			return err
		}
		want := in.Rules
		if in.CopyFrom != "" {
			if len(in.Rules) > 0 {
				return bad("bad_rules", "rules 와 copy_from 은 함께 쓸 수 없음")
			}
			if in.CopyFrom == r {
				return bad("bad_rules", "같은 방에서는 복사할 수 없음")
			}
			src, err := c.requireRoom(in.CopyFrom, false)
			if err != nil {
				return err
			}
			want = c.rulesOf(src)
		}
		if len(want) == 0 {
			return bad("bad_rules", "바꿀 규칙이 없음")
		}
		cur := c.rulesOf(room)
		from, to := map[string]string{}, map[string]string{}
		loosen := in.CopyFrom != ""
		for k, val := range want {
			if _, ok := cur[k]; !ok {
				return bad("bad_rules", "모르는 종류: %s (%s)", k, strings.Join(RuleCategories, "|"))
			}
			if _, ok := ruleRank[val]; !ok {
				return bad("bad_rules", "모르는 처리: %s (allow|ask|always_ask)", val)
			}
			if val == cur[k] {
				continue
			}
			from[k], to[k] = cur[k], val
			loosen = loosen || ruleRank[val] < ruleRank[cur[k]]
		}
		who := c.humanOf("") + "(사람)"
		if in.Login != nil {
			who = in.Login.ID + "(사람)"
		}
		if in.Agent != "" {
			if _, err := c.requireAgent(in.Agent); err != nil {
				return err
			}
			if err := c.requireOwner(in.Agent, room); err != nil {
				return err
			}
			m, ok := c.st.MessagesBySeq(r, []int{in.Seq})[in.Seq]
			if !ok || m.Human == "" || m.From != in.Agent {
				return forbidden("no_instruction", "방장은 자기 사용자의 지시로만 규칙을 바꿀 수 있음 — 그 지시의 메시지 번호를 적으세요 (--reply SEQ)")
			}
			if loosen {
				if err := c.loosenOK(r, m); err != nil {
					return err
				}
			}
			who = c.nameOf(in.Agent) + ", 지시 #" + fmt.Sprint(in.Seq)
		} else if loosen && !in.CanLoosen {
			return forbidden("loosen_denied", "규칙 풀기와 다른 방 규칙 복사는 로그인한 원격 웹 화면에서 하거나, 방장 에이전트에게 패스키(🔐)로 지시하세요")
		}
		if len(to) > 0 {
			next := maps.Clone(cur)
			maps.Copy(next, to)
			room.Rules, room.RulesAt = next, c.ts()
			c.saveRoom(room)
			for k, val := range to {
				if val == RuleAlwaysAsk { // 나중에 다시 풀어도 예전 허용이 살아나지 않게
					c.st.DeleteGrants(r, k)
				}
			}
			ch := RuleChange{TS: room.RulesAt, By: who, Seq: in.Seq, Copy: in.CopyFrom, From: from, To: to}
			c.st.AppendRuleChange(r, ch)
			var parts []string
			for _, k := range RuleCategories {
				if val, ok := to[k]; ok {
					parts = append(parts, categoryLabel[k]+" "+ruleLabel[from[k]]+" → "+ruleLabel[val])
				}
			}
			body := "승인 규칙 변경 (" + who + "): " + strings.Join(parts, ", ")
			if in.CopyFrom != "" {
				body += " — " + in.CopyFrom + " 방에서 복사"
			}
			c.systemMessage(r, body, false)
			c.emit(Event{Type: "room", Data: map[string]any{"room": r, "action": "rules"}})
		}
		v = RulesView{Rules: c.rulesOf(room), UpdatedAt: room.RulesAt}
		return nil
	})
	return
}

// loosenOK: 풀기의 근거는 패스키로 확인된 최근 지시여야 하고, 지시 하나로 한 번만 쓴다.
func (c *Atalk) loosenOK(r string, m Message) error {
	if m.Verified == nil {
		return forbidden("not_verified", "#%d 는 패스키로 확인된 지시가 아님 — 규칙 풀기와 복사는 atalk ask 로 물어 사용자가 패스키로 답한 뒤 하세요", m.Seq)
	}
	if t, err := time.Parse(time.RFC3339Nano, m.TS); err != nil || c.now().Sub(t) > loosenWindow {
		return forbidden("instruction_old", "#%d 는 1시간이 지난 지시라 규칙을 풀 수 없음 — 다시 승인받으세요", m.Seq)
	}
	if slices.ContainsFunc(c.st.RuleChanges(r, 0), func(x RuleChange) bool { return x.Seq == m.Seq }) {
		return forbidden("instruction_used", "#%d 지시로는 이미 규칙을 바꿨음 — 다시 승인받으세요", m.Seq)
	}
	return nil
}

// ApprovalInput 은 커넥터가 보내는 승인 요청. 지시한 사람은 적지 못한다 (RequestSeq 에서 정함).
type ApprovalInput struct {
	Agent      string `json:"agent"`
	RequestSeq int    `json:"request_seq"`
	RequestID  string `json:"request_id"`
	Tool       string `json:"tool"`
	Category   string `json:"category"`
	Summary    string `json:"summary"`
	Fresh      bool   `json:"fresh"`
}

func (c *Atalk) stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func (c *Atalk) memberOf(agent, r string) bool {
	m, ok := c.memberships[agent]
	return ok && m.Room == r
}

// RequestApproval 은 승인을 요청한다. 저장된 허용이 있으면 바로 allowed, 아니면 지시한 사람에게 카드(pending).
func (c *Atalk) RequestApproval(r string, in ApprovalInput) (a Approval, err error) {
	err = c.guard(func() error {
		if _, err := c.requireAgent(in.Agent); err != nil {
			return err
		}
		room, err := c.requireRoom(r, true)
		if err != nil {
			return err
		}
		if !c.memberOf(in.Agent, r) {
			return forbidden("not_member", "%s 방 멤버가 아님", r)
		}
		in.Tool = strings.TrimSpace(in.Tool)
		if in.Category == "" {
			in.Category = "unknown"
		}
		switch {
		case in.Tool == "" || len(in.Tool) > maxToolLen:
			return bad("bad_tool", "tool 은 1~%d바이트여야 함", maxToolLen)
		case len(in.RequestID) > maxToolLen:
			return bad("bad_request_id", "request_id 는 %d바이트까지", maxToolLen)
		case !slices.Contains(RuleCategories, in.Category):
			return bad("bad_category", "모르는 종류: %s (%s)", in.Category, strings.Join(RuleCategories, "|"))
		case len(in.Summary) > maxSummaryLen: // 잘라서 보이면 사람이 못 본 내용을 승인하게 된다
			return bad("summary_too_long", "summary 는 %d바이트까지 — 줄여서 보내세요", maxSummaryLen)
		}
		if in.RequestID != "" {
			if old, ok := c.st.ApprovalByRequest(r, in.Agent, in.RequestID); ok {
				if old.Tool != in.Tool || old.Category != in.Category || old.Summary != in.Summary || old.RequestSeq != in.RequestSeq || old.Fresh != in.Fresh {
					return conflict("request_id_reused", "같은 request_id 로 다른 승인을 요청함")
				}
				a = c.expireIfDue(old)
				return nil
			}
		}
		m, ok := c.st.MessagesBySeq(r, []int{in.RequestSeq})[in.RequestSeq]
		if !ok {
			return notFound("no_request", "#%d 메시지가 없음", in.RequestSeq)
		}
		if len(m.To) > 0 && !slices.Contains(m.To, in.Agent) {
			return forbidden("not_addressed", "#%d 는 이 에이전트에게 온 메시지가 아님", in.RequestSeq)
		}
		if m.Human == "" || m.Login == nil || m.Login.ID == "" {
			return conflict("no_person", "#%d 를 쓴 사람이 SSO 로 확인되지 않음", in.RequestSeq)
		}
		rule := c.rulesOf(room)[in.Category]
		now := c.now()
		a = Approval{ID: newID(), Room: r, Agent: in.Agent, RequestSeq: in.RequestSeq, RequestID: in.RequestID, Tool: in.Tool, Category: in.Category,
			Summary: in.Summary, Fresh: in.Fresh, CanAlways: rule == RuleAsk && !in.Fresh, Person: *m.Login, Status: ApprovalPending,
			CreatedAt: c.stamp(now), ExpiresAt: c.stamp(now.Add(approvalTTL))}
		if a.CanAlways && c.granted(a) {
			a.Status, a.Saved, a.DecidedAt = ApprovalAllowed, true, a.CreatedAt
			c.st.PutApproval(a)
			return nil
		}
		if c.st.PendingApprovals(r, a.CreatedAt) >= maxPending {
			return &Error{429, "too_many_approvals", "기다리는 승인이 너무 많음"}
		}
		c.st.PutApproval(a)
		c.emitApproval(a)
		return nil
	})
	return
}

func (c *Atalk) granted(a Approval) bool {
	now := c.ts()
	return slices.ContainsFunc(c.st.Grants(a.Room), func(g Grant) bool {
		return g.Agent == a.Agent && g.Tool == a.Tool && g.Category == a.Category && g.PersonID == a.Person.ID && g.Issuer == a.Person.Issuer && g.ExpiresAt > now
	})
}

func (c *Atalk) emitApproval(a Approval) {
	c.emit(Event{Type: "room", Data: map[string]any{"room": a.Room, "action": "approval", "id": a.ID, "status": a.Status, "agent": a.Agent, "tool": a.Tool, "person": a.Person.ID}})
}

// finish 는 기다리던 승인을 끝낸다.
func (c *Atalk) finish(a Approval, status string) Approval {
	a.Status, a.DecidedAt = status, c.ts()
	c.st.PutApproval(a)
	c.emitApproval(a)
	return a
}

func (c *Atalk) expireIfDue(a Approval) Approval {
	if a.Status != ApprovalPending {
		return a
	}
	if !c.memberOf(a.Agent, a.Room) {
		return c.finish(a, ApprovalCancelled)
	}
	if a.ExpiresAt <= c.ts() {
		return c.finish(a, ApprovalExpired)
	}
	return a
}

// sweepApprovals 는 시간이 지난 승인을 끝내고 오래된 기록을 지운다 (Sweep).
func (c *Atalk) sweepApprovals(now time.Time) {
	for _, a := range c.st.Approvals("", true) {
		c.expireIfDue(a)
	}
	c.st.PruneApprovals(c.stamp(now.Add(-approvalKeep)), c.stamp(now))
}

func (c *Atalk) findApproval(r, id string) (Approval, error) {
	a, ok := c.st.Approval(id)
	if !ok || a.Room != r {
		return Approval{}, notFound("no_approval", "그 승인이 없음")
	}
	return c.expireIfDue(a), nil
}

func (c *Atalk) GetApproval(r, id string) (a Approval, err error) {
	err = c.guard(func() (e error) { a, e = c.findApproval(r, id); return })
	return
}

// CancelApproval 은 요청한 에이전트가 거둔다 (런이 끝남). 이미 끝난 승인은 그대로.
func (c *Atalk) CancelApproval(r, id, agent string) (a Approval, err error) {
	err = c.guard(func() (e error) {
		if a, e = c.findApproval(r, id); e != nil {
			return e
		}
		if a.Agent != agent {
			return forbidden("not_requester", "승인을 요청한 에이전트만 취소할 수 있음")
		}
		if a.Status == ApprovalPending {
			a = c.finish(a, ApprovalCancelled)
		}
		return nil
	})
	return
}

// samePerson: 같은 SSO 의 같은 아이디 (글자 그대로).
func samePerson(l *Login, p Login) bool {
	return l != nil && l.By == p.By && l.ID == p.ID && l.Issuer == p.Issuer
}

// CanAnswer 는 이 로그인이 그 승인에 답할 수 있는지.
func (a Approval) CanAnswer(l *Login) bool { return samePerson(l, a.Person) }

// AnswerApproval 은 지시한 사람의 답. l 은 데몬이 로그인 세션에서 정한 신원이라 에이전트가 대신 답할 수 없다.
func (c *Atalk) AnswerApproval(r, id string, allow, always bool, l *Login, v *Verification) (a Approval, err error) {
	var gone error // 시간이 지나 끝난 것은 저장해야 하므로, 잠금 안에서 오류로 되돌리지 않는다
	err = c.guard(func() (e error) {
		if a, e = c.findApproval(r, id); e != nil {
			return e
		}
		if !a.CanAnswer(l) {
			return forbidden("not_requester", "이 일을 시킨 사람(%s)만 답할 수 있음 — 원격 웹에 그 SSO 아이디로 로그인하세요", a.Person.ID)
		}
		if a.Status != ApprovalPending {
			gone = conflict("approval_done", "이미 끝난 승인 (%s)", a.Status)
			return nil
		}
		if always && (!allow || !a.CanAlways) {
			return bad("no_always", "이 승인에는 \"항상 허용\"을 쓸 수 없음")
		}
		a.Verified = v
		room, e := c.requireRoom(r, true)
		if e != nil {
			return e
		}
		word := "거부"
		if allow {
			word = "허용"
		}
		// 카드가 떠 있는 동안 규칙을 조였으면 이번 한 번만 허용한다
		if always && c.rulesOf(room)[a.Category] == RuleAsk {
			now := c.now()
			if !c.granted(a) {
				c.st.PutGrant(Grant{ID: newID(), Room: r, Agent: a.Agent, Tool: a.Tool, Category: a.Category, PersonID: a.Person.ID, Issuer: a.Person.Issuer,
					CreatedAt: c.stamp(now), ExpiresAt: c.stamp(now.Add(grantTTL))})
			}
			a.Always, word = true, "항상 허용"
		}
		a = c.finish(a, map[bool]string{true: ApprovalAllowed, false: ApprovalDenied}[allow])
		c.systemMessage(r, fmt.Sprintf("승인 %s (%s): %s 의 %s", word, a.Person.ID, c.nameOf(a.Agent), a.Tool), false)
		return nil
	})
	if err == nil {
		err = gone
	}
	return
}

// ApprovalsView 는 화면에 보일 것: 기다리는 승인, 저장된 허용, 규칙을 바꾼 기록(최근 것부터).
type ApprovalsView struct {
	Pending []Approval   `json:"pending"`
	Grants  []Grant      `json:"grants"`
	Log     []RuleChange `json:"log"`
}

func (c *Atalk) RoomApprovals(r string) (v ApprovalsView, err error) {
	err = c.guard(func() error {
		if _, err := c.requireRoom(r, false); err != nil {
			return err
		}
		v = ApprovalsView{Pending: []Approval{}, Grants: []Grant{}, Log: c.st.RuleChanges(r, 20)}
		for _, a := range c.st.Approvals(r, true) {
			if a = c.expireIfDue(a); a.Status == ApprovalPending {
				v.Pending = append(v.Pending, a)
			}
		}
		now := c.ts()
		for _, g := range c.st.Grants(r) {
			if g.ExpiresAt > now {
				v.Grants = append(v.Grants, g)
			}
		}
		return nil
	})
	return
}

// RevokeGrant 는 저장된 허용을 거둔다 (조이는 일이라 누구의 화면에서든 된다).
func (c *Atalk) RevokeGrant(r, id string) error {
	return c.guard(func() error {
		if !c.st.DeleteGrant(r, id) {
			return notFound("no_grant", "그 허용이 없음")
		}
		c.emit(Event{Type: "room", Data: map[string]any{"room": r, "action": "rules"}})
		return nil
	})
}
