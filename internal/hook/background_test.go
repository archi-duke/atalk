package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestBgStartOf(t *testing.T) {
	cases := []struct {
		resp, input, id, text string
	}{
		{`{"stdout":"","backgroundTaskId":"b9kpzronw"}`, `{"command":"go test ./...","description":"측정 돌리기","run_in_background":true}`, "b9kpzronw", "측정 돌리기"},
		{`{"isAsync":true,"status":"async_launched","agentId":"aab05999"}`, `{"description":"리뷰","prompt":"x"}`, "aab05999", "리뷰"},
		{`{"stdout":"ok","stderr":""}`, `{"command":"ls"}`, "", ""},
		{`{"taskId":"bob7mo75x","timeoutMs":600000}`, `{"description":"감시"}`, "", ""}, // Monitor 는 넣지 않음
		{`"plain text"`, `{}`, "", ""},
	}
	for _, tc := range cases {
		in := Input{ToolName: "Bash", ToolInput: json.RawMessage(tc.input), ToolResponse: json.RawMessage(tc.resp)}
		id, text := bgStartOf(in)
		if id != tc.id || (tc.text != "" && text != tc.text) {
			t.Errorf("%s → %q %q", tc.resp, id, text)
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
