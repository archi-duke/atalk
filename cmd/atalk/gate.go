package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"atalk/internal/authgate"
	"atalk/internal/authtoken"
	"atalk/internal/paths"
)

type authGateConfig struct {
	Origin   string   `json:"origin"`
	Broker   string   `json:"broker"`
	Key      string   `json:"key"`
	Allow    []string `json:"allow"`
	Secret   string   `json:"secret"`
	TTLHours int      `json:"ttl_hours"`
}

// runAuthGate: atalk auth-gate set ORIGIN --broker URL --allow a@b,c@d [--key 공개키] [--ttl-hours 12]
//
//	atalk auth-gate [--addr 127.0.0.1:7431]
//
// ATalk 이 아닌 웹 서비스(게이트웨이의 forward_auth) 앞에 인증 서버 로그인을 씌운다. 이 PC 안에만 연다.
func runAuthGate(at args) {
	dir := filepath.Join(paths.ConfigDir(), "auth-gate")
	file := filepath.Join(dir, "config.json")
	var c authGateConfig
	if b, err := os.ReadFile(file); err == nil {
		check(json.Unmarshal(b, &c))
	}
	if len(at.pos) > 0 {
		if at.pos[0] != "set" {
			fail("bad_arg", "atalk auth-gate [set ORIGIN --broker URL --allow 이메일,…]")
		}
		var err error
		c.Origin, err = authtoken.Origin(at.arg(1, "ORIGIN"))
		check(err)
		c.Broker, err = authtoken.Origin(at.str("broker"))
		check(err)
		if c.Key = at.str("key"); c.Key == "" {
			c.Key = fetchKey(c.Broker)
		}
		_, err = authtoken.DecodeKey(c.Key)
		check(err)
		c.Allow = nil
		for _, a := range strings.Split(at.str("allow"), ",") {
			if a = strings.ToLower(strings.TrimSpace(a)); a != "" {
				c.Allow = append(c.Allow, a)
			}
		}
		if len(c.Allow) == 0 {
			fail("bad_arg", "--allow 로 들어올 수 있는 이메일을 하나 이상 주세요")
		}
		c.TTLHours = at.num("ttl-hours", 12)
		if c.Secret == "" { // 다시 설정해도 쿠키 서명 키는 유지 (로그인이 풀리지 않게)
			b := make([]byte, 32)
			_, _ = rand.Read(b)
			c.Secret = base64.RawURLEncoding.EncodeToString(b)
		}
		check(os.MkdirAll(dir, 0o700))
		b, _ := json.MarshalIndent(c, "", "  ")
		check(os.WriteFile(file, b, 0o600))
		fmt.Println("저장함. 들어오는 주소 " + c.Origin + ", 인증 서버 " + c.Broker + ", 허용 " + strings.Join(c.Allow, ", "))
		return
	}
	if c.Origin == "" {
		fail("not_configured", "먼저 atalk auth-gate set ORIGIN --broker URL --allow 이메일")
	}
	key, err := authtoken.DecodeKey(c.Key)
	check(err)
	secret, err := base64.RawURLEncoding.DecodeString(c.Secret)
	if err != nil || len(secret) < 32 {
		fail("bad_config", "쿠키 서명 키가 올바르지 않음. auth-gate set 을 다시 하세요")
	}
	ttl := time.Duration(c.TTLHours) * time.Hour
	if ttl <= 0 {
		ttl = 12 * time.Hour
	}
	g := &authgate.Gate{Origin: c.Origin, Broker: c.Broker, Key: key, Allow: c.Allow, Secret: secret, TTL: ttl}
	addr := at.str("addr")
	if addr == "" {
		addr = "127.0.0.1:7431"
	}
	hs := &http.Server{Addr: addr, Handler: g.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 20 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10}
	fmt.Println("인증 문지기: " + addr + "  (들어오는 주소 " + c.Origin + ", 인증 서버 " + c.Broker + ")")
	check(hs.ListenAndServe())
}

func fetchKey(broker string) string {
	hc := &http.Client{Timeout: 10 * time.Second}
	resp, err := hc.Get(broker + "/auth/key")
	if err != nil {
		fail("no_key", "인증 서버에서 공개키를 받지 못함 ("+err.Error()+"). --key 로 넣으세요")
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if resp.StatusCode != http.StatusOK {
		fail("no_key", fmt.Sprintf("인증 서버가 공개키를 주지 않음 (%d)", resp.StatusCode))
	}
	return strings.TrimSpace(string(b))
}
