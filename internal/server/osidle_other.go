//go:build !windows && !darwin

package server

import "time"

// osIdle: 이 운영체제에서는 PC 전체의 입력 시각을 모른다 (화면 안의 입력으로만 센다).
func osIdle() (time.Duration, bool) { return 0, false }
