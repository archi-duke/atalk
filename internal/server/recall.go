package server

import (
	"bufio"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"atalk/internal/core"
)

// 다시 불러오기: 방에서 나간(자리 비움 유예 초과 등) 에이전트를 그 방으로 되돌린다 (POST /rooms/{r}/recall {agent|name}).
//
//   - 다른 방에 있으면: 방별 세션을 띄워 들인다 (초대와 같음, clone.go)
//   - 방 없이 대기 중이면: 초대 (같은 PC 면 바로 입장)
//   - 꺼져 있으면: 이 방으로 돌아가게 해 두고(LastRoom) 이전 세션을 새 창에서 이어서 연다 (깨우기)
//   - 네임카드가 지워졌으면: 이 PC 의 세션 기록(Claude Code·Codex)에서 작업 폴더를 찾아 카드를 다시 만들고 이어서 연다
//
// 이 PC 의 세션만 된다 (다른 PC 의 에이전트는 그 PC 의 화면에서).

var recallName = regexp.MustCompile(`^(.+?) (퇴장|자리 비움)`)

// recallTarget 은 이름으로 그 방에서 마지막으로 말한 에이전트를 찾는다 (시스템 알림에는 id 가 없고 이름만 있음).
func (s *Server) recallTarget(room, agent, name string) (string, error) {
	if agent != "" {
		return agent, nil
	}
	if m := recallName.FindStringSubmatch(name); m != nil {
		name = m[1]
	}
	if name == "" {
		return "", &core.Error{Status: 400, Code: "missing_agent", Message: "불러올 에이전트(agent 또는 name)가 필요함"}
	}
	names, err := s.Core.Names()
	if err != nil {
		return "", err
	}
	msgs, err := s.Core.ReadMessages(room, 0, 1_000_000)
	if err != nil {
		return "", err
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if f := msgs[i].From; f != "system" && names[f] == name {
			return f, nil
		}
	}
	for id, n := range names { // 이 방에서 말한 적이 없으면 이름이 같은 카드
		if n == name {
			if _, err := s.Core.GetAgent(id); err == nil {
				return id, nil
			}
		}
	}
	return "", &core.Error{Status: 404, Code: "agent_not_found", Message: name + " 을(를) 찾을 수 없음"}
}

func (s *Server) recall(room, agent, name string) (map[string]any, error) {
	c := s.Core
	id, err := s.recallTarget(room, agent, name)
	if err != nil {
		return nil, err
	}
	v, err := c.GetAgent(id)
	if err != nil { // 네임카드가 지워짐 → 이 PC 의 세션 기록에서 되살림
		return s.recallDeleted(room, id)
	}
	if v.Room != nil && *v.Room == room && v.Status != "away" {
		return nil, &core.Error{Status: 409, Code: "already_member", Message: v.Name + " 는 이미 이 방에 있음"}
	}
	if !v.Local {
		return nil, &core.Error{Status: 409, Code: "not_here", Message: "다른 PC 의 에이전트는 그 PC 의 화면에서 불러오세요"}
	}
	switch {
	case v.Room != nil && *v.Room != room: // 다른 방에서 일하는 중 → 그 세션은 두고 방별 세션
		out, err := s.inviteOrClone("", room, id)
		if out != nil {
			out["how"] = "clone"
		}
		return out, err
	case v.Status == "waiting" && v.Pid != nil: // 떠 있고 방 없음 → 초대
		rv, err := c.Invite("", room, id)
		return map[string]any{"room": rv, "how": "invite"}, err
	}
	// 꺼져 있음(또는 자리 비움) → 이 방으로 돌아오게 해 두고 이전 세션을 이어서 연다
	if v.Room == nil {
		if err := c.SetLastRoom(id, room); err != nil {
			return nil, err
		}
	}
	out, err := s.wake(id)
	if m, ok := out.(map[string]any); ok {
		m["how"] = "resume"
		return m, err
	}
	return map[string]any{"how": "resume"}, err
}

