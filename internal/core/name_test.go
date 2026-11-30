package core

import (
	"strings"
	"testing"
)

func TestCheckNameSpace(t *testing.T) {
	for _, n := range []string{"", "오픈1", "오픈-1", " 오픈1 "} {
		if err := CheckNameSpace(n, false, "--keep-space 를 붙여"); err != nil {
			t.Errorf("%q: %v", n, err)
		}
	}
	for _, n := range []string{"오픈 1", "오픈\t1", "오픈  1", "오픈　1", "오픈\u00a01"} {
		err := CheckNameSpace(n, false, "--keep-space 를 붙여")
		if err == nil || !strings.Contains(err.Error(), "오픈-1") || !strings.Contains(err.Error(), "--keep-space") {
			t.Errorf("%q: %v", n, err)
		}
		if err := CheckNameSpace(n, true, ""); err != nil {
			t.Errorf("%q keep: %v", n, err)
		}
	}
	if got, _ := SplitMentions("@" + DashName("내 오픈 1") + " 안녕"); len(got) != 1 || got[0] != "내-오픈-1" {
		t.Error(got)
	}
}
