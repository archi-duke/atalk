package paths

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// WaitMarks 는 Claude 메시지 대기 훅의 표식 파일들. 훅과 데몬의 TEMP 가 다를 수 있어 설정 폴더에 두고,
// 예전 버전의 훅·데몬과 섞여 있는 동안을 위해 TEMP 에도 둔다 (둘 중 하나라도 살아 있으면 대기 중).
func WaitMarks(id string) []string {
	n := "atalk-wait-" + id + ".gen"
	return []string{filepath.Join(ConfigDir(), "wait", n), filepath.Join(os.TempDir(), n)}
}

// ParseWaitMark 는 표식 글 "<세대>-<PID>[-<시작 표식>]" 에서 대기 훅의 PID 와 프로세스 시작 표식(core.ProcMark)을 꺼낸다.
// 예전 훅은 시작 표식 없이 "<세대>-<PID>" 를 쓴다 (mark = ""). 대기 훅이 끝나며 남긴 "ended-0", 헤드리스의 "headless-0" 은 pid 0.
func ParseWaitMark(s string) (pid int, mark string) {
	f := strings.Split(strings.TrimSpace(s), "-")
	if len(f) < 2 {
		return 0, ""
	}
	pid, _ = strconv.Atoi(f[1])
	if len(f) > 2 {
		mark = f[2]
	}
	return pid, mark
}

// WriteWaitMarks 는 표식을 두 곳에 쓰고, 쓴 파일 중 첫째를 돌려준다.
func WriteWaitMarks(id, text string) (first string) {
	for _, f := range WaitMarks(id) {
		_ = os.MkdirAll(filepath.Dir(f), 0o700)
		if os.WriteFile(f, []byte(text), 0o644) == nil && first == "" {
			first = f
		}
	}
	return
}
