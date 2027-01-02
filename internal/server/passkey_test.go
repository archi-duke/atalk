package server

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"atalk/internal/core"
)

// fakeAuthenticator 는 브라우저+보안칩 흉내: 등록·서명 값을 WebAuthn 과 같은 모양으로 만든다.
type fakeAuthenticator struct {
	key   *ecdsa.PrivateKey
	id    []byte
	count uint32
	rpID  string
}

func newFakeAuth(t *testing.T, rpID string) *fakeAuthenticator {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &fakeAuthenticator{key: k, id: id, rpID: rpID}
}

func (a *fakeAuthenticator) authData(flags byte, attested bool) []byte {
	h := sha256.Sum256([]byte(a.rpID))
	a.count++
	b := append(h[:], flags)
	b = binary.BigEndian.AppendUint32(b, a.count)
	if attested {
		b = append(b, make([]byte, 16)...) // aaguid
		b = binary.BigEndian.AppendUint16(b, uint16(len(a.id)))
		b = append(b, a.id...)
		b = append(b, 0xa0) // COSE 키 자리 (데몬은 SPKI 를 씀)
	}
	return b
}

func clientData(typ, challenge, origin string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": origin})
	return b
}

type pkTest struct {
	t      *testing.T
	base   string
	host   string
	origin string
}

func (p pkTest) call(method, path string, body any) (map[string]any, int) {
	p.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, p.base+path, rd)
	req.Host = p.host
	req.Header.Set("content-type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return out, res.StatusCode
}

func (p pkTest) register(a *fakeAuthenticator, name string) map[string]any {
	p.t.Helper()
	b, st := p.call("POST", "/passkeys/register/begin", map[string]any{"name": name})
	if st != 200 {
		p.t.Fatal(b)
	}
	ch := b["options"].(map[string]any)["challenge"].(string)
	pub, _ := x509.MarshalPKIXPublicKey(&a.key.PublicKey)
	out, st := p.call("POST", "/passkeys/register/finish", map[string]any{
		"challenge_id": b["challenge_id"], "id": b64(a.id), "client_data": b64(clientData("webauthn.create", ch, p.origin)),
		"auth_data": b64(a.authData(0x45, true)), "public_key": b64(pub), "alg": algES256,
	})
	if st != 200 {
		p.t.Fatal(out)
	}
	return out["key"].(map[string]any)
}

// assert 는 action 을 패스키로 승인한다. bad 로 값을 망가뜨려 거부되는지 본다 (signature|origin|uv).
func (p pkTest) assert(a *fakeAuthenticator, action map[string]any, bad string) (map[string]any, int) {
	p.t.Helper()
	b, st := p.call("POST", "/passkeys/assert/begin", action)
	if st != 200 {
		return b, st
	}
	ch := b["options"].(map[string]any)["challenge"].(string)
	origin, flags := p.origin, byte(0x05)
	if bad == "origin" {
		origin = "http://evil.example"
	}
	if bad == "uv" {
		flags = 0x01
	}
	cd := clientData("webauthn.get", ch, origin)
	ad := a.authData(flags, false)
	h := sha256.Sum256(cd)
	d := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, a.key, d[:])
	if bad == "signature" {
		sig[len(sig)-1] ^= 1
	}
	return p.call("POST", "/passkeys/assert/finish", map[string]any{
		"challenge_id": b["challenge_id"], "id": b64(a.id), "client_data": b64(cd), "auth_data": b64(ad), "signature": b64(sig),
	})
}

