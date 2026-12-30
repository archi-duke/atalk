// Package version 은 ATalk 의 버전 번호를 한 곳에 둔다.
//
// 새 버전을 낼 때: Number 를 바꾼 PR 을 머지하고, 그 머지 커밋에 같은 번호의 태그(v3.0.0)를 단다.
package version

import "runtime/debug"

// Number 는 버전 번호 (태그는 앞에 v 를 붙인다).
const Number = "3.0.0"

// Commit 은 빌드한 git 커밋 (짧은 것). 커밋하지 않은 변경이 있으면 "+수정" 이 붙고, 알 수 없으면 빈 문자열.
func Commit() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return commit(bi.Settings)
}

func commit(settings []debug.BuildSetting) string {
	rev, dirty := "", false
	for _, s := range settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return ""
	}
	if len(rev) > 7 {
		rev = rev[:7]
	}
	if dirty {
		rev += "+수정"
	}
	return rev
}

// String 은 화면에 보이는 버전 — "v3.0.0 (be8624f)".
func String() string {
	if c := Commit(); c != "" {
		return "v" + Number + " (" + c + ")"
	}
	return "v" + Number
}
