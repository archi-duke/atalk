package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBgStartOf(t *testing.T) {
	cases := []struct {
		resp, input, sub, id, text, out string
	}{
		{`{"stdout":"","backgroundTaskId":"b9kpzronw","backgroundOutputPath":"C:\\t\\b9kpzronw.output"}`, `{"command":"go test ./...","description":"측정 돌리기","run_in_background":true}`, "", "b9kpzronw", "측정 돌리기", `C:\t\b9kpzronw.output`},
		{`{"isAsync":true,"status":"async_launched","agentId":"aab05999"}`, `{"description":"리뷰","prompt":"x"}`, "", "aab05999", "리뷰", ""},
		{`{"stdout":"ok","stderr":""}`, `{"command":"ls"}`, "", "", "", ""},
		{`{"taskId":"bob7mo75x","timeoutMs":600000}`, `{"description":"감시"}`, "", "", "", ""}, // Monitor 는 넣지 않음
		{`"plain text"`, `{}`, "", "", "", ""},
		// 서브에이전트가 건 작업 (2분 넘어 자동으로 백그라운드가 된 명령 포함) 은 넣지 않음
		{`{"stdout":"","backgroundTaskId":"bclgmn16x","timedOutAfterMs":120000}`, `{"command":"git status"}`, "a3c6481b18a4b8ad4", "", "", ""},
	}
	for _, tc := range cases {
		in := Input{ToolName: "Bash", ToolInput: json.RawMessage(tc.input), ToolResponse: json.RawMessage(tc.resp), AgentID: tc.sub}
		id, text, out := bgStartOf(in)
		if id != tc.id || (tc.text != "" && text != tc.text) || out != tc.out {
			t.Errorf("%s → %q %q %q", tc.resp, id, text, out)
		}
	}
}

func TestBgStoppedOf(t *testing.T) {
	cases := []struct {
		tool, resp, id string
	}{
		{"TaskStop", `{"message":"Successfully stopped task: btgb4h660 (npx vite)","task_id":"btgb4h660","task_type":"local_bash","command":"npx vite"}`, "btgb4h660"},
		{"KillShell", `{"message":"Successfully killed shell: bash_1","shell_id":"bash_1"}`, "bash_1"},
		{"Bash", `{"task_id":"x"}`, ""},
		{"TaskStop", `"Error: no task"`, ""},
	}
	for _, tc := range cases {
		if id := bgStoppedOf(Input{ToolName: tc.tool, ToolResponse: json.RawMessage(tc.resp)}); id != tc.id {
			t.Errorf("%s %s → %q", tc.tool, tc.resp, id)
		}
	}
}

func TestBgFinished(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	lines := `{"type":"queue-operation","content":"<task-notification>\n<task-id>b9kpzronw</task-id>\n<tool-use-id>toolu_1</tool-use-id>\n<output-file>C:\\x\\b9kpzronw.output</output-file>\n<status>completed</status>\n<summary>done</summary>\n</task-notification>"}
{"type":"user","message":{"content":"<task-notification>\n<task-id>aab05999</task-id>\n<tool-use-id>toolu_2</tool-use-id>\n<output-file>C:\\x\\a.output</output-file>\n<status>failed</status>\n</task-notification>"}}
{"type":"user","message":{"content":"<task-notification>\n<task-id>bob7mo75x</task-id>\n<summary>Monitor event: x</summary>\n<event>y</event>\n</task-notification>"}}
`
	if err := os.WriteFile(p, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	got := bgFinished(p)
	if !slices.Equal(got, []string{"b9kpzronw", "aab05999"}) {
		t.Fatalf("%v", got)
	}
}

func TestBgKilled(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	long := strings.Repeat("FAIL 줄\n", 200)
	if !bgKilled(write("k.output", long+"89/105\n## gatedom\n\n[killed]\n")) {
		t.Error("[killed] 로 끝난 출력")
	}
	if bgKilled(write("r.output", "running...\n[killed] 라는 글자가 중간에\n계속")) {
		t.Error("아직 도는 출력")
	}
	if bgKilled(filepath.Join(dir, "none.output")) || bgKilled("") {
		t.Error("없는 파일은 모름")
	}
}
