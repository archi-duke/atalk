package server

// 패스키 활성 시간: 패스키로 한 번 확인하면, 그 브라우저 탭에서 사람이 계속 쓰는 동안(키보드·마우스·터치)
// 보내는 🔐 말·카드 답·승인을 다시 서명받지 않고 확인된 것으로 기록한다. 설정한 시간(passkey_idle_min, 기본 5분) 동안
// 입력이 없으면 끝나고, 다음에 필요할 때 다시 패스키를 묻는다.
//
//   - 표(token)는 패스키 서명을 검증한 뒤에만 데몬이 만들고, 그 탭의 메모리에만 있다 (쿠키·파일에 두지 않음).
//     같은 PC 의 에이전트가 API 를 직접 불러도 표가 없으므로 🔐 를 붙이지 못한다.
//   - 시간은 데몬이 잰다: 화면이 사람의 입력이 있을 때 /passkeys/session/ping 을 보내고, 끊기면 데몬이 끝낸다.
//   - PC 브라우저에서 연 화면(pc_input)은 이 PC 의 키보드·마우스 입력(운영체제의 마지막 입력 시각, osidle_*.go)도 활동으로 센다.
//     터미널 같은 다른 창에서 일하는 동안에도 끝나지 않게. 휴대폰 화면은 그 화면의 입력만 센다.
//   - 표는 만든 주소(RP ID·출처)와 SSO 로그인이 같은 요청에서만 쓰이고, 그 패스키가 지워지면 더 쓰이지 않는다.
//   - 패스키 추가 승인·삭제와 "항상 허용" 승인은 활성 시간 중에도 언제나 새로 서명받는다.

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"atalk/internal/core"
)

// PasskeyIdleDefault 는 passkey_idle_min 이 없을 때의 활성 시간 (분).
const PasskeyIdleDefault = 5

type pkSession struct {
	keyID, keyName string
	rpID, origin   string
	login          string
	last           time.Time
	pcInput        bool // 이 PC 의 입력도 활동으로 셈
}

// osIdleFn 은 이 PC 에 마지막 입력이 있은 뒤 지난 시간 (시험에서 바꿈).
var osIdleFn = osIdle

// lastActive 는 이 활성 시간의 마지막 활동 시각: 화면의 입력·승인, pc_input 이면 이 PC 의 입력 중 늦은 것.
func (x *pkSession) lastActive(now time.Time) time.Time {
	if x.pcInput {
		if d, ok := osIdleFn(); ok {
			if t := now.Add(-d); t.After(x.last) {
				return t
			}
		}
	}
	return x.last
}

func loginKeyOf(l *core.Login) string {
	if l == nil {
		return ""
	}
	return l.Issuer + "\n" + l.ID
}

// pkIdle 은 지금 설정된 활성 시간. 0 이면 쓰지 않음 (매번 서명).
func (s *Server) pkIdle() time.Duration {
	n := PasskeyIdleDefault
	if cfg, err := s.Core.GetConfig(); err == nil && cfg.PasskeyIdleMin != nil {
		n = *cfg.PasskeyIdleMin
	}
	return time.Duration(n) * time.Minute
}

// checkPkAction 은 패스키로 승인할 일의 모양을 본다.
func checkPkAction(a pkAction) error {
	switch a.Kind {
	case "say":
		if a.Room == "" || a.Agent == "" || strings.TrimSpace(a.Text) == "" {
			return &core.Error{Status: 400, Code: "bad_action", Message: "room·agent·text 가 필요함"}
		}
	case "answer":
		if a.Agent == "" {
			return &core.Error{Status: 400, Code: "bad_action", Message: "agent 가 필요함"}
		}
	case "approval": // 도구 승인 카드 (rules.go)
		if a.Room == "" || a.Key == "" {
			return &core.Error{Status: 400, Code: "bad_action", Message: "room·key 가 필요함"}
		}
	case "approve_key", "delete_key":
		if a.Key == "" {
			return &core.Error{Status: 400, Code: "bad_action", Message: "key 가 필요함"}
		}
	default:
		return &core.Error{Status: 400, Code: "bad_action", Message: "kind 는 say|answer|approval|approve_key|delete_key"}
	}
	return nil
}

// pkSessionKind: 활성 시간 중에 서명 없이 할 수 있는 일 (패스키 키 관리와 "항상 허용"은 늘 새로 서명)
func pkSessionKind(a pkAction) bool {
	return (a.Kind == "say" || a.Kind == "answer" || a.Kind == "approval") && !a.Always
}

// doPkAction 은 확인된 일을 데몬의 확인(Verified)을 붙여 한다 (패스키 키 관리는 서명 검증 때 이미 함).
func (s *Server) doPkAction(a pkAction, v *core.Verification, login *core.Login) (map[string]any, error) {
	c := s.Core
	switch a.Kind {
	case "say":
		var msg core.Message
		var err error
		if a.To != nil {
			msg, err = c.SayToV(a.Agent, a.Room, *a.To, a.Text, a.ReplyTo, v, login)
		} else {
			msg, err = c.SayReplyV(a.Agent, a.Room, a.Text, a.ReplyTo, v, login)
		}
		return map[string]any{"message": msg}, err
	case "answer":
		return map[string]any{}, s.answerCard(a.Agent, a.Allow, a.Answer, v, login)
	case "approval":
		ap, err := c.AnswerApproval(a.Room, a.Key, a.Allow, a.Always, login, v)
		return map[string]any{"approval": ap}, err
	}
	return map[string]any{}, nil
}

