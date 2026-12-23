package hook

import "testing"

func TestQuestionOf(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"정리했습니다.\n\n1번으로 고칠까요?", "1번으로 고칠까요?"},
		{"결과입니다.\r\n\r\n**어느 쪽으로** 할까요?\r\n", "어느 쪽으로 할까요?"},
		{"끝났습니다. 다른 건 없나요?\n\n더 할 일은 없습니다.", ""},
		{"설명\n\n```\nx?\n```", ""},
		{"| a | b? |", ""},
		{"> 인용?", ""},
		{"", ""},
		{"이대로 진행할까요？", "이대로 진행할까요？"},
		{"여러 줄의\n마지막 문단이\n질문인가요?", "여러 줄의 마지막 문단이 질문인가요?"},
		// 보고 끝에 붙은 질문: 보고는 빼고 질문만 (#2532)
		{"맥입니다. E2-3을 마쳤습니다.\n- 머지: PR 99\n- 배포: evald\n남은 E2: E2-4. 이어서 E2-4 설계를 시작할까요? (지시하시면 설계안부터 드리겠습니다)", "이어서 E2-4 설계를 시작할까요? (지시하시면 설계안부터 드리겠습니다)"},
		{"PR 올렸습니다.\n\n머지할까요? (머지 / 보류)", "머지할까요? (머지 / 보류)"},
		{"끝났습니다. (PR 3)", ""},
	} {
		if got := questionOf(c.in); got != c.want {
			t.Errorf("%q → %q, want %q", c.in, got, c.want)
		}
	}
	long := ""
	for range 400 {
		long += "가"
	}
	if got := []rune(questionOf(long + "?")); len(got) != 301 || got[0] != '…' {
		t.Fatalf("긴 질문은 앞을 줄임: %d", len(got))
	}
}
