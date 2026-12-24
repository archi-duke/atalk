//go:build !windows && !darwin

package procs

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

// BootTime 은 OS 가 켜진 시각 (재부팅 알아보기). Linux: /proc/stat 의 btime.
func BootTime() (time.Time, error) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, err
	}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) == 2 && f[0] == "btime" {
			n, err := strconv.ParseInt(f[1], 10, 64)
			if err != nil {
				return time.Time{}, err
			}
			return time.Unix(n, 0), nil
		}
	}
	return time.Time{}, errors.New("부팅 시각을 모름")
}
