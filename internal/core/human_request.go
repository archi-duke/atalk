package core

import (
	"regexp"
	"strings"
)

// 사람에게 할 일을 부탁하는 글 찾기: 에이전트가 물음표 없이 "…라고 해 주시면 됩니다", "머지는 말씀 주시면 하겠습니다" 처럼
// 사람의 행동·결정을 기다리면, 질문 카드(🙋)를 올려 사람이 놓치지 않게 한다 (데몬: 사람에게 보낸 메시지, 훅: 턴 끝 글).

// humanReqRe: 읽는 사람에게 하는 부탁·결정 요청 (존댓말). "주시면 됩니다/하겠습니다", "해 주세요", "부탁드립니다", "말씀 주시면" 등.
var humanReqRe = regexp.MustCompile(`주시면\s*(됩니다|돼요|되겠습니다|하겠습니다|진행하겠습니다|바로|이어서|반영하겠습니다|머지하겠습니다)|` +
	`주세요|주십시오|주시겠어요|주실래요|주시겠습니까|부탁드립니다|부탁합니다|말씀\s*주시면|알려\s*주시면|정해\s*주시면|` +
	`(확인|결정|승인|허락|선택|답변|회신)(이|을|를)?\s*(부탁|기다리겠습니다|기다립니다)`)

// humanReqSkip: 남의 말을 옮기거나 이미 끝난 일 ("…해 주세요" 라고 했습니다, 요청하신 대로) 은 부탁이 아니다.
var humanReqSkip = regexp.MustCompile(`(라고|하고)\s*(했|하셨|하셔서|해서|요청|말씀)|요청하신\s*대로|말씀하신\s*대로`)

// quoted: 따옴표 안은 예로 든 말이라 보지 않는다 (밖의 "…라고 해 주시면" 은 그대로 남음).
var quoted = regexp.MustCompile("\"[^\"\n]*\"|“[^”\n]*”|'[^'\n]*'|「[^」\n]*」")

// condBefore: 부탁 앞에 조건이 붙으면 ("안 되면 알려 주세요", "그대로면 새로고침해 주세요", "필요하실 때 말씀 주세요") 지금 할 일이 아니다. "하려면 …" 은 할 일로 본다.
var condBefore = regexp.MustCompile(`([^려]면,?|때(는|에는|에)?,?|경우(에는|에)?,?)\s`)

// askMark: 문장 끝의 물음표 ("v1.2?x" 같은 글 안의 물음표는 아님)
var askMark = regexp.MustCompile(`[?？](\s|$)`)

var sentenceEnd = regexp.MustCompile(`[.!?。？]\s+|\n+`)

// HumanRequest 는 글에서 사람에게 부탁하는 문장(첫 번째)을 돌려준다. 없으면 "". 코드 블록·인용·표 안은 보지 않는다.
// 물음표로 끝나는 문장이 든 마지막 문단(질문)도 부탁으로 본다 ("바꿀까요? 바꾼다면 어느 방인지 말씀 주세요.").
func HumanRequest(text string) string {
	t := strings.ReplaceAll(text, "\r\n", "\n")
	var b strings.Builder
	inCode := false
	for _, l := range strings.Split(t, "\n") {
		s := strings.TrimSpace(l)
		if strings.HasPrefix(s, "```") {
			inCode = !inCode
			continue
		}
		if inCode || strings.HasPrefix(s, ">") || strings.HasPrefix(s, "|") {
			continue
		}
		b.WriteString(l + "\n")
	}
	t = strings.NewReplacer("**", "", "__", "", "`", "").Replace(b.String())
	for _, s := range splitSentences(t) {
		u := quoted.ReplaceAllString(s, "")
		loc := humanReqRe.FindStringIndex(u)
		if loc == nil || humanReqSkip.MatchString(u) || condBefore.MatchString(u[:loc[0]]) {
			continue
		}
		return clipQ(s)
	}
	ps := regexp.MustCompile(`\n\s*\n`).Split(strings.TrimSpace(t), -1)
	if p := strings.TrimSpace(ps[len(ps)-1]); askMark.MatchString(p) {
		return clipQ(p)
	}
	return ""
}

func splitSentences(t string) []string {
	var out []string
	idx := sentenceEnd.FindAllStringIndex(t, -1)
	start := 0
	for _, m := range idx {
		if s := strings.TrimSpace(t[start : m[0]+1]); s != "" {
			out = append(out, strings.TrimSpace(strings.TrimRight(s, "\n")))
		}
		start = m[1]
	}
	if s := strings.TrimSpace(t[start:]); s != "" {
		out = append(out, s)
	}
	return out
}

