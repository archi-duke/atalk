package server

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procGetLastInputInfo = windows.NewLazySystemDLL("user32.dll").NewProc("GetLastInputInfo")
	procGetTickCount     = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetTickCount")
)

// osIdle 은 이 PC(데몬이 도는 로그인 세션)에 마지막으로 키보드·마우스 입력이 있은 뒤 지난 시간.
func osIdle() (time.Duration, bool) {
	var li struct{ size, time uint32 }
	li.size = uint32(unsafe.Sizeof(li))
	if r, _, _ := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&li))); r == 0 {
		return 0, false
	}
	now, _, _ := procGetTickCount.Call()
	return time.Duration(uint32(now)-li.time) * time.Millisecond, true // 49일마다 한 바퀴 돌아도 uint32 뺄셈은 맞다
}
