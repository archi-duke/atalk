package paths

import (
	"os"
	"path/filepath"
)

// WaitMarks 는 Claude 메시지 대기 훅의 표식 파일들. 훅과 데몬의 TEMP 가 다를 수 있어 설정 폴더에 두고,
// 예전 버전의 훅·데몬과 섞여 있는 동안을 위해 TEMP 에도 둔다 (둘 중 하나라도 살아 있으면 대기 중).
func WaitMarks(id string) []string {
	n := "atalk-wait-" + id + ".gen"
	return []string{filepath.Join(ConfigDir(), "wait", n), filepath.Join(os.TempDir(), n)}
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
