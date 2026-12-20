package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"time"

	"atalk/internal/client"
)

// runLoginRun 은 atalk login-run: Claude 로그인이 만료됐을 때 데몬이 새 터미널 창에서 연다 (server/login.go).
// claude auth login 을 이 창에서 실행하고(브라우저가 열림), 끝나면 데몬에 알려 멈춘 세션을 다시 열게 한다.
func runLoginRun(lc *client.Client) {
	fmt.Println("[ATalk] Claude 로그인이 만료되어 로그인 창을 엽니다.")
	fmt.Println("브라우저에서 로그인을 마치면, 로그인 만료로 멈춰 있던 세션을 데몬이 다시 열어 하던 일을 잇습니다.")
	fmt.Println()
	cmd := exec.Command("claude", "auth", "login")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	_ = lc.LoginDone(err == nil)
	if err == nil {
		fmt.Println("\n[ATalk] 로그인 완료. 이 창은 5초 뒤 닫힙니다.")
		time.Sleep(5 * time.Second)
		return
	}
	fmt.Println("\n[ATalk] 로그인하지 못했습니다:", err)
	fmt.Println("Claude 창에서 /login 으로 직접 로그인해도 됩니다. Enter 를 누르면 이 창을 닫습니다.")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}