// recallDeleted 는 지워진 네임카드를 이 PC 의 세션 기록으로 다시 만들고 그 세션을 이어서 연다.
func (s *Server) recallDeleted(room, id string) (map[string]any, error) {
	c := s.Core
	kind, sid, ok := strings.Cut(id, "_")
	if !ok {
		return nil, &core.Error{Status: 404, Code: "agent_not_found", Message: "에이전트 id 를 알 수 없음: " + id}
	}
	cwd := sessionCwd(kind, sid)
	if cwd == "" {
		return nil, &core.Error{Status: 409, Code: "no_session", Message: "네임카드가 지워졌고 이 PC 에 그 세션 기록이 없음 (다른 PC 의 에이전트였으면 그 PC 에서)"}
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return nil, &core.Error{Status: 409, Code: "no_cwd", Message: "작업 폴더가 없음: " + cwd}
	}
	names, _ := c.Names()
	name := names[id]
	in := core.RegisterInput{Kind: kind, SessionID: sid, Cwd: &cwd}
	if name != "" {
		in.Name = &name
	}
	if _, err := c.Register(in); err != nil {
		return nil, err
	}
	if err := c.SetLastRoom(id, room); err != nil {
		return nil, err
	}
	out, err := s.wake(id)
	if err != nil {
		_ = c.Unregister(id) // 열지 못했으면 다시 만든 카드는 지운다
		return nil, err
	}
	m, _ := out.(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	m["how"], m["restored"] = "resume", true
	return m, nil
}

// sessionCwd 는 이 PC 의 세션 기록에서 그 세션의 작업 폴더를 찾는다 (Claude Code: ~/.claude/projects/*/<id>.jsonl,
// Codex: ~/.codex/sessions/**/rollout-*<id>.jsonl). 없으면 "".
func sessionCwd(kind, sid string) string {
	home, err := os.UserHomeDir()
	if err != nil || strings.ContainsAny(sid, `/\.`) {
		return ""
	}
	switch kind {
	case "claude-code":
		dir := os.Getenv("CLAUDE_CONFIG_DIR")
		if dir == "" {
			dir = filepath.Join(home, ".claude")
		}
		// claude --resume 은 작업 폴더로 정해지는 프로젝트 폴더에서 세션을 찾으므로, 기록된 폴더 중 그 프로젝트 폴더 이름이 되는(그리고 있는) 것을 고른다
		files, _ := filepath.Glob(filepath.Join(dir, "projects", "*", sid+".jsonl"))
		for _, f := range files {
			proj := filepath.Base(filepath.Dir(f))
			cwds := sessionCwds(f)
			for i := len(cwds) - 1; i >= 0; i-- {
				if strings.EqualFold(claudeProjectName(cwds[i]), proj) && isDir(cwds[i]) {
					return cwds[i]
				}
			}
		}
	case "codex":
		dir := os.Getenv("CODEX_HOME")
		if dir == "" {
			dir = filepath.Join(home, ".codex")
		}
		found := ""
		_ = filepath.WalkDir(filepath.Join(dir, "sessions"), func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), sid+".jsonl") {
				if cwds := sessionCwds(p); len(cwds) > 0 {
					found = cwds[len(cwds)-1]
				}
				return fs.SkipAll
			}
			return nil
		})
		return found
	}
	return ""
}

// claudeProjectName 은 Claude Code 가 작업 폴더로 만드는 프로젝트 폴더 이름 (글자·숫자 말고는 -).
func claudeProjectName(cwd string) string {
	b := []rune(cwd)
	for i, r := range b {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			b[i] = '-'
		}
	}
	return string(b)
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// sessionCwds 는 세션 기록(JSONL)에 나온 "cwd" 를 나온 순서대로 (중복 제외, 마지막에 나온 자리로). Claude Code 는 줄마다, Codex 는 session_meta.payload.cwd.
func sessionCwds(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	add := func(c string) {
		if c == "" {
			return
		}
		if i := slices.Index(out, c); i >= 0 {
			out = slices.Delete(out, i, i+1)
		}
		out = append(out, c)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if !strings.Contains(string(line), `"cwd"`) {
			continue
		}
		var e struct {
			Cwd     string `json:"cwd"`
			Payload struct {
				Cwd string `json:"cwd"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &e) == nil {
			add(e.Cwd)
			add(e.Payload.Cwd)
		}
	}
	return out
}