// startPkSession 은 방금 서명을 검증한 패스키로 활성 시간을 연다. 설정이 꺼져 있으면 nil.
func (s *Server) startPkSession(k *passkey, ch pkChallenge, login *core.Login, pcInput bool) map[string]any {
	idle := s.pkIdle()
	if idle <= 0 {
		return nil
	}
	tok := randToken(32)
	s.pk.mu.Lock()
	if s.pk.sess == nil {
		s.pk.sess = map[string]*pkSession{}
	}
	now := time.Now()
	for t, x := range s.pk.sess {
		if now.Sub(x.lastActive(now)) > idle {
			delete(s.pk.sess, t)
		}
	}
	if pcInput {
		_, pcInput = osIdleFn() // 이 운영체제에서 입력 시각을 모르면 화면의 입력만
	}
	s.pk.sess[tok] = &pkSession{keyID: k.ID, keyName: k.Name, rpID: ch.rpID, origin: ch.origin, login: loginKeyOf(login), last: now, pcInput: pcInput}
	s.pk.mu.Unlock()
	return map[string]any{"token": tok, "idle_ms": int(idle / time.Millisecond), "left_ms": int(idle / time.Millisecond), "pc_input": pcInput}
}

var errPkSession = &core.Error{Status: 401, Code: "passkey_session_expired", Message: "패스키 활성 시간이 끝났음. 다시 패스키로 확인하세요"}

// usePkSession 은 표가 지금 이 요청에서 쓰일 수 있는지 보고, touch 면 마지막 사용 시각을 지금으로 한다.
// 남은 시간도 돌려준다.
func (s *Server) usePkSession(tok string, r *http.Request, touch bool) (*pkSession, time.Duration, error) {
	idle := s.pkIdle()
	rpID, origin, err := passkeyRP(r)
	if err != nil {
		return nil, 0, err
	}
	s.pk.mu.Lock()
	now := time.Now()
	x, ok := s.pk.sess[tok]
	if ok && (idle <= 0 || now.Sub(x.lastActive(now)) > idle) {
		delete(s.pk.sess, tok)
		ok = false
	}
	if !ok || tok == "" || x.rpID != rpID || x.origin != origin || x.login != loginKeyOf(loginOf(r)) {
		s.pk.mu.Unlock()
		return nil, 0, errPkSession
	}
	ks, err := s.loadPasskeys()
	if err == nil && !slices.ContainsFunc(ks, func(k *passkey) bool { return k.ID == x.keyID && k.Status == pkActive && k.RPID == x.rpID }) {
		delete(s.pk.sess, tok) // 그 패스키가 지워졌으면 끝
		err = errPkSession
	}
	if err != nil {
		s.pk.mu.Unlock()
		return nil, 0, err
	}
	if touch {
		x.last = now
	} else {
		x.last = x.lastActive(now)
	}
	cp := *x
	s.pk.mu.Unlock()
	return &cp, idle - now.Sub(cp.last), nil
}

func (s *Server) pkSessionRoutes(h func(string, handler)) {
	// 활성 시간 중의 승인: 서명 없이, 표로 (패스키 키 관리·"항상 허용"은 안 됨)
	h("POST /passkeys/session/act", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var b struct {
			Token  string   `json:"token"`
			Action pkAction `json:"action"`
		}
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		a := b.Action
		if err := checkPkAction(a); err != nil {
			return nil, err
		}
		if !pkSessionKind(a) {
			return nil, &core.Error{Status: 403, Code: "passkey_required", Message: "이 일은 활성 시간 중에도 패스키로 새로 확인해야 함"}
		}
		x, _, err := s.usePkSession(b.Token, r, true)
		if err != nil {
			return nil, err
		}
		v := &core.Verification{By: "passkey", Key: x.keyName, At: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), Session: true}
		return s.doPkAction(a, v, loginOf(r))
	})
	// 사람이 화면을 쓰고 있음 (키보드·마우스·터치): 활성 시간을 늘린다. input=false 면 늘리지 않고 남은 시간만 본다
	// (pc_input 화면이 이 PC 의 입력으로 살아 있는지 확인할 때)
	h("POST /passkeys/session/ping", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var b struct {
			Token string `json:"token"`
			Input *bool  `json:"input"`
		}
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		_, left, err := s.usePkSession(b.Token, r, b.Input == nil || *b.Input)
		if err != nil {
			return nil, err
		}
		return map[string]any{"idle_ms": int(s.pkIdle() / time.Millisecond), "left_ms": int(left / time.Millisecond)}, nil
	})
	// 지금 잠금 (또는 탭을 닫을 때)
	h("POST /passkeys/session/end", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var b struct{ Token string }
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		s.pk.mu.Lock()
		delete(s.pk.sess, b.Token)
		s.pk.mu.Unlock()
		return struct{}{}, nil
	})
}
