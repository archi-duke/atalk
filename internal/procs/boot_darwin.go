//go:build darwin

package procs

import (
	"time"

	"golang.org/x/sys/unix"
)

// BootTime 은 OS 가 켜진 시각 (재부팅 알아보기). macOS: kern.boottime.
func BootTime() (time.Time, error) {
	tv, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(tv.Sec, int64(tv.Usec)*1000), nil
}
