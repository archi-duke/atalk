//go:build !windows && !darwin

package daemon

import "errors"

func AutostartCommand() (string, error) {
	return "", errors.New("자동 시작 등록은 Windows·macOS 만 지원함")
}

// SetAutostart: Linux(systemd --user) 는 아직 미지원.
func SetAutostart(on bool) error {
	return errors.New("자동 시작 등록은 Windows·macOS 만 지원함 (systemd --user 로 `atalk daemon start` 를 등록하세요)")
}

func Autostart() string { return "" }
