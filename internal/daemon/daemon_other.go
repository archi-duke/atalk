//go:build !windows

package daemon

import (
	"os"
	"os/exec"
	"syscall"
)

// HideCmd 는 cmd 를 창·콘솔 없이 실행하게 한다 (도우미 프로세스용).
func HideCmd(cmd *exec.Cmd) { detach(cmd, false) }

func detach(cmd *exec.Cmd, _ bool) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func lockFile(f *os.File) error   { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }
func unlockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
