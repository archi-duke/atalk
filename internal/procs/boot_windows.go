//go:build windows

package procs

import (
	"time"

	"golang.org/x/sys/windows"
)

var getTickCount64 = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetTickCount64")

// BootTime 은 OS 가 켜진 시각 (재부팅 알아보기). 지금 - 켜진 뒤 흐른 시간이라 몇 초씩 흔들린다.
func BootTime() (time.Time, error) {
	if err := getTickCount64.Find(); err != nil {
		return time.Time{}, err
	}
	ms, _, _ := getTickCount64.Call()
	return time.Now().Add(-time.Duration(ms) * time.Millisecond), nil
}