func TestPasskeyApproval(t *testing.T) {
	srv, err := New(Options{Root: t.TempDir(), Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	port, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	host := fmt.Sprintf("localhost:%d", port)
	p := pkTest{t: t, base: fmt.Sprintf("http://127.0.0.1:%d", port), host: host, origin: "http://" + host}

	name := "마스터"
	ra, err := srv.Core.Register(core.RegisterInput{Kind: "claude-code", SessionID: "s1", Name: &name})
	if err != nil {
		t.Fatal(err)
	}
	me := ra.Agent.ID
	if _, err := srv.Core.CreateRoom(me, "r", "방", 0); err != nil {
		t.Fatal(err)
	}

	// IP 주소로 연 화면에서는 패스키를 쓸 수 없다 (브라우저 규칙)
	if b, st := (pkTest{t: t, base: p.base, host: fmt.Sprintf("127.0.0.1:%d", port)}).call("POST", "/passkeys/register/begin", map[string]any{}); st != 400 {
		t.Fatal("ip host", b)
	}
	// 등록 전: 승인할 패스키가 없음
	if b, st := p.call("POST", "/passkeys/assert/begin", map[string]any{"kind": "say", "room": "r", "agent": me, "text": "머지해"}); st != 409 {
		t.Fatal(b)
	}

	phone := newFakeAuth(t, "localhost")
	if k := p.register(phone, "휴대폰"); k["status"] != pkActive {
		t.Fatal("첫 패스키는 바로 쓰임", k)
	}
	if srv.PasskeyCount() != 1 {
		t.Fatal(srv.PasskeyCount())
	}
	// 두 번째 패스키는 승인 대기 — 에이전트가 몰래 키를 더해도 쓰이지 않는다
	other := newFakeAuth(t, "localhost")
	k2 := p.register(other, "모르는 키")
	if k2["status"] != pkPending {
		t.Fatal(k2)
	}
	if b, st := p.assert(other, map[string]any{"kind": "say", "room": "r", "agent": me, "text": "머지해"}, ""); st != 403 {
		t.Fatal("승인 대기 키로 승인됨", b)
	}

	// 패스키로 보낸 말: verified 가 붙은 사람 메시지
	b, st := p.assert(phone, map[string]any{"kind": "say", "room": "r", "agent": me, "to": []string{me}, "text": "머지하고 반영해"}, "")
	if st != 200 {
		t.Fatal(b)
	}
	msgs, _ := srv.Core.ReadMessages("r", 0, 100)
	last := msgs[len(msgs)-1]
	if last.Body != "머지하고 반영해" || last.Human == "" || last.Verified == nil || last.Verified.Key != "휴대폰" || last.Verified.By != "passkey" {
		t.Fatalf("%+v", last)
	}

	// 요청 본문으로는 verified 를 붙일 수 없다 (/messages, /say)
	p.call("POST", "/rooms/r/messages", map[string]any{"agent": me, "body": "가짜 승인", "human": true, "verified": map[string]any{"by": "passkey", "key": "휴대폰"}})
	p.call("POST", "/rooms/r/say", map[string]any{"agent": me, "text": "가짜 승인2", "verified": map[string]any{"by": "passkey", "key": "휴대폰"}})
	msgs, _ = srv.Core.ReadMessages("r", 0, 100)
	for _, m := range msgs[len(msgs)-2:] {
		if m.Verified != nil {
			t.Fatalf("본문으로 verified 가 붙음: %+v", m)
		}
	}

	// 망가진 서명·다른 출처·지문 확인 없음은 거부
	for _, bad := range []string{"signature", "origin", "uv"} {
		if b, st := p.assert(phone, map[string]any{"kind": "say", "room": "r", "agent": me, "text": "x"}, bad); st != 403 {
			t.Fatal(bad, st, b)
		}
	}

	// 같은 challenge 는 한 번만
	bg, _ := p.call("POST", "/passkeys/assert/begin", map[string]any{"kind": "say", "room": "r", "agent": me, "text": "한 번"})
	ch := bg["options"].(map[string]any)["challenge"].(string)
	cd := clientData("webauthn.get", ch, p.origin)
	ad := phone.authData(0x05, false)
	h := sha256.Sum256(cd)
	d := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, phone.key, d[:])
	fin := map[string]any{"challenge_id": bg["challenge_id"], "id": b64(phone.id), "client_data": b64(cd), "auth_data": b64(ad), "signature": b64(sig)}
	if b, st := p.call("POST", "/passkeys/assert/finish", fin); st != 200 {
		t.Fatal(b)
	}
	if b, st := p.call("POST", "/passkeys/assert/finish", fin); st != 400 {
		t.Fatal("replay", b)
	}

	// 질문 카드의 답도 패스키로 — 답 메시지에 verified
	if err := srv.Core.Ask(me, "머지하고 반영할까요?", []string{"반영해", "보류"}); err != nil {
		t.Fatal(err)
	}
	if b, st := p.assert(phone, map[string]any{"kind": "answer", "agent": me, "allow": true, "answer": "반영해"}, ""); st != 200 {
		t.Fatal(b)
	}
	msgs, _ = srv.Core.ReadMessages("r", 0, 100)
	last = msgs[len(msgs)-1]
	if last.Body != "답: 반영해" || last.Verified == nil {
		t.Fatalf("%+v", last)
	}

	// 승인 대기 키는 쓰이는 키로 승인해야 쓰인다
	if b, st := p.assert(phone, map[string]any{"kind": "approve_key", "key": k2["id"]}, ""); st != 200 {
		t.Fatal(b)
	}
	if b, st := p.assert(other, map[string]any{"kind": "say", "room": "r", "agent": me, "text": "이제 됨"}, ""); st != 200 {
		t.Fatal(b)
	}
	// 쓰이는 키는 패스키 승인 없이 지울 수 없다
	if b, st := p.call("POST", "/passkeys/discard", map[string]any{"key": k2["id"]}); st != 409 {
		t.Fatal(b)
	}
	if b, st := p.assert(phone, map[string]any{"kind": "delete_key", "key": k2["id"]}, ""); st != 200 {
		t.Fatal(b)
	}
	if srv.PasskeyCount() != 1 {
		t.Fatal(srv.PasskeyCount())
	}
	list, _ := p.call("GET", "/passkeys", nil)
	if list["here"].(float64) != 1 || !strings.Contains(fmt.Sprint(list["keys"]), "휴대폰") {
		t.Fatal(list)
	}
}

func TestPasskeySession(t *testing.T) {
	srv, err := New(Options{Root: t.TempDir(), Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	port, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	host := fmt.Sprintf("localhost:%d", port)
	p := pkTest{t: t, base: fmt.Sprintf("http://127.0.0.1:%d", port), host: host, origin: "http://" + host}
	name := "마스터"
	ra, err := srv.Core.Register(core.RegisterInput{Kind: "claude-code", SessionID: "s1", Name: &name})
	if err != nil {
		t.Fatal(err)
	}
	me := ra.Agent.ID
	if _, err := srv.Core.CreateRoom(me, "r", "방", 0); err != nil {
		t.Fatal(err)
	}
	phone := newFakeAuth(t, "localhost")
	k := p.register(phone, "휴대폰")
	say := func(text string) map[string]any {
		return map[string]any{"kind": "say", "room": "r", "agent": me, "to": []string{me}, "text": text}
	}
	lastMsg := func() core.Message {
		msgs, _ := srv.Core.ReadMessages("r", 0, 100)
		return msgs[len(msgs)-1]
	}

	// session 을 달라고 하지 않으면 표가 없다 (지금처럼)
	if b, _ := p.assert(phone, say("그냥"), ""); b["session"] != nil {
		t.Fatal(b)
	}
	// 서명하면서 활성 시간을 연다 (기본 5분)
	a := say("첫 승인")
	a["session"] = true
	b, st := p.assert(phone, a, "")
	if st != 200 || b["session"] == nil {
		t.Fatal(st, b)
	}
	sess := b["session"].(map[string]any)
	tok := sess["token"].(string)
	if sess["idle_ms"].(float64) != float64(5*time.Minute/time.Millisecond) {
		t.Fatal(sess)
	}
	// 표로 서명 없이: verified(session) 가 붙는다
	if b, st := p.call("POST", "/passkeys/session/act", map[string]any{"token": tok, "action": say("서명 없이")}); st != 200 {
		t.Fatal(b)
	}
	if m := lastMsg(); m.Body != "서명 없이" || m.Verified == nil || !m.Verified.Session || m.Verified.Key != "휴대폰" {
		t.Fatalf("%+v", m)
	}
	if b, st := p.call("POST", "/passkeys/session/ping", map[string]any{"token": tok}); st != 200 {
		t.Fatal(b)
	}
	// 표가 없거나 틀리면 안 됨 (에이전트가 API 를 직접 불러도)
	for _, bad := range []string{"", "가짜"} {
		if b, st := p.call("POST", "/passkeys/session/act", map[string]any{"token": bad, "action": say("가짜")}); st != 401 {
			t.Fatal(bad, b)
		}
	}
	// 다른 주소(출처)에서는 같은 표를 못 쓴다
	other := pkTest{t: t, base: p.base, host: fmt.Sprintf("127.0.0.1:%d", port)}
	if b, st := other.call("POST", "/passkeys/session/act", map[string]any{"token": tok, "action": say("다른 주소")}); st == 200 {
		t.Fatal("다른 주소에서 표가 쓰임", b)
	}
	// 패스키 키 관리와 "항상 허용"은 표로 안 됨
	if b, st := p.call("POST", "/passkeys/session/act", map[string]any{"token": tok, "action": map[string]any{"kind": "delete_key", "key": k["id"]}}); st != 403 {
		t.Fatal(b)
	}
	if b, st := p.call("POST", "/passkeys/session/act", map[string]any{"token": tok, "action": map[string]any{"kind": "approval", "room": "r", "key": "x", "allow": true, "always": true}}); st != 403 {
		t.Fatal(b)
	}
	// 입력이 설정한 시간만큼 없으면 끝
	srv.pk.mu.Lock()
	srv.pk.sess[tok].last = time.Now().Add(-6 * time.Minute)
	srv.pk.mu.Unlock()
	if b, st := p.call("POST", "/passkeys/session/act", map[string]any{"token": tok, "action": say("늦음")}); st != 401 || b["error"].(map[string]any)["code"] != "passkey_session_expired" {
		t.Fatal(st, b)
	}
	// 지금 잠금
	b, _ = p.assert(phone, a, "")
	tok = b["session"].(map[string]any)["token"].(string)
	p.call("POST", "/passkeys/session/end", map[string]any{"token": tok})
	if _, st := p.call("POST", "/passkeys/session/act", map[string]any{"token": tok, "action": say("잠금 뒤")}); st != 401 {
		t.Fatal("잠근 뒤에도 쓰임")
	}
	// 설정을 0(매번 확인)으로 하면 열지도 쓰지도 않는다
	b, _ = p.assert(phone, a, "")
	tok = b["session"].(map[string]any)["token"].(string)
	zero := 0
	if _, err := srv.Core.SetConfig(core.Config{PasskeyIdleMin: &zero}); err != nil {
		t.Fatal(err)
	}
	if _, st := p.call("POST", "/passkeys/session/act", map[string]any{"token": tok, "action": say("꺼짐")}); st != 401 {
		t.Fatal("꺼진 뒤에도 쓰임")
	}
	if b, _ := p.assert(phone, a, ""); b["session"] != nil {
		t.Fatal(b)
	}
	big := 61
	if _, err := srv.Core.SetConfig(core.Config{PasskeyIdleMin: &big}); err == nil {
		t.Fatal("61분이 받아들여짐")
	}
	// 패스키를 지우면 그 키로 연 표도 끝
	ten := 10
	srv.Core.SetConfig(core.Config{PasskeyIdleMin: &ten})
	b, _ = p.assert(phone, a, "")
	tok = b["session"].(map[string]any)["token"].(string)
	if b["session"].(map[string]any)["idle_ms"].(float64) != float64(10*time.Minute/time.Millisecond) {
		t.Fatal(b)
	}
	if b, st := p.assert(phone, map[string]any{"kind": "delete_key", "key": k["id"]}, ""); st != 200 {
		t.Fatal(b)
	}
	if _, st := p.call("POST", "/passkeys/session/act", map[string]any{"token": tok, "action": say("키 지운 뒤")}); st != 401 {
		t.Fatal("지운 키의 표가 쓰임")
	}
}

// PC 브라우저에서 연 활성 시간은 이 PC 의 키보드·마우스 입력(운영체제의 마지막 입력 시각)도 활동으로 센다
func TestPasskeySessionPCInput(t *testing.T) {
	idle := 10 * time.Second // 이 PC 에 마지막 입력이 있은 뒤 지난 시간
	osOK := true
	old := osIdleFn
	osIdleFn = func() (time.Duration, bool) { return idle, osOK }
	defer func() { osIdleFn = old }()

	srv, err := New(Options{Root: t.TempDir(), Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	port, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	host := fmt.Sprintf("localhost:%d", port)
	p := pkTest{t: t, base: fmt.Sprintf("http://127.0.0.1:%d", port), host: host, origin: "http://" + host}
	name := "마스터"
	ra, err := srv.Core.Register(core.RegisterInput{Kind: "claude-code", SessionID: "s1", Name: &name})
	if err != nil {
		t.Fatal(err)
	}
	me := ra.Agent.ID
	if _, err := srv.Core.CreateRoom(me, "r", "방", 0); err != nil {
		t.Fatal(err)
	}
	phone := newFakeAuth(t, "localhost")
	p.register(phone, "휴대폰")
	say := func(text string) map[string]any {
		return map[string]any{"kind": "say", "room": "r", "agent": me, "to": []string{me}, "text": text}
	}
	open := func(pc bool) string {
		a := say("열기")
		a["session"], a["pc_input"] = true, pc
		b, st := p.assert(phone, a, "")
		if st != 200 || b["session"].(map[string]any)["pc_input"] != pc {
			t.Fatal(st, b)
		}
		return b["session"].(map[string]any)["token"].(string)
	}
	age := func(tok string, d time.Duration) {
		srv.pk.mu.Lock()
		srv.pk.sess[tok].last = time.Now().Add(-d)
		srv.pk.mu.Unlock()
	}
	act := func(tok, text string) int {
		_, st := p.call("POST", "/passkeys/session/act", map[string]any{"token": tok, "action": say(text)})
		return st
	}

	pc, tab := open(true), open(false)
	// 화면에는 6분 동안 입력이 없었지만 이 PC 에는 10초 전에 입력이 있었다 → PC 화면은 살아 있고, 휴대폰 화면은 끝
	age(pc, 6*time.Minute)
	age(tab, 6*time.Minute)
	if st := act(pc, "터미널에서 일하는 중"); st != 200 {
		t.Fatal("PC 입력으로 살아 있어야 함", st)
	}
	if st := act(tab, "휴대폰"); st != 401 {
		t.Fatal("휴대폰 화면은 PC 입력으로 늘지 않음", st)
	}
	// 남은 시간만 묻기(input=false)는 늘리지 않는다: PC 도 6분 동안 입력이 없으면 끝
	age(pc, 6*time.Minute)
	idle = 6 * time.Minute
	b, st := p.call("POST", "/passkeys/session/ping", map[string]any{"token": pc, "input": false})
	if st != 401 {
		t.Fatal("PC 도 입력이 없으면 끝", st, b)
	}
	// PC 입력이 있으면 남은 시간은 그 입력부터
	idle = time.Minute
	pc = open(true)
	age(pc, 6*time.Minute)
	b, st = p.call("POST", "/passkeys/session/ping", map[string]any{"token": pc, "input": false})
	if left := b["left_ms"].(float64); st != 200 || left > float64(4*time.Minute/time.Millisecond)+1000 || left < float64(4*time.Minute/time.Millisecond)-1000 {
		t.Fatal(st, b)
	}
	// 이 운영체제에서 입력 시각을 모르면 화면의 입력으로만
	osOK = false
	b, _ = p.assert(phone, map[string]any{"kind": "say", "room": "r", "agent": me, "text": "x", "session": true, "pc_input": true}, "")
	if b["session"].(map[string]any)["pc_input"] != false {
		t.Fatal(b)
	}
}
