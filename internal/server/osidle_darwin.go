package server

import (
	"os/exec"
	"regexp"
	"strconv"
	"time"
)

var hidIdleRe = regexp.MustCompile(`"HIDIdleTime" = (\d+)`)

// osIdle 은 이 맥에 마지막으로 키보드·마우스 입력이 있은 뒤 지난 시간 (IOHIDSystem 의 HIDIdleTime, 나노초).
func osIdle() (time.Duration, bool) {
	out, err := exec.Command("ioreg", "-c", "IOHIDSystem", "-d", "4").Output()
	if err != nil {
		return 0, false
	}
	m := hidIdleRe.FindSubmatch(out)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(string(m[1]), 10, 64)
	if err != nil {
		return 0, false
	}
	return time.Duration(n), true
}
