package server

// 패스키(WebAuthn): 사람이 직접 승인했다는 것을 에이전트가 흉내 낼 수 없게 확인한다.
//
//   - 서명 키는 휴대폰·PC·맥의 보안칩 안에 있고, 서명할 때마다 사람이 지문·얼굴·PIN 으로 확인한다 (userVerification required).
//     에이전트는 키를 꺼내지도, 그 확인을 대신하지도 못한다.
//   - 데몬은 등록된 공개키로 서명을 검증한 뒤에만 사람 메시지에 Verified 를 붙인다 (요청 본문으로는 정할 수 없음).
//     서명할 내용(challenge)은 데몬이 승인할 일(보낼 말·카드의 답)과 묶어 한 번만 쓰게 만든다.
//   - 첫 패스키는 바로 쓰이고, 그 뒤에 등록한 패스키는 이미 등록된 패스키로 승인해야 쓰인다 (에이전트가 몰래 키를 더하지 못하게).
//   - 브라우저 규칙상 패스키는 HTTPS(또는 http://localhost) 의 도메인 주소에서만 된다. 키는 주소(RP ID)마다 따로다.
//
// 등록할 때 공개키는 브라우저가 꺼내 준 SPKI(response.getPublicKey())로 받는다 — CBOR 해석 없이 표준 라이브러리로 검증.

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"atalk/internal/core"
)

const (
	pkActive  = "active"
	pkPending = "pending"

	pkChallengeTTL = 3 * time.Minute
	pkPendingTTL   = 24 * time.Hour
	pkMaxPending   = 5

	algES256 = -7
	algEdDSA = -8
	algRS256 = -257
)

type passkey struct {
	ID        string     `json:"id"` // credential id (base64url)
	Name      string     `json:"name"`
	RPID      string     `json:"rp_id"`
	Alg       int        `json:"alg"`
	PublicKey []byte     `json:"public_key"` // SPKI DER
	SignCount uint32     `json:"sign_count"`
	Status    string     `json:"status"`
	Created   time.Time  `json:"created_at"`
	LastUsed  *time.Time `json:"last_used,omitempty"`
}

// pkAction 은 패스키로 승인할 일. 서명을 받기 전에 정해 두고, 서명을 검증한 뒤에 그대로 한다.
type pkAction struct {
	Kind    string    `json:"kind"` // say | answer | approval | approve_key | delete_key
	Room    string    `json:"room,omitempty"`
	Agent   string    `json:"agent,omitempty"`
	To      *[]string `json:"to,omitempty"`
	Text    string    `json:"text,omitempty"`
	ReplyTo *int      `json:"reply_to,omitempty"`
	Allow   bool      `json:"allow,omitempty"`
	Answer  string    `json:"answer,omitempty"`
	Key     string    `json:"key,omitempty"` // 패스키 ID, approval 이면 승인 ID
	Always  bool      `json:"always,omitempty"`
}

type pkChallenge struct {
	kind         string // create | get
	rpID, origin string
	value        []byte
	name         string
	action       pkAction
	exp          time.Time
}

type passkeyState struct {
	mu sync.Mutex
	ch map[string]pkChallenge
}

func (s *Server) passkeysFile() string { return filepath.Join(s.Core.Root, "passkeys.json") }

// loadPasskeys: s.pk.mu 를 잡고 부른다. 파일이 깨졌으면 오류 (빈 목록으로 덮어써 승인 없이 첫 키를 등록하게 되지 않게).
func (s *Server) loadPasskeys() ([]*passkey, error) {
	b, err := os.ReadFile(s.passkeysFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ks []*passkey
	if err := json.Unmarshal(b, &ks); err != nil {
		return nil, &core.Error{Status: 500, Code: "passkeys_broken", Message: "passkeys.json 을 읽을 수 없음: " + err.Error()}
	}
	now := time.Now()
	return slices.DeleteFunc(ks, func(k *passkey) bool {
		return k == nil || k.Status == pkPending && now.Sub(k.Created) > pkPendingTTL
	}), nil
}

func (s *Server) savePasskeys(ks []*passkey) error {
	b, _ := json.MarshalIndent(ks, "", "  ")
	tmp := s.passkeysFile() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.passkeysFile())
}

