//go:build darwin

package daemon

import (
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// macOS: 로그인 시 데몬 자동 시작 = 사용자 LaunchAgent (~/Library/LaunchAgents/com.atalk.daemon.plist, RunAtLoad).
// `atalk daemon start` 는 데몬을 따로 띄우고 바로 끝나므로 KeepAlive 없이, 띄운 데몬이 함께 죽지 않게 AbandonProcessGroup.
// launchd 의 PATH 는 짧아 숨김 턴·요약이 claude·codex·opencode 를 못 찾으므로, 켤 때의 PATH 를 함께 적는다.

const launchLabel = "com.atalk.daemon"

func launchPlist() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchLabel+".plist"), nil
}

// AutostartCommand 는 로그인 시 실행할 명령줄.
func AutostartCommand() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`"%s" daemon start`, exe), nil
}

func plistBody(exe, path string) string {
	x := html.EscapeString
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>` + launchLabel + `</string>
	<key>ProgramArguments</key>
	<array><string>` + x(exe) + `</string><string>daemon</string><string>start</string></array>
	<key>RunAtLoad</key><true/>
	<key>AbandonProcessGroup</key><true/>
	<key>EnvironmentVariables</key>
	<dict><key>PATH</key><string>` + x(path) + `</string></dict>
</dict>
</plist>
`
}

// SetAutostart 는 로그인 시 데몬 자동 시작을 켜거나 끈다. 켜면 다음 로그인부터 (지금 떠 있는 데몬은 그대로).
func SetAutostart(on bool) error {
	p, err := launchPlist()
	if err != nil {
		return err
	}
	if !on {
		_ = exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), launchLabel)).Run()
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(plistBody(exe, os.Getenv("PATH"))), 0o644)
}

// Autostart 는 등록된 자동 시작 명령줄을 돌려준다 (없으면 "").
func Autostart() string {
	p, err := launchPlist()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	s := string(b)
	if i := strings.Index(s, "<array><string>"); i >= 0 {
		s = s[i+len("<array><string>"):]
		if j := strings.Index(s, "</string>"); j >= 0 {
			return fmt.Sprintf(`"%s" daemon start`, html.UnescapeString(s[:j]))
		}
	}
	return p
}
