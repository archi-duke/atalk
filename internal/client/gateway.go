package client

// 공용 연결 (커넥터 쪽): 연결 하나로 카드 여럿을 등록한다 (core/gateway.go).
// 연결 정보는 <설정 폴더>/remote/<이름>.gateway.json 에 둔다. 커넥터는 이 파일의 토큰을 Authorization: Bearer 로,
// 요청하는 카드의 id 를 X-ATalk-Agent 헤더로 보낸다.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"atalk/internal/core"
	"atalk/internal/paths"
)

// GatewayConn 은 공용 연결 파일의 내용.
type GatewayConn struct {
	Gateway     string `json:"gateway"`
	URL         string `json:"url"`
	Token       string `json:"token"`
	Fingerprint string `json:"fingerprint"` // 원격 데몬 인증서의 sha256 (base64url)
	HostName    string `json:"host_name,omitempty"`
	ConnectedAt string `json:"connected_at"`
}

func gatewayFile(name string) string {
	return filepath.Join(paths.RemoteConnDir(), name+".gateway.json")
}

// PairGateway 는 호스트에서 받은 공용 연결 코드로 토큰을 받아 저장하고, 연결과 파일 경로를 돌려준다.
func PairGateway(rawURL, code, name string) (*GatewayConn, string, error) {
	if !core.IsValidGateway(name) {
		return nil, "", &Error{0, "invalid_gateway", "공용 연결 이름은 소문자/숫자/- 로 된 1~32자여야 함"}
	}
	_, fp, ok := strings.Cut(strings.TrimSpace(code), ".")
	if !ok || fp == "" {
		return nil, "", &Error{0, "bad_code", "공용 연결에는 --code 가 필요함 (호스트 PC 에서 atalk remote code --gateway " + name + ")"}
	}
	u, err := normURL(rawURL)
	if err != nil {
		return nil, "", err
	}
	var out struct {
		Token   string `json:"token"`
		Machine struct {
			Name string `json:"name"`
		} `json:"machine"`
	}
	if err := newPinned(u, fp).call("POST", "/remote/gateway", map[string]any{"code": code, "name": name}, &out, 0); err != nil {
		return nil, "", err
	}
	g := &GatewayConn{Gateway: name, URL: u, Token: out.Token, Fingerprint: fp, HostName: out.Machine.Name, ConnectedAt: time.Now().UTC().Format(time.RFC3339)}
	if err := os.MkdirAll(paths.RemoteConnDir(), 0o700); err != nil {
		return nil, "", err
	}
	b, _ := json.MarshalIndent(g, "", "  ")
	return g, gatewayFile(name), os.WriteFile(gatewayFile(name), b, 0o600)
}

// LoadGateway 는 저장한 공용 연결.
func LoadGateway(name string) (*GatewayConn, error) {
	var g GatewayConn
	if core.IsValidGateway(name) {
		if b, err := os.ReadFile(gatewayFile(name)); err == nil && json.Unmarshal(b, &g) == nil && g.Token != "" {
			return &g, nil
		}
	}
	return nil, &Error{0, "not_connected", "이 PC 에 공용 연결이 없음: " + name}
}

// Disconnect 는 원격 데몬에 토큰을 철회하게 하고 연결 파일을 지운다.
func (g *GatewayConn) Disconnect() error {
	c := newPinned(g.URL, g.Fingerprint)
	c.Token = g.Token
	err := c.DisconnectRemote()
	if e := os.Remove(gatewayFile(g.Gateway)); e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	return err
}