func clipQ(s string) string {
	s = strings.Join(strings.Fields(strings.TrimLeft(s, "-*• ")), " ")
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}

// askMax: 카드에 올릴 질문의 최대 글자 수.
const askMax = 300

var listLine = regexp.MustCompile(`^([-*•·]|\d+[.)])\s`)
var punctEnd = regexp.MustCompile(`[.!?。？]+\s+`)

var paraSplit = regexp.MustCompile(`\n\s*\n`)

// TrailingQuestion 은 글의 마지막 문단이 물음표로 끝나면(질문하며 턴을 끝냄) 그 질문을, 아니면 "" 를 돌려준다.
// 문단 전체가 아니라 물음표가 있는 마지막 문장부터 끝까지만 (보고 끝에 붙은 질문이면 보고는 빼고). 코드 블록·표·인용으로 끝나면 "".
func TrailingQuestion(text string) string {
	t := strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if t == "" || strings.HasSuffix(t, "```") {
		return ""
	}
	ps := paraSplit.Split(t, -1)
	p := strings.TrimSpace(ps[len(ps)-1])
	if strings.HasPrefix(p, "|") || strings.HasPrefix(p, ">") {
		return ""
	}
	p = strings.TrimSpace(strings.NewReplacer("**", "", "__", "", "`", "").Replace(p))
	if !strings.HasSuffix(p, "?") && !strings.HasSuffix(p, "？") && !strings.HasSuffix(p, ")") && !strings.HasSuffix(p, "）") {
		return ""
	}
	// 줄바꿈은 문장 안의 줄바꿈으로 보고 잇는다 (목록 줄은 줄바꿈 그대로 → 아래에서 마지막 줄만 남김)
	var pb strings.Builder
	for i, l := range strings.Split(p, "\n") {
		l = strings.TrimSpace(l)
		if i > 0 {
			if listLine.MatchString(l) {
				pb.WriteString("\n")
			} else {
				pb.WriteString(" ")
			}
		}
		pb.WriteString(l)
	}
	p = pb.String()
	var ss []string
	start := 0
	for _, m := range punctEnd.FindAllStringIndex(p, -1) {
		ss = append(ss, strings.TrimSpace(p[start:m[1]]))
		start = m[1]
	}
	if s := strings.TrimSpace(p[start:]); s != "" {
		ss = append(ss, s)
	}
	at := -1
	for i, x := range ss {
		if strings.ContainsAny(x, "?？") {
			at = i
		}
	}
	// 마지막 문장이 질문이거나, 질문 뒤에 선택지 괄호만 붙은 경우
	if at < 0 || (at < len(ss)-1 && !(at == len(ss)-2 && strings.HasPrefix(ss[len(ss)-1], "("))) {
		return ""
	}
	q := strings.Join(ss[at:], " ")
	// 문장 하나가 목록 줄을 이어 붙인 덩어리면 마지막 줄부터
	if i := strings.LastIndex(q[:strings.LastIndexAny(q, "?？")], "\n"); i >= 0 {
		q = q[i+1:]
	}
	q = strings.Join(strings.Fields(strings.TrimLeft(q, "-*• ")), " ")
	if r := []rune(q); len(r) > askMax {
		q = "…" + string(r[len(r)-askMax:])
	}
	return q
}

// AutoQuestion 은 글 모양만으로 본 질문 카드 글: 끝 질문, 없으면 사람에게 하는 부탁 문장. LLM 판정을 못 할 때 쓴다.
func AutoQuestion(text string) string {
	if q := TrailingQuestion(text); q != "" {
		return q
	}
	return HumanRequest(text)
}

// askHint: 묻거나 부탁하거나 나중에 묻겠다는 말꼴 — LLM 판정에 넘길 후보 (판정은 LLM 이 한다).
var askHint = regexp.MustCompile(`[?？]|주세요|주십시오|주시면|주시겠|주실래|부탁|여쭙|여쭈|말씀|까요|할지|기다리겠습니다|기다립니다|확인\s*필요`)

// AskCandidate 는 질문 카드 후보인지 (아니면 LLM 을 부르지 않는다). 코드 블록·인용 안의 말은 보지 않는다.
func AskCandidate(text string) bool {
	if AutoQuestion(text) != "" {
		return true
	}
	var b strings.Builder
	inCode := false
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		s := strings.TrimSpace(l)
		if strings.HasPrefix(s, "```") {
			inCode = !inCode
			continue
		}
		if !inCode && !strings.HasPrefix(s, ">") {
			b.WriteString(l + "\n")
		}
	}
	return askHint.MatchString(b.String())
}
