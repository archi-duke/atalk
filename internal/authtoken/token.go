// Package authtoken 은 인증 서버가 서명하고 각 PC 의 ATalk 이 검증하는 확인서.
// "<주장 JSON 의 base64url>.<Ed25519 서명의 base64url>"
package authtoken

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
)

const (
	domain = "atalk-auth-v1\n" // 같은 키를 다른 데 쓰더라도 서명이 섞이지 않게
	TTL    = 60 * time.Second
	skew   = 60 * time.Second // 두 PC 의 시계 차이
)

// Claims 는 "이 사람이 target 에 로그인하려 함, 구글이 확인함".
type Claims struct {
	Iss   string `json:"iss"` // 인증 서버 주소
	Aud   string `json:"aud"` // 돌아갈 ATalk 의 주소 (https://호스트:포트)
	Nonce string `json:"nonce"`
	Sub   string `json:"sub"`
	Email string `json:"email"`
	Exp   int64  `json:"exp"`
}

var b64 = base64.RawURLEncoding.Strict()

func Sign(key ed25519.PrivateKey, c Claims) (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	p := b64.EncodeToString(b)
	return p + "." + b64.EncodeToString(ed25519.Sign(key, []byte(domain+p))), nil
}

// Verify 는 서명, 발급자, 대상, 시간을 확인한다. nonce 는 부르는 쪽이 (한 번만 쓰이게) 확인한다.
func Verify(key ed25519.PublicKey, tok, iss, aud string, now time.Time) (c Claims, err error) {
	bad := errors.New("확인서가 올바르지 않습니다.")
	p, s, ok := strings.Cut(tok, ".")
	sig, err := b64.DecodeString(s)
	if !ok || err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, []byte(domain+p), sig) {
		return Claims{}, bad
	}
	b, err := b64.DecodeString(p)
	if err != nil || json.Unmarshal(b, &c) != nil || c.Iss != iss || c.Aud != aud || c.Nonce == "" || c.Sub == "" || c.Email == "" {
		return Claims{}, bad
	}
	if exp := time.Unix(c.Exp, 0); now.After(exp.Add(skew)) || exp.After(now.Add(TTL+skew)) {
		return Claims{}, errors.New("확인서가 만료됐습니다 (두 PC 의 시계가 맞는지 확인하세요). 다시 로그인하세요.")
	}
	return c, nil
}

// Origin 은 https://호스트[:포트] 형식만 받아 정리한다 (경로·계정·쿼리가 있으면 오류).
func Origin(s string) (string, error) {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" ||
		strings.ContainsAny(u.Host, "\\\"'<> ") || strings.HasSuffix(u.Host, ":") {
		return "", errors.New("주소는 https://호스트[:포트] 형식이어야 함")
	}
	host := strings.ToLower(u.Host)
	return "https://" + strings.TrimSuffix(host, ":443"), nil
}

func EncodeKey(k ed25519.PublicKey) string { return b64.EncodeToString(k) }

func DecodeKey(s string) (ed25519.PublicKey, error) {
	b, err := b64.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("인증 서버 공개키가 올바르지 않음")
	}
	return b, nil
}
