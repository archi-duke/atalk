//go:build darwin

package daemon

import (
	"strings"
	"testing"
)

func TestPlistBody(t *testing.T) {
	b := plistBody("/Users/a b/atalk", "/opt/homebrew/bin:/usr/bin")
	for _, want := range []string{"<string>/Users/a b/atalk</string><string>daemon</string><string>start</string>", "<key>RunAtLoad</key><true/>", "/opt/homebrew/bin:/usr/bin", "com.atalk.daemon"} {
		if !strings.Contains(b, want) {
			t.Errorf("없음: %s", want)
		}
	}
}