// PasskeyCount 는 쓸 수 있는(승인된) 패스키 수.
func (s *Server) PasskeyCount() int {
	s.pk.mu.Lock()
	defer s.pk.mu.Unlock()
	ks, _ := s.loadPasskeys()
	n := 0
	for _, k := range ks {
		if k.Status == pkActive {
			n++
		}
	}
	return n
}

var errPkIP = &core.Error{Status: 400, Code: "passkey_host", Message: "이 주소에서는 패스키를 쓸 수 없음 (브라우저 규칙: HTTPS 도메인 주소 또는 http://localhost). 이 PC 에서는 http://localhost:<포트>, 밖에서는 도메인 주소로 여세요"}

// passkeyRP 는 이 화면의 RP ID(도메인)와 출처(origin). 게이트웨이 뒤면 게이트웨이가 알려 준 주소.
func passkeyRP(r *http.Request) (rpID, origin string, err error) {
	host, scheme := r.Host, "http"
	if isRemoteWeb(r) {
		scheme = "https"
	}
	if viaGateway(r) {
		if fh := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0]); fh != "" {
			host = fh
		}
		scheme = "https"
	}
	host = strings.ToLower(host)
	name := host
	if h, _, e := net.SplitHostPort(host); e == nil {
		name = h
	}
	name = strings.Trim(name, "[]")
	if name == "" || net.ParseIP(name) != nil || (scheme == "http" && name != "localhost") {
		return "", "", errPkIP
	}
	return name, scheme + "://" + host, nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func unb64(s string) ([]byte, error) {
	s = strings.TrimRight(s, "=")
	s = strings.NewReplacer("+", "-", "/", "_").Replace(s)
	return base64.RawURLEncoding.DecodeString(s)
}

func (s *Server) newChallenge(c pkChallenge) (string, pkChallenge) {
	c.value = make([]byte, 32)
	_, _ = rand.Read(c.value)
	c.exp = time.Now().Add(pkChallengeTTL)
	id := randToken(18)
	s.pk.mu.Lock()
	defer s.pk.mu.Unlock()
	if s.pk.ch == nil {
		s.pk.ch = map[string]pkChallenge{}
	}
	for k, v := range s.pk.ch {
		if time.Now().After(v.exp) {
			delete(s.pk.ch, k)
		}
	}
	s.pk.ch[id] = c
	return id, c
}

// takeChallenge 는 challenge 를 꺼낸다 (한 번만). 이 화면(주소)에서 만든 것이어야 한다.
func (s *Server) takeChallenge(id, kind string, r *http.Request) (pkChallenge, error) {
	rpID, origin, err := passkeyRP(r)
	if err != nil {
		return pkChallenge{}, err
	}
	s.pk.mu.Lock()
	c, ok := s.pk.ch[id]
	delete(s.pk.ch, id)
	s.pk.mu.Unlock()
	if !ok || c.kind != kind || time.Now().After(c.exp) || c.rpID != rpID || c.origin != origin {
		return pkChallenge{}, &core.Error{Status: 400, Code: "passkey_expired", Message: "확인 요청이 만료됐거나 없음. 다시 누르세요"}
	}
	return c, nil
}

func pkFail(msg string) error {
	return &core.Error{Status: 403, Code: "passkey_invalid", Message: "패스키 확인 실패: " + msg}
}

