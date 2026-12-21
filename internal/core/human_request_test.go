package core

import "testing"

func TestHumanRequest(t *testing.T) {
	yes := []string{
		"GoJIRA 쪽 일은 끝났습니다. 다만 PR #148은 아직 머지 전입니다.\n머지와 재생성은 GoJIRA가 그쪽 사람 확인을 받고 하기로 했습니다. GoJIRA 세션에 \"PR 148 머지하고 재생성해\"라고 해 주시면 됩니다.\n그동안 저는 compose를 준비하겠습니다.",
		"PR #179 올렸습니다.\n\n머지·반영은 말씀 주시면 하겠습니다 (맥도 데몬 재시작 필요).",
		"맥에서 직접 비밀번호를 입력해 주세요.",
		"둘 중 어느 쪽으로 갈까요?",
		"결정 부탁드립니다.",
		"진행하려면 \"머지하고 반영해\" 라고 해 주세요.",
	}
	no := []string{
		"#177·#178 머지했고 이 PC 에 반영했습니다.\n- go vet 통과",
		"사용자가 \"머지해 주세요\"라고 하셔서 머지했습니다.",
		"요청하신 대로 바꿨습니다.",
		"```\necho 해 주세요\n```\n끝났습니다.",
		"> 확인해 주세요\n인용만 했습니다.",
		"눌러 보시고 안 되면 알려 주세요.",
		"화면이 그대로면 새로고침해 주세요.",
		"턴이 질문으로 끝나면(\"~할까요?\", \"~주세요\") 카드를 만듭니다.",
	}
	for _, s := range yes {
		if HumanRequest(s) == "" {
			t.Errorf("부탁으로 봐야 함: %q", s)
		}
	}
	for _, s := range no {
		if q := HumanRequest(s); q != "" {
			t.Errorf("부탁 아님: %q → %q", s, q)
		}
	}
	if q := HumanRequest(yes[0]); q != `GoJIRA 세션에 "PR 148 머지하고 재생성해"라고 해 주시면 됩니다.` {
		t.Errorf("뽑은 문장: %q", q)
	}
}
