//go:build windows

package core

import "golang.org/x/sys/windows"

// ProcStart 는 프로세스가 시작된 시각: raw 는 이 OS 의 원래 값, ms 는 유닉스 밀리초. 모르면 0.
func ProcStart(pid int) (raw, ms int64) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, 0
	}
	defer windows.CloseHandle(h)
	var cr, ex, k, u windows.Filetime
	if err := windows.GetProcessTimes(h, &cr, &ex, &k, &u); err != nil {
		return 0, 0
	}
	return int64(cr.HighDateTime)<<32 | int64(cr.LowDateTime), cr.Nanoseconds() / 1e6
}
