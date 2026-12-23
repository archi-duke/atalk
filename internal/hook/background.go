package hook

import (
	"encoding/json"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"atalk/internal/client"
)

// 백그라운드 작업 표시: 턴을 끝내고 결과를 기다리는 동안에도 화면에 "⏳ 백그라운드" 로 보이게 한다.
// 시작: PostToolUse 의 도구 결과에 백그라운드 작업 번호가 있으면 (Bash run_in_background → backgroundTaskId,
// 백그라운드 에이전트 → status "async_launched" + agentId). Monitor 는 계속 지켜보는 감시라 넣지 않는다.
// 끝: Claude Code 가 transcript 에 남기는 완료 알림 (<task-notification> 의 <task-id> 와 <status>) 을 응답 끝에서 찾는다.
// 서브에이전트가 건 작업은 넣지 않는다: 본 세션은 그 서브에이전트(백그라운드 에이전트로 따로 잡힘)를 기다리는 것이고,
// 서브에이전트가 끝나면 Claude Code 가 그 작업을 완료 알림 없이 끝내(출력 끝에 [killed]) 카드에 계속 남았다.
// 완료 알림 없이 끝난 작업은 출력 파일 끝의 [killed] 로도 알아본다.

// bgStartOf 는 도구 결과에서 백그라운드 작업 번호와 화면에 보일 한 줄을 찾는다.
func bgStartOf(in Input) (id, text, output string) {
	if len(in.ToolResponse) == 0 || in.AgentID != "" {
		return "", "", ""
	}
	var r struct {
		BackgroundTaskID     string `json:"backgroundTaskId"`
		BackgroundOutputPath string `json:"backgroundOutputPath"`
		Status               string `json:"status"`
		AgentID              string `json:"agentId"`
	}
	if json.Unmarshal(in.ToolResponse, &r) != nil {
		return "", "", ""
	}
	switch {
	case r.BackgroundTaskID != "":
		id, output = r.BackgroundTaskID, r.BackgroundOutputPath
	case r.Status == "async_launched" && r.AgentID != "":
		id = r.AgentID
	default:
		return "", "", ""
	}
	var ti struct {
		Description string `json:"description"`
	}
	_ = json.Unmarshal(in.ToolInput, &ti)
	if text = strings.TrimSpace(ti.Description); text == "" {
		text = toolDoing(in)
	}
	return id, text, output
}

// bgStoppedOf: TaskStop(예전 이름 KillShell)으로 직접 끈 백그라운드 작업 번호. 이렇게 끄면 완료 알림(<task-notification>)이
// 남지 않아, 여기서 지우지 않으면 끝난 작업이 "⏳ 백그라운드" 로 계속 남는다.
func bgStoppedOf(in Input) string {
	if (in.ToolName != "TaskStop" && in.ToolName != "KillShell") || len(in.ToolResponse) == 0 {
		return ""
	}
	var r struct {
		TaskID  string `json:"task_id"`
		ShellID string `json:"shell_id"`
	}
	if json.Unmarshal(in.ToolResponse, &r) != nil {
		return ""
	}
	if r.TaskID != "" {
		return r.TaskID
	}
	return r.ShellID
}

// bgNoteRe: 완료 알림 하나 (작업 번호 … 상태). 상태가 없는 알림(Monitor 이벤트 등)은 끝난 것이 아니다.
var bgNoteRe = regexp.MustCompile(`<task-id>([A-Za-z0-9_-]+)</task-id>(?:\\n|\s)*(?:<tool-use-id>[^<]*</tool-use-id>(?:\\n|\s)*)?(?:<output-file>[^<]*</output-file>(?:\\n|\s)*)?<status>([a-z_]+)</status>`)

// bgTail: transcript 끝에서 읽는 양. 완료 알림은 그 작업을 기다리던 턴 가까이에 남는다.
const bgTail = 4 << 20

// bgFinished 는 transcript 끝부분에서 끝났다고 알린 백그라운드 작업 번호들.
func bgFinished(path string) []string {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > bgTail {
		_, _ = f.Seek(st.Size()-bgTail, io.SeekStart)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil
	}
	var out []string
	for _, m := range bgNoteRe.FindAllSubmatch(b, -1) {
		if string(m[2]) == "running" {
			continue
		}
		if id := string(m[1]); !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// bgCheckDone: 응답 끝에서, 걸어 둔 백그라운드 작업이 있으면 끝난 것을 지운다.
func bgCheckDone(c *client.Client, id string, in Input) {
	a, err := c.Agent(id)
	if err != nil || len(a.Background) == 0 {
		return
	}
	done := bgFinished(in.TranscriptPath)
	var hit []string
	for _, t := range a.Background {
		if slices.Contains(done, t.ID) || bgKilled(t.Output) {
			hit = append(hit, t.ID)
		}
	}
	if len(hit) > 0 {
		_ = c.BgDone(id, hit, false)
	}
}

// bgKilledMark: Claude Code 가 강제로 끝낸 작업의 출력 끝 (서브에이전트가 끝날 때 등, 완료 알림이 남지 않음).
const bgKilledMark = "[killed]"

// bgKilled: 출력 파일이 [killed] 로 끝나면 강제로 끝난 작업이다. 파일이 없거나 읽지 못하면 모른다(false).
func bgKilled(path string) bool {
	if path == "" {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	const tail = 256
	if st, err := f.Stat(); err == nil && st.Size() > tail {
		_, _ = f.Seek(st.Size()-tail, io.SeekStart)
	}
	b, err := io.ReadAll(f)
	return err == nil && strings.HasSuffix(strings.TrimSpace(string(b)), bgKilledMark)
}
