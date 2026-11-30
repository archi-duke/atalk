package core

import "strings"

// DashName 은 이름의 공백을 - 로 바꾼 것. 바꿀 공백이 없으면 앞뒤만 다듬은 그대로.
func DashName(name string) string { return strings.Join(strings.Fields(name), "-") }

// CheckNameSpace 는 새 이름에 공백이 있으면 사람에게 물어보라는 오류를 돌려준다.
// 대화 입력의 "@이름" 은 공백에서 끝나므로, 공백이 있는 이름은 화면이 이름 대신 id 를 넣는다. keep 은 how 로 알린 "그대로 쓰기".
func CheckNameSpace(name string, keep bool, how string) error {
	name = strings.TrimSpace(name)
	dash := DashName(name)
	if keep || dash == name {
		return nil
	}
	return bad("name_has_space", "아직 바꾸지 않았음: 이름 %q 에 공백이 있습니다. 공백이 있는 이름은 @이름 으로 부를 수 없어 입력창에 이름 대신 ID 가 들어갑니다.\n"+
		"마음대로 정하지 말고 사용자에게 이 사실을 알리고 물어보세요: 공백을 - 로 바꿔 %q 로 할까요, %q 그대로 쓸까요? (방에서 온 요청이면 atalk ask 또는 답변으로)\n"+
		"  바꾸기: 이름을 %q 로 다시 실행\n  그대로: 같은 이름으로 %s 다시 실행", name, dash, name, dash, how)
}