// checkClientData 는 브라우저가 서명한 clientDataJSON 이 이 요청(종류·challenge·출처)의 것인지 본다.
func checkClientData(raw []byte, typ string, c pkChallenge) error {
	var cd struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}
	if err := json.Unmarshal(raw, &cd); err != nil {
		return pkFail("clientData 를 읽을 수 없음")
	}
	if cd.Type != typ {
		return pkFail("종류가 다름")
	}
	got, err := unb64(cd.Challenge)
	if err != nil || subtle.ConstantTimeCompare(got, c.value) != 1 {
		return pkFail("challenge 가 다름")
	}
	if cd.Origin != c.origin || cd.CrossOrigin {
		return pkFail("출처가 다름 (" + cd.Origin + ")")
	}
	return nil
}

// checkAuthData 는 인증기 데이터의 RP ID 해시와 사람 확인(UP·UV) 표시를 보고 서명 횟수를 돌려준다.
func checkAuthData(ad []byte, rpID string) (flags byte, count uint32, err error) {
	if len(ad) < 37 {
		return 0, 0, pkFail("인증기 데이터가 짧음")
	}
	h := sha256.Sum256([]byte(rpID))
	if !bytes.Equal(ad[:32], h[:]) {
		return 0, 0, pkFail("다른 주소의 패스키")
	}
	flags = ad[32]
	if flags&0x01 == 0 {
		return 0, 0, pkFail("사람이 누르지 않음 (user presence)")
	}
	if flags&0x04 == 0 {
		return 0, 0, pkFail("지문·얼굴·PIN 확인을 거치지 않음 (user verification)")
	}
	return flags, binary.BigEndian.Uint32(ad[33:37]), nil
}

func parseKey(der []byte, alg int) (any, error) {
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, pkFail("공개키를 읽을 수 없음")
	}
	ok := false
	switch pub.(type) {
	case *ecdsa.PublicKey:
		ok = alg == algES256
	case *rsa.PublicKey:
		ok = alg == algRS256
	case ed25519.PublicKey:
		ok = alg == algEdDSA
	}
	if !ok {
		return nil, pkFail("지원하지 않는 키 형식")
	}
	return pub, nil
}

func verifySig(der []byte, alg int, data, sig []byte) error {
	pub, err := parseKey(der, alg)
	if err != nil {
		return err
	}
	h := sha256.Sum256(data)
	good := false
	switch k := pub.(type) {
	case *ecdsa.PublicKey:
		good = ecdsa.VerifyASN1(k, h[:], sig)
	case *rsa.PublicKey:
		good = rsa.VerifyPKCS1v15(k, crypto.SHA256, h[:], sig) == nil
	case ed25519.PublicKey:
		good = ed25519.Verify(k, data, sig)
	}
	if !good {
		return pkFail("서명이 맞지 않음")
	}
	return nil
}

type pkView struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	RPID     string     `json:"rp_id"`
	Status   string     `json:"status"`
	Created  time.Time  `json:"created_at"`
	LastUsed *time.Time `json:"last_used,omitempty"`
}

