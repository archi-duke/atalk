//go:build !windows && !darwin

package core

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// ProcStart 는 프로세스가 시작된 시각: raw 는 부팅 뒤 틱 (/proc/<pid>/stat 22번째). 유닉스 시각은 모름(0). 모르면 0.
func ProcStart(pid int) (raw, ms int64) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, 0
	}
	f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	if len(f) < 20 {
		return 0, 0
	}
	raw, _ = strconv.ParseInt(f[19], 10, 64)
	return raw, 0
}
