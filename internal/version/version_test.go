package version

import (
	"regexp"
	"runtime/debug"
	"strings"
	"testing"
)

func TestVersion(t *testing.T) {
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(Number) {
		t.Fatalf("번호 형식: %q", Number)
	}
	if !strings.HasPrefix(String(), "v"+Number) {
		t.Fatalf("표시: %q", String())
	}
	rev := debug.BuildSetting{Key: "vcs.revision", Value: "be8624f3452ec3cceb623c2d0c1b64fbdde292fa"}
	for want, in := range map[string][]debug.BuildSetting{
		"":           nil,
		"be8624f":    {rev, {Key: "vcs.modified", Value: "false"}},
		"be8624f+수정": {rev, {Key: "vcs.modified", Value: "true"}},
	} {
		if got := commit(in); got != want {
			t.Errorf("commit = %q, 기대 %q", got, want)
		}
	}
}