func (s *Server) passkeyRoutes(h func(string, handler)) {
	c := s.Core
	// 목록과 이 화면에서 쓸 수 있는지 (rp_id 가 비면 이 주소에서는 못 씀)
	h("GET /passkeys", func(w http.ResponseWriter, r *http.Request) (any, error) {
		rpID, _, rpErr := passkeyRP(r)
		s.pk.mu.Lock()
		ks, err := s.loadPasskeys()
		s.pk.mu.Unlock()
		if err != nil {
			return nil, err
		}
		list, active, here := []pkView{}, 0, 0
		for _, k := range ks {
			list = append(list, pkView{k.ID, k.Name, k.RPID, k.Status, k.Created, k.LastUsed})
			if k.Status == pkActive {
				active++
				if k.RPID == rpID {
					here++
				}
			}
		}
		out := map[string]any{"keys": list, "rp_id": rpID, "active": active, "here": here}
		if rpErr != nil {
			out["unavailable"] = rpErr.(*core.Error).Message
		}
		return out, nil
	})
	// 에이전트가 확인하는 상태 (원격 에이전트도): 이 PC 가 패스키 확인을 쓰는지
	h("GET /passkeys/status", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return map[string]any{"active": s.PasskeyCount()}, nil
	})

	// 등록 1단계: 브라우저의 navigator.credentials.create 에 넘길 값
	h("POST /passkeys/register/begin", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var b struct{ Name string }
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		b.Name = strings.TrimSpace(b.Name)
		if b.Name == "" {
			b.Name = "패스키"
		}
		if r := []rune(b.Name); len(r) > 40 {
			b.Name = string(r[:40])
		}
		rpID, origin, err := passkeyRP(r)
		if err != nil {
			return nil, err
		}
		s.pk.mu.Lock()
		ks, err := s.loadPasskeys()
		s.pk.mu.Unlock()
		if err != nil {
			return nil, err
		}
		pending := 0
		exclude := []map[string]any{}
		for _, k := range ks {
			if k.Status == pkPending {
				pending++
			}
			if k.RPID == rpID {
				exclude = append(exclude, map[string]any{"type": "public-key", "id": k.ID})
			}
		}
		if pending >= pkMaxPending {
			return nil, &core.Error{Status: 429, Code: "too_many_pending", Message: "승인을 기다리는 패스키가 너무 많음. 먼저 승인하거나 지우세요"}
		}
		id, ch := s.newChallenge(pkChallenge{kind: "create", rpID: rpID, origin: origin, name: b.Name})
		m := c.Machine()
		uid := sha256.Sum256([]byte("atalk-owner:" + m.ID))
		return map[string]any{"challenge_id": id, "options": map[string]any{
			"challenge": b64(ch.value),
			"rp":        map[string]any{"id": rpID, "name": "ATalk " + m.Name},
			"user":      map[string]any{"id": b64(uid[:16]), "name": "atalk@" + m.Name, "displayName": "ATalk 사용자 (" + m.Name + ")"},
			"pubKeyCredParams": []map[string]any{
				{"type": "public-key", "alg": algES256}, {"type": "public-key", "alg": algEdDSA}, {"type": "public-key", "alg": algRS256},
			},
			"excludeCredentials":     exclude,
			"authenticatorSelection": map[string]any{"userVerification": "required", "residentKey": "preferred"},
			"attestation":            "none",
			"timeout":                int(pkChallengeTTL / time.Millisecond),
		}}, nil
	})
	// 등록 2단계: 브라우저가 만든 키를 받는다. 처음 키는 바로 쓰이고, 그 뒤 키는 승인 대기
	h("POST /passkeys/register/finish", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var b struct {
			ChallengeID string `json:"challenge_id"`
			ID          string `json:"id"`
			ClientData  string `json:"client_data"`
			AuthData    string `json:"auth_data"`
			PublicKey   string `json:"public_key"`
			Alg         int    `json:"alg"`
		}
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		ch, err := s.takeChallenge(b.ChallengeID, "create", r)
		if err != nil {
			return nil, err
		}
		cd, e1 := unb64(b.ClientData)
		ad, e2 := unb64(b.AuthData)
		pub, e3 := unb64(b.PublicKey)
		rawID, e4 := unb64(b.ID)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || len(rawID) == 0 {
			return nil, pkFail("값을 읽을 수 없음")
		}
		if err := checkClientData(cd, "webauthn.create", ch); err != nil {
			return nil, err
		}
		flags, count, err := checkAuthData(ad, ch.rpID)
		if err != nil {
			return nil, err
		}
		// 인증기 데이터 안의 credential id 가 브라우저가 알려 준 id 와 같은지 (AT 표시: aaguid 16 + 길이 2 + id)
		if flags&0x40 == 0 || len(ad) < 55 {
			return nil, pkFail("새 키 정보가 없음")
		}
		n := int(binary.BigEndian.Uint16(ad[53:55]))
		if len(ad) < 55+n || !bytes.Equal(ad[55:55+n], rawID) {
			return nil, pkFail("키 id 가 다름")
		}
		if _, err := parseKey(pub, b.Alg); err != nil {
			return nil, err
		}
		s.pk.mu.Lock()
		defer s.pk.mu.Unlock()
		ks, err := s.loadPasskeys()
		if err != nil {
			return nil, err
		}
		status := pkActive
		for _, k := range ks {
			if k.ID == b64(rawID) {
				return nil, &core.Error{Status: 409, Code: "passkey_exists", Message: "이미 등록된 패스키"}
			}
			if k.Status == pkActive {
				status = pkPending
			}
		}
		k := &passkey{ID: b64(rawID), Name: ch.name, RPID: ch.rpID, Alg: b.Alg, PublicKey: pub, SignCount: count, Status: status, Created: time.Now()}
		if err := s.savePasskeys(append(ks, k)); err != nil {
			return nil, err
		}
		return map[string]any{"key": pkView{k.ID, k.Name, k.RPID, k.Status, k.Created, nil}}, nil
	})
	// 승인 대기 중인 패스키는 승인 없이 지울 수 있다 (쓰이는 키를 지우려면 패스키 승인: delete_key)
	h("POST /passkeys/discard", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var b struct{ Key string }
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		s.pk.mu.Lock()
		defer s.pk.mu.Unlock()
		ks, err := s.loadPasskeys()
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(ks, func(k *passkey) bool { return k.ID == b.Key })
		if i < 0 || ks[i].Status != pkPending {
			return nil, &core.Error{Status: 409, Code: "not_pending", Message: "승인 대기 중인 패스키가 아님 (쓰이는 키는 패스키로 승인하고 지우세요)"}
		}
		return struct{}{}, s.savePasskeys(slices.Delete(ks, i, i+1))
	})

	// 승인 1단계: 할 일을 정해 두고 navigator.credentials.get 에 넘길 값을 받는다
	h("POST /passkeys/assert/begin", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var a pkAction
		if err := readBody(r, &a); err != nil {
			return nil, err
		}
		switch a.Kind {
		case "say":
			if a.Room == "" || a.Agent == "" || strings.TrimSpace(a.Text) == "" {
				return nil, &core.Error{Status: 400, Code: "bad_action", Message: "room·agent·text 가 필요함"}
			}
		case "answer":
			if a.Agent == "" {
				return nil, &core.Error{Status: 400, Code: "bad_action", Message: "agent 가 필요함"}
			}
		case "approval": // 도구 승인 카드 (rules.go)
			if a.Room == "" || a.Key == "" {
				return nil, &core.Error{Status: 400, Code: "bad_action", Message: "room·key 가 필요함"}
			}
		case "approve_key", "delete_key":
			if a.Key == "" {
				return nil, &core.Error{Status: 400, Code: "bad_action", Message: "key 가 필요함"}
			}
		default:
			return nil, &core.Error{Status: 400, Code: "bad_action", Message: "kind 는 say|answer|approval|approve_key|delete_key"}
		}
		rpID, origin, err := passkeyRP(r)
		if err != nil {
			return nil, err
		}
		s.pk.mu.Lock()
		ks, err := s.loadPasskeys()
		s.pk.mu.Unlock()
		if err != nil {
			return nil, err
		}
		allow := []map[string]any{}
		for _, k := range ks {
			if k.Status == pkActive && k.RPID == rpID {
				allow = append(allow, map[string]any{"type": "public-key", "id": k.ID})
			}
		}
		if len(allow) == 0 {
			return nil, &core.Error{Status: 409, Code: "no_passkey", Message: "이 주소(" + rpID + ")에 등록된 패스키가 없음. 설정에서 등록하세요"}
		}
		id, ch := s.newChallenge(pkChallenge{kind: "get", rpID: rpID, origin: origin, action: a})
		return map[string]any{"challenge_id": id, "options": map[string]any{
			"challenge": b64(ch.value), "rpId": rpID, "allowCredentials": allow,
			"userVerification": "required", "timeout": int(pkChallengeTTL / time.Millisecond),
		}}, nil
	})
	// 승인 2단계: 서명을 검증하고, 정해 둔 일을 데몬의 확인(Verified)을 붙여 한다
	h("POST /passkeys/assert/finish", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var b struct {
			ChallengeID string `json:"challenge_id"`
			ID          string `json:"id"`
			ClientData  string `json:"client_data"`
			AuthData    string `json:"auth_data"`
			Signature   string `json:"signature"`
		}
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		ch, err := s.takeChallenge(b.ChallengeID, "get", r)
		if err != nil {
			return nil, err
		}
		cd, e1 := unb64(b.ClientData)
		ad, e2 := unb64(b.AuthData)
		sig, e3 := unb64(b.Signature)
		rawID, e4 := unb64(b.ID)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
			return nil, pkFail("값을 읽을 수 없음")
		}
		if err := checkClientData(cd, "webauthn.get", ch); err != nil {
			return nil, err
		}
		_, count, err := checkAuthData(ad, ch.rpID)
		if err != nil {
			return nil, err
		}
		cdHash := sha256.Sum256(cd)
		signed := append(slices.Clone(ad), cdHash[:]...)

		s.pk.mu.Lock()
		ks, err := s.loadPasskeys()
		if err != nil {
			s.pk.mu.Unlock()
			return nil, err
		}
		i := slices.IndexFunc(ks, func(k *passkey) bool { return k.ID == b64(rawID) })
		if i < 0 || ks[i].Status != pkActive || ks[i].RPID != ch.rpID {
			s.pk.mu.Unlock()
			return nil, pkFail("등록되지 않았거나 승인되지 않은 패스키")
		}
		k := ks[i]
		if err := verifySig(k.PublicKey, k.Alg, signed, sig); err != nil {
			s.pk.mu.Unlock()
			return nil, err
		}
		if (count != 0 || k.SignCount != 0) && count <= k.SignCount { // 서명 횟수가 줄면 키가 복제됐을 수 있다
			s.pk.mu.Unlock()
			return nil, pkFail("서명 횟수가 맞지 않음 (키 복제 의심)")
		}
		now := time.Now()
		k.SignCount, k.LastUsed = count, &now
		a := ch.action
		switch a.Kind {
		case "approve_key":
			j := slices.IndexFunc(ks, func(x *passkey) bool { return x.ID == a.Key })
			if j < 0 {
				s.pk.mu.Unlock()
				return nil, &core.Error{Status: 404, Code: "no_key", Message: "그 패스키가 없음"}
			}
			ks[j].Status = pkActive
		case "delete_key":
			j := slices.IndexFunc(ks, func(x *passkey) bool { return x.ID == a.Key })
			if j < 0 {
				s.pk.mu.Unlock()
				return nil, &core.Error{Status: 404, Code: "no_key", Message: "그 패스키가 없음"}
			}
			ks = slices.Delete(ks, j, j+1)
		}
		err = s.savePasskeys(ks)
		s.pk.mu.Unlock()
		if err != nil {
			return nil, err
		}
		v := &core.Verification{By: "passkey", Key: k.Name, At: now.UTC().Format("2006-01-02T15:04:05.000Z")}
		switch a.Kind {
		case "say":
			var msg core.Message
			if a.To != nil {
				msg, err = c.SayToV(a.Agent, a.Room, *a.To, a.Text, a.ReplyTo, v, loginOf(r))
			} else {
				msg, err = c.SayReplyV(a.Agent, a.Room, a.Text, a.ReplyTo, v, loginOf(r))
			}
			return map[string]any{"message": msg}, err
		case "answer":
			return map[string]any{}, s.answerCard(a.Agent, a.Allow, a.Answer, v, loginOf(r))
		case "approval":
			ap, err := c.AnswerApproval(a.Room, a.Key, a.Allow, a.Always, loginOf(r), v)
			return map[string]any{"approval": ap}, err
		}
		return map[string]any{}, nil
	})
}
