//go:build darwin

package core

import "golang.org/x/sys/unix"

// ProcStart 는 프로세스가 시작된 시각: raw 는 이 OS 의 원래 값, ms 는 유닉스 밀리초. 모르면 0.
func ProcStart(pid int) (raw, ms int64) {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(k.Proc.P_pid) != pid {
		return 0, 0
	}
	t := k.Proc.P_starttime
	ms = int64(t.Sec)*1000 + int64(t.Usec)/1000
	return ms, ms
}
