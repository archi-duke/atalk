package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"atalk/internal/authserver"
	"atalk/internal/client"
	"atalk/internal/paths"
	"atalk/internal/server"
)

type authServerConfig struct {
	Base         string `json:"base"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

// runAuthServer: atalk auth-server set CLIENT_ID --base URL [--secret-file F] / atalk auth-server [--addr 127.0.0.1:7430]
// 게이트웨이(Caddy) 뒤에서 이 PC 안에만 연다. 보안 비밀은 명령줄에 남지 않게 표준 입력이나 파일로 받는다.
func runAuthServer(at args) {
	dir := filepath.Join(paths.ConfigDir(), "auth-server")
	file := filepath.Join(dir, "config.json")
	if len(at.pos) > 0 {
		if at.pos[0] != "set" {
			fail("bad_arg", "atalk auth-server [set CLIENT_ID --base URL]")
		}
		c := authServerConfig{ClientID: at.arg(1, "CLIENT_ID")}
		var err error
		c.Base, err = authserver.BaseURL(at.str("base"))
		check(err)
		if f := at.str("secret-file"); f != "" {
			b, err := os.ReadFile(f)
			check(err)
			c.ClientSecret = strings.TrimSpace(string(b))
		} else {
			fmt.Fprint(os.Stderr, "클라이언트 보안 비밀(client secret)을 붙여 넣고 Enter: ")
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			c.ClientSecret = strings.TrimSpace(line)
		}
		if c.ClientSecret == "" {
			fail("no_secret", "보안 비밀이 필요함")
		}
		check(os.MkdirAll(dir, 0o700))
		b, _ := json.MarshalIndent(c, "", "  ")
		check(os.WriteFile(file, b, 0o600))
		fmt.Println("저장함. 구글 콘솔의 승인된 리디렉션 URI 에 추가: " + c.Base + "/auth/callback")
		return
	}
	var c authServerConfig
	b, err := os.ReadFile(file)
	if err != nil {
		fail("not_configured", "먼저 atalk auth-server set CLIENT_ID --base URL")
	}
	check(json.Unmarshal(b, &c))
	key, err := authserver.LoadKey(dir)
	check(err)
	addr := at.str("addr")
	if addr == "" {
		addr = "127.0.0.1:7430"
	}
	s := &authserver.Server{Base: c.Base, ClientID: c.ClientID, Key: key, AuthURL: server.GoogleAuthURL(), Exchange: server.GoogleExchange(c.ClientID, c.ClientSecret)}
	hs := &http.Server{Addr: addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 20 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10}
	fmt.Println("인증 서버: " + addr + "  (바깥 주소 " + c.Base + "/auth)")
	check(hs.ListenAndServe())
}

// runWebAuth: atalk remote web auth [URL [--key 공개키] [--addr https://공인IP:포트,…] | off]
func runWebAuth(lc *client.Client, at args, out func(any, string)) {
	if len(at.pos) > 2 {
		u, key := at.pos[2], at.str("key")
		if u == "off" {
			u = ""
		} else {
			base, err := authserver.BaseURL(u)
			check(err)
			u = base
			if key == "" { // 처음 한 번 HTTPS 로 받아 고정한다
				hc := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
				resp, err := hc.Get(u + "/auth/key")
				if err != nil {
					fail("no_key", "인증 서버에서 공개키를 받지 못함 ("+err.Error()+"). 인증 서버 PC 에서 공개키를 보고 --key 로 넣으세요")
				}
				defer resp.Body.Close()
				b, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
				if resp.StatusCode != 200 {
					fail("no_key", fmt.Sprintf("인증 서버가 공개키를 주지 않음 (%d)", resp.StatusCode))
				}
				key = string(b)
			}
		}
		addrs := []string{}
		if l := at.list("addr"); l != nil {
			addrs = *l
		}
		_, err := lc.SetBroker(u, strings.TrimSpace(key), addrs)
		check(err)
	}
	b, err := lc.Broker()
	check(err)
	if !b.Configured {
		out(b, "인증 서버 로그인: 꺼짐  (켜기: atalk remote web auth https://도메인 [--addr https://공인IP:포트])")
		return
	}
	out(b, "인증 서버: "+b.URL+"\n  공개키: "+b.Key+"\n  LAN 말고 이 PC 로 들어오는 주소: "+strings.Join(b.Addrs, ", "))
}
