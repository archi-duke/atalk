package hook

import (
	"atalk/internal/client"
	"atalk/internal/daemon"
)

// 로그인 만료 문구 (대화방의 "🔑 로그인 필요" — 질문 카드처럼 위에 고정되고, 방 목록·탭 제목에도 보인다)
const (
	loginOpened  = "🔑 Claude 로그인이 만료됐습니다. 이 에이전트의 PC 에 로그인 창을 띄웠습니다 — 브라우저에서 로그인을 마치면 데몬이 이 세션을 다시 열어 하던 일을 잇습니다."
	loginAlready = "🔑 Claude 로그인이 만료됐습니다. 이 에이전트의 PC 에 이미 로그인 창이 떠 있습니다 — 그 창의 브라우저에서 로그인을 마치면 데몬이 이 세션을 다시 열어 하던 일을 잇습니다."
	loginManual  = "🔑 Claude 로그인이 만료됐습니다. 이 에이전트의 PC 에서 claude auth login (또는 Claude 창에서 /login) 으로 로그인하세요 — 로그인 창을 띄우지 못했습니다."
)

// stopFailure: 턴이 API 오류로 끝남 (Stop 훅 대신 불림). Stop 이 불리지 않으므로 작업 중 표시를 여기서 푼다.
// 로그인 만료면 대화방에 알리고, 이 PC 의 데몬에 로그인 창을 부탁한다 (데몬이 한 번만 띄움 — server/login.go).
// 원격 연결 세션도 로그인 창은 이 PC 에서 열어야 하므로 이 PC 의 데몬(client.New(""))에 부탁한다.
func stopFailure(c *client.Client, id string, in Input) {
	_ = c.Activity(id, false)
	if in.Error != "authentication_failed" {
		return
	}
	text := loginManual
	local := client.New("")
	if daemon.Ensure(local) == nil {
		if opened, err := local.OpenLogin(); err == nil {
			text = map[bool]string{true: loginOpened, false: loginAlready}[opened]
		}
	}
	_ = c.NeedInput(id, text)
}
