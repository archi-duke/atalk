package core

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Error 는 HTTP 상태 코드와 오류 코드를 가진 도메인 오류.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func bad(code, msg string, a ...any) *Error       { return &Error{400, code, fmt.Sprintf(msg, a...)} }
func forbidden(code, msg string, a ...any) *Error { return &Error{403, code, fmt.Sprintf(msg, a...)} }
func notFound(code, msg string, a ...any) *Error  { return &Error{404, code, fmt.Sprintf(msg, a...)} }
func conflict(code, msg string, a ...any) *Error  { return &Error{409, code, fmt.Sprintf(msg, a...)} }

// ioFailure 는 파일 쓰기 실패를 공개 메서드 경계까지 전달하기 위한 panic 값.
type ioFailure struct{ err error }

func must(err error) {
	if err != nil {
		panic(ioFailure{err})
	}
}

type Options struct {
	Root      string
	MachineID string        // 이 PC 의 ID (paths.MachineID). 없으면 실행할 때마다 새로 만든다 (테스트용)
	AwayGrace time.Duration // away 가 이 시간을 넘으면 강제 퇴장 (기본 30분)
	IsAlive   func(pid int) bool
	Now       func() time.Time
}

// Atalk 은 데몬 안에서 단독으로 상태를 바꾼다. 상태는 메모리에 있고 바뀐 것은 Store(SQLite)에 저장한다.
// 모든 공개 메서드는 mu 로 직렬화되고, 메서드 하나가 트랜잭션 하나다.
type Atalk struct {
	Root      string
	AwayGrace time.Duration
	isAlive   func(int) bool
	procMark  func(int) string
	machineID string
	busy      map[string]time.Time       // 일하는 중인 에이전트 → 마지막 신호 시각 (메모리에만)
	busyFrom  map[string]time.Time       // 이번 작업을 시작한 시각 (화면의 "작업 중 0:42")
	doing     map[string]string          // 지금 하는 일 한 줄 ("Bash: go test ./..."), 훅이 도구를 쓰기 직전에 알림
	spawns    map[string]pendingSpawn    // atalk spawn 표식 → 띄운 에이전트·방·이름 (메모리에만, 10분)
	bg        map[string][]BgTask        // 백그라운드로 걸어 둔 작업 (background.go, background.json 에도)
	needInput map[string]string          // 사람의 확인을 기다리는 에이전트 → 내용 (메모리에만)
	approvals map[string]bool            // 웹에서 [허용]/[거부]로 답할 수 있는 허가 요청이 있는 에이전트 (헤드리스, 메모리에만)
	askSeq    map[string][2]any          // 에이전트 → 마지막 확인 카드의 방·번호 (답을 카드에 남길 때)
	onCardReply func(agent, answer string) // 사람이 확인 카드에 답장함 → 기다리는 선택 질문 창에 그 답을 (server, OnCardReply)
	askChoice map[string]bool            // 선택지가 있는 질문 (답 버튼·카드에 답장·CLI 입력으로만 닫힘, answersAsk)
	asking    map[string]bool            // atalk ask 로 질문하고 답을 기다리는 에이전트 (일을 이어 가도 확인 필요 표시를 풀지 않음)
	hold      map[string]bool            // 시스템 확인 창 알림: 일을 이어 가도 풀지 않고, 창이 닫혀 데몬이 풀 때까지 둔다 (server/os_prompts.go)
	listenAt  map[string]time.Time       // 메시지 대기 훅(Claude wait)이 마지막으로 확인한 시각 (메모리에만)
	idleAt    map[string]time.Time       // 일을 마친 시각 — 끝난 직후 대기 훅이 다시 걸리기 전까지는 알림 꺼짐으로 보지 않는다
	busyAcked map[string]map[string]bool // 작업 중 자동 수신 확인을 이미 보낸 상대 (에이전트 → 보낸 이). 작업이 끝나면 비움
	halt      map[string]time.Time       // 긴급 중지를 건 에이전트 → 건 시각 (halt.go). 작업이 끝나면 비움
	now       func() time.Time

	mu          sync.Mutex
	agents      map[string]*AgentCard
	memberships map[string]*Membership
	rooms       map[string]*Room
	lastSeq     map[string]int
	cursors     map[string]map[string]int
	pastNames   map[string]string // 지운 카드의 이름 (지난 대화에서 이름을 보여 주기 위해)
	trashSwept  time.Time         // 휴지통을 마지막으로 정리한 시각 (한 시간에 한 번)
	cfg         Config            // 설정 (DB meta.config 의 사본)

	// 원격 에이전트 (다른 PC). remote.go
	remoteTokens map[string]RemoteToken // 토큰 해시 → 에이전트 (DB meta.remote_tokens 의 사본)
	remoteSeen   map[string]time.Time   // 원격 에이전트의 마지막 요청 시각 (메모리에만 = 하트비트)
	remoteActive map[string]int         // 지금 열려 있는 요청 수 (wait 롱폴링·SSE). 열려 있으면 살아 있음
	lobby        map[string]*LobbyEntry // 대기실 (코드 없이 들어와 초대를 기다리는 원격 에이전트, 메모리에만). lobby.go
	started      time.Time              // 데몬 시작 시각 (재시작 직후 원격 에이전트를 바로 끊긴 것으로 보지 않기 위해)
	events       map[string][]string    // 에이전트별 최근 처리한 훅 기록 id (echo_queue.go, 메모리에만)

	st      *sqliteStore // 저장 계층 (<root>/atalk.db)
	inGuard bool
	pending []Event // 트랜잭션이 확정된 뒤에 내보낼 이벤트

	subMu sync.Mutex
	subs  map[chan Event]struct{}
}

func New(opts Options) (*Atalk, error) {
	root, err := filepath.Abs(opts.Root)
	if err != nil {
		return nil, err
	}
	c := &Atalk{
		Root: root, AwayGrace: opts.AwayGrace, isAlive: opts.IsAlive, now: opts.Now, machineID: opts.MachineID,
		agents: map[string]*AgentCard{}, memberships: map[string]*Membership{}, rooms: map[string]*Room{},
		lastSeq: map[string]int{}, cursors: map[string]map[string]int{}, subs: map[chan Event]struct{}{},
	}
	if c.AwayGrace == 0 {
		c.AwayGrace = 30 * time.Minute
	}
	if c.machineID == "" {
		c.machineID = newID()
	}
	if c.isAlive == nil {
		c.isAlive, c.procMark = DefaultIsAlive, ProcMark
	} else {
		c.procMark = func(int) string { return "" }
	}
	if c.now == nil {
		c.now = time.Now
	}
	c.started = c.now()
	c.remoteSeen, c.remoteActive, c.lobby = map[string]time.Time{}, map[string]int{}, map[string]*LobbyEntry{}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	st, err := openSQLite(filepath.Join(root, "atalk.db"))
	if err != nil {
		return nil, err
	}
	c.st = st
	// 예전 파일 형식 데이터가 있으면 한 번 가져온다
	if hasLegacyFiles(root) {
		err = c.guard(func() error {
			snap, err := c.st.Load()
			if err != nil || snap.imported {
				return err
			}
			importLegacy(root, c.st, c.ts())
			return nil
		})
		if err != nil {
			st.Close()
			return nil, fmt.Errorf("예전 파일 데이터를 가져오지 못함: %w", err)
		}
		moveLegacy(root, c.now())
	}
	if err = c.guard(func() error { c.load(); c.backfillHosts(); c.loadBg(); return nil }); err != nil {
		st.Close()
		return nil, err
	}
	return c, nil
}

// Close 는 DB 를 닫는다.
func (c *Atalk) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.st.Close()
}

// guard 는 잠금을 잡고 fn 을 트랜잭션 하나로 실행한다.
// 성공하면 확정하고 이벤트를 내보낸다. 오류나 저장 실패(panic)면 되돌리고, 메모리 상태도 DB 에서 다시 읽는다.
func (c *Atalk) guard(fn func() error) (err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.inGuard, c.pending = true, nil
	defer func() {
		c.inGuard = false
		r := recover()
		if r != nil {
			f, ok := r.(ioFailure)
			if !ok {
				c.st.Rollback()
				panic(r)
			}
			err = &Error{500, "io_error", f.err.Error()}
		}
		if err == nil {
			if cerr := c.st.Commit(); cerr != nil {
				err = &Error{500, "io_error", cerr.Error()}
			}
		}
		if err != nil {
			c.st.Rollback()
			c.pending = nil
			if r != nil || isIOError(err) { // 메모리만 바뀌고 저장은 안 됐을 수 있으므로 DB 기준으로 되돌린다
				c.reload()
			}
			return
		}
		evs := c.pending
		c.pending = nil
		for _, e := range evs {
			c.send(e)
		}
	}()
	return fn()
}

func isIOError(err error) bool {
	e, ok := err.(*Error)
	return ok && e.Code == "io_error"
}

// reload 는 메모리 상태를 DB 에서 다시 읽는다 (트랜잭션 실패 후).
func (c *Atalk) reload() {
	defer func() { _ = recover(); c.st.Rollback() }()
	c.agents, c.memberships, c.rooms = map[string]*AgentCard{}, map[string]*Membership{}, map[string]*Room{}
	c.lastSeq, c.cursors = map[string]int{}, map[string]map[string]int{}
	c.load()
	_ = c.st.Commit()
}

// ───────────────────────── 이벤트 구독 ─────────────────────────

// Subscribe 는 모든 이벤트를 받는 채널을 돌려준다. 다 쓰면 Unsubscribe 해야 한다.
// Exclusive 는 다른 요청이 상태를 바꾸지 못하게 잠근 채로 fn 을 실행한다 (데이터 폴더 복사 등).
func (c *Atalk) Exclusive(fn func() error) error { return c.guard(fn) }

// BackupDB 는 DB 의 일관된 복사본을 path 에 만든다 (데이터 폴더 이동, 백업).
func (c *Atalk) BackupDB(path string) error {
	return c.guard(func() error { return c.st.BackupTo(path) })
}

func (c *Atalk) Subscribe() chan Event {
	ch := make(chan Event, 256)
	c.subMu.Lock()
	c.subs[ch] = struct{}{}
	c.subMu.Unlock()
	return ch
}

func (c *Atalk) Unsubscribe(ch chan Event) {
	c.subMu.Lock()
	delete(c.subs, ch)
	c.subMu.Unlock()
}

// emit 은 이벤트를 모아 두었다가 트랜잭션이 확정되면 내보낸다.
func (c *Atalk) emit(e Event) {
	if e.To == nil {
		e.To = []string{}
	}
	if c.inGuard {
		c.pending = append(c.pending, e)
		return
	}
	c.send(e)
}

func (c *Atalk) send(e Event) {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	for ch := range c.subs {
		select {
		case ch <- e:
		default: // 느린 구독자는 버린다 (잠금 안에서 막히지 않게)
		}
	}
}

// ───────────────────────── 경로 / 시간 ─────────────────────────

// ts 는 JavaScript toISOString() 과 같은 형식 (UTC, 밀리초).
func (c *Atalk) ts() string { return c.now().UTC().Format("2006-01-02T15:04:05.000Z") }

func ptr[T any](v T) *T { return &v }

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// ───────────────────────── 로드 / 복구 ─────────────────────────

func (c *Atalk) load() {
	snap, err := c.st.Load()
	must(err)
	c.pastNames = snap.names
	c.cfg = snap.config
	c.remoteTokens = snap.remoteTokens
	if c.remoteTokens == nil {
		c.remoteTokens = map[string]RemoteToken{}
	}
	for _, a := range snap.agents {
		c.agents[a.ID] = a
	}
	for _, r := range snap.rooms {
		c.rooms[r.RoomID] = r
		c.lastSeq[r.RoomID] = snap.lastSeq[r.RoomID]
		cur := snap.cursors[r.RoomID]
		if cur == nil {
			cur = map[string]int{}
		}
		c.cursors[r.RoomID] = cur
	}
	c.memberships = snap.memberships
	c.reconcile()
}

func normalizeRoom(r *Room) {
	if r.Invites == nil {
		r.Invites = []Invite{}
	}
	if r.Requests == nil {
		r.Requests = []JoinRequest{}
	}
	if r.Policy.MaxMessages == 0 || r.Policy.MaxMessages > MaxStoredMessages {
		r.Policy.MaxMessages = MaxStoredMessages
	}
}

// MaxStoredMessages 는 방마다 DB 에 보관할 수 있는 메시지 수의 최대값 (방 한도·기본값 모두 10 ~ 이 값).
// 웹 화면은 보관 개수와 상관없이 최근 100개부터 보여 주고, 위로 올리면 100개씩 더 불러온다.
const MaxStoredMessages = 1000

// reconcile: 카드/방이 없는 연결 제거, 방장 없는 방 정리.
func (c *Atalk) reconcile() {
	dirty := false
	for agent, m := range c.memberships {
		room, ok := c.rooms[m.Room]
		if _, hasAgent := c.agents[agent]; !hasAgent || !ok || room.ClosedAt != nil {
			delete(c.memberships, agent)
			c.logMembership(MembershipEvent{TS: c.ts(), Agent: agent, Room: m.Room, Event: "leave", Detail: "reconcile: 카드 또는 방 없음"})
			dirty = true
		}
	}
	if dirty {
		c.saveMemberships()
	}
	for _, room := range c.sortedRooms() {
		if room.ClosedAt != nil {
			continue
		}
		var ownerM *Membership
		if room.Owner != nil {
			ownerM = c.memberships[*room.Owner]
		}
		if ownerM == nil || ownerM.Room != room.RoomID {
			c.fixOwner(room, "reconcile")
		}
	}
}

// ───────────────────────── 저장 ─────────────────────────

func (c *Atalk) saveCard(card *AgentCard)        { c.st.PutAgent(card) }
func (c *Atalk) saveMemberships()                { c.st.PutMemberships(c.memberships) }
func (c *Atalk) saveRoom(room *Room)             { c.st.PutRoom(room) }
func (c *Atalk) saveCursors(r string)            { c.st.PutCursors(r, c.cursors[r]) }
func (c *Atalk) logMembership(e MembershipEvent) { c.st.AppendMembershipEvent(e) }

// ───────────────────────── 조회 헬퍼 ─────────────────────────

func (c *Atalk) requireAgent(id string) (*AgentCard, error) {
	a, ok := c.agents[id]
	if !ok {
		return nil, notFound("agent_not_found", "등록되지 않은 에이전트: %s", id)
	}
	return a, nil
}

func (c *Atalk) requireRoom(r string, open bool) (*Room, error) {
	room, ok := c.rooms[r]
	if !ok {
		return nil, notFound("room_not_found", "없는 대화방: %s", r)
	}
	if open && room.ClosedAt != nil {
		return nil, conflict("room_closed", "닫힌 대화방: %s", r)
	}
	return room, nil
}

func (c *Atalk) requireOwner(agent string, room *Room) error {
	if room.Owner == nil || *room.Owner != agent {
		owner := "-"
		if room.Owner != nil {
			owner = *room.Owner
		}
		return forbidden("not_owner", "방장만 할 수 있음 (방장: %s)", owner)
	}
	return nil
}

type memberEntry struct {
	agent string
	m     *Membership
}

func (c *Atalk) membersOf(r string) []memberEntry {
	var out []memberEntry
	for a, m := range c.memberships {
		if m.Room == r {
			out = append(out, memberEntry{a, m})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].m.JoinedAt != out[j].m.JoinedAt {
			return out[i].m.JoinedAt < out[j].m.JoinedAt
		}
		return out[i].agent < out[j].agent
	})
	return out
}

func (c *Atalk) memberIDs(r string, except string) []string {
	ids := []string{}
	for _, e := range c.membersOf(r) {
		if e.agent != except {
			ids = append(ids, e.agent)
		}
	}
	return ids
}

func (c *Atalk) sortedRooms() []*Room {
	out := make([]*Room, 0, len(c.rooms))
	for _, r := range c.rooms {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].RoomID < out[j].RoomID
	})
	return out
}

func (c *Atalk) nameOf(id string) string {
	if a, ok := c.agents[id]; ok {
		return a.Name
	}
	if n, ok := c.pastNames[id]; ok {
		return n
	}
	return id
}

// Names 는 지금 있는 카드와 지운 카드의 id → 이름 (지난 대화 표시용).
func (c *Atalk) Names() (out map[string]string, err error) {
	err = c.guard(func() error {
		out = make(map[string]string, len(c.pastNames)+len(c.agents))
		for id, n := range c.pastNames {
			out[id] = n
		}
		for id, a := range c.agents {
			out[id] = a.Name
		}
		return nil
	})
	return
}

// removeCard 는 카드를 지우고 이름은 names.json 에 남긴다.
func (c *Atalk) removeCard(id, reason string) {
	card, ok := c.agents[id]
	if !ok {
		return
	}
	c.pastNames[id] = card.Name
	c.st.PutName(id, card.Name)
	delete(c.agents, id)
	c.st.DeleteAgent(id)
	c.revokeRemote(id)
	c.logMembership(MembershipEvent{TS: c.ts(), Agent: id, Room: "-", Event: "unregister", Detail: reason})
	c.emit(Event{Type: "agent", Data: map[string]any{"agent": id, "action": "unregister"}})
}

func (c *Atalk) statusOf(id string) string {
	if m, ok := c.memberships[id]; ok {
		return m.State
	}
	if card, ok := c.agents[id]; ok && card.RetiredBy != nil {
		return "offline"
	}
	if card, ok := c.agents[id]; ok && card.Pid != nil && !c.alive(card) {
		return "offline"
	}
	if card, ok := c.agents[id]; ok && !c.isLocal(card) && !c.remoteAlive(id) { // 다른 PC: PID 대신 하트비트
		return "offline"
	}
	return "waiting"
}

func (c *Atalk) view(card *AgentCard) AgentView {
	v := AgentView{AgentCard: *card, Status: c.statusOf(card.ID)}
	v.Capabilities = slices.Clone(card.Capabilities)
	v.Local = c.isLocal(card)
	v.Busy = c.isBusy(card.ID)
	v.Halting = v.Busy && c.halting(card.ID)
	if v.Busy {
		v.Doing = c.doing[card.ID]
		if t, ok := c.busyFrom[card.ID]; ok {
			v.BusySince = t.UTC().Format(time.RFC3339)
		}
	}
	v.Background = c.bgOf(card.ID)
	v.Listening = c.isListening(card.ID)
	v.NeedsInput = c.needInput[card.ID]
	v.Approval = c.approvals[card.ID]
	h := Host{ID: c.machineID, OS: LocalOS()}
	if card.Host != nil {
		h = *card.Host
	}
	if v.Local {
		h.Name = c.machineName()
	} else {
		v.Cwd, v.Pid, v.PidStart = nil, nil, ""
	}
	v.Host = &h
	if m, ok := c.memberships[card.ID]; ok {
		v.Room, v.Role = ptr(m.Room), ptr(m.Role)
		v.Intro = m.Intro
	}
	v.Lobby = c.lobbyInfo(card.ID)
	return v
}

func (c *Atalk) roomView(room *Room) RoomView {
	v := RoomView{Room: *room, Members: []RoomMember{}, LastSeq: c.lastSeq[room.RoomID]}
	v.Invites = slices.Clone(room.Invites)
	v.Requests = slices.Clone(room.Requests)
	v.Rules = maps.Clone(room.Rules)
	v.Approvals = c.st.PendingApprovals(room.RoomID, c.ts())
	for _, e := range c.membersOf(room.RoomID) {
		v.Members = append(v.Members, RoomMember{Agent: e.agent, Name: c.nameOf(e.agent), Role: e.m.Role, State: e.m.State, Cursor: c.cursors[room.RoomID][e.agent], Busy: c.isBusy(e.agent)})
	}
	return v
}

// ───────────────────────── 에이전트 (디스커버리) ─────────────────────────

type pendingSpawn struct {
	By, Room, Name string
	CloneOf        string // 방별 세션이면 원래 에이전트 (CloneFor)
	Inviter        string // 방에 들인 쪽 (에이전트 id, "" 이면 사람) — 방 기록의 "입장 (… 초대)"
	Prompt         string // 첫 지시 — 플러그인이 세션에 직접 보낼 때 (opencode)
	At             time.Time
}

// spawnTTL 안에 새 세션이 등록되지 않으면 표식을 버린다.
const spawnTTL = 10 * time.Minute

// NewSpawn 은 atalk spawn 이 새 창을 열기 전에 표식을 만든다. 새 세션이 이 표식으로 등록하면 by 가 띄운 것으로 기록되고 room 에 들어간다.
func (c *Atalk) NewSpawn(by, room, name, prompt string) (token string, err error) {
	return c.newSpawn(pendingSpawn{By: by, Room: room, Name: name, Prompt: prompt, Inviter: by})
}

// NewCloneSpawn 은 NewSpawn 과 같고, 새 세션을 cloneOf 에이전트의 room 방별 세션으로 기록한다. inviter 는 초대한 방장 ("" 이면 사람).
func (c *Atalk) NewCloneSpawn(by, room, name, prompt, cloneOf, inviter string) (token string, err error) {
	return c.newSpawn(pendingSpawn{By: by, Room: room, Name: name, Prompt: prompt, CloneOf: cloneOf, Inviter: inviter})
}

func (c *Atalk) newSpawn(p pendingSpawn) (token string, err error) {
	err = c.guard(func() error {
		if _, err := c.requireAgent(p.By); err != nil {
			return err
		}
		if c.spawns == nil {
			c.spawns = map[string]pendingSpawn{}
		}
		for k, p := range c.spawns {
			if c.now().Sub(p.At) > spawnTTL {
				delete(c.spawns, k)
			}
		}
		token = newSecret()[:24]
		p.At = c.now()
		c.spawns[token] = p
		return nil
	})
	return
}

// markClone 은 방별 세션 표식이면 원래 에이전트와 방을 적고, 비어 있는 소개(설명·할 수 있는 일·주의사항·아이콘)를 원래 카드에서 가져온다.
func (c *Atalk) markClone(cur *AgentCard, p pendingSpawn) {
	if p.CloneOf == "" {
		return
	}
	cur.CloneOf, cur.CloneRoom = p.CloneOf, p.Room
	if o, ok := c.agents[p.CloneOf]; ok {
		if cur.Description == "" {
			cur.Description = o.Description
		}
		if len(cur.Capabilities) == 0 {
			cur.Capabilities = slices.Clone(o.Capabilities)
		}
		if len(cur.Skills) == 0 {
			cur.Skills = slices.Clone(o.Skills)
		}
		if len(cur.Cautions) == 0 {
			cur.Cautions = slices.Clone(o.Cautions)
		}
		if cur.Avatar == "" {
			cur.Avatar = o.Avatar
		}
	}
}

// CloneFor 는 origin 에이전트의 room 방별 세션 (가장 최근 것). 이어받혀 물러난 세션은 빼고.
// 그 방이 만들어지기 전에 생긴 세션(같은 ID 를 쓰던 예전 방의 것)은 다시 쓰지 않는다.
func (c *Atalk) CloneFor(origin, room string) (v AgentView, ok bool) {
	_ = c.guard(func() error {
		since := ""
		if r, ok := c.rooms[room]; ok {
			since = r.CreatedAt
		}
		var best *AgentCard
		for _, a := range c.agents {
			if a.CloneOf == origin && a.CloneRoom == room && a.RetiredBy == nil && a.RegisteredAt >= since && (best == nil || a.UpdatedAt > best.UpdatedAt) {
				best = a
			}
		}
		if best != nil {
			v, ok = c.view(best), true
		}
		return nil
	})
	return
}

// ClaimSpawn 은 이미 등록된 세션이 spawn 표식을 쓴다 — 띄운 에이전트로 기록하고 이름을 주고 그 방에 들인다.
// opencode 는 켜질 때 빈 세션을 하나 더 만들어, 등록 순서가 아니라 처음 일을 시작한 세션이 표식을 써야 한다.
func (c *Atalk) ClaimSpawn(agent, token string) (v AgentView, prompt string, err error) {
	var room, by, inviter string
	err = c.guard(func() error {
		cur, err := c.requireAgent(agent)
		if err != nil {
			return err
		}
		p, ok := c.spawns[token]
		if token == "" || !ok || c.now().Sub(p.At) > spawnTTL {
			return conflict("spawn_expired", "띄우기 표식이 없거나 지났음")
		}
		delete(c.spawns, token)
		cur.SpawnedBy, room, by, inviter, prompt = p.By, p.Room, p.By, p.Inviter, p.Prompt
		if p.Name != "" {
			cur.Name = p.Name
		}
		c.markClone(cur, p)
		cur.UpdatedAt = c.ts()
		c.saveCard(cur)
		c.emit(Event{Type: "agent", Data: map[string]any{"agent": agent, "action": "update"}})
		return nil
	})
	if err != nil {
		return
	}
	if room != "" {
		owner := ""
		if r, e := c.GetRoom(room); e == nil && r.Owner != nil && *r.Owner == by {
			owner = by
		}
		_, _ = c.inviteBy(owner, inviter, room, agent)
	}
	v, err = c.GetAgent(agent)
	return
}

func (c *Atalk) Register(in RegisterInput) (res RegisterResult, err error) {
	var spawnRoom, spawnBy, inviter string
	defer func() {
		if err == nil && spawnRoom != "" { // 띄운 에이전트의 방으로 (같은 PC 대기 중이면 초대 즉시 입장)
			owner := ""
			if room, e := c.GetRoom(spawnRoom); e == nil && room.Owner != nil && *room.Owner == spawnBy {
				owner = spawnBy
			}
			if _, e := c.inviteBy(owner, inviter, spawnRoom, res.Agent.ID); e == nil {
				if v, e := c.GetAgent(res.Agent.ID); e == nil {
					res.Agent = v
				}
			}
		}
	}()
	err = c.guard(func() error {
		if !IsValidKind(in.Kind) {
			return bad("invalid_kind", "kind 는 소문자/숫자/- 로 된 1~32자여야 함 (예: claude-code)")
		}
		sid := in.SessionID
		if sid == "" {
			sid = newID()
		}
		id := MakeAgentID(in.Kind, sid)
		now := c.ts()
		existing, had := c.agents[id]
		if had && existing.Gateway != in.gateway { // 공용 연결의 카드는 그 연결만, 공용 연결은 자기 카드만
			return conflict("agent_exists", "다른 연결의 에이전트가 이미 그 id 를 씀: %s", id)
		}

		var card AgentCard
		var prevSuccessor string // 돌아온 세션을 이어받았던 세션 (복귀하면 그 자리를 되찾는다)
		if had {
			card = *existing
			if existing.RetiredBy != nil {
				prevSuccessor = *existing.RetiredBy
			}
			card.UpdatedAt = now
			card.RetiredBy = nil
			card.OfflineSince = nil
			if in.Name != nil {
				card.Name = *in.Name
			}
			if in.Description != nil {
				card.Description = *in.Description
			}
			if in.Capabilities != nil {
				card.Capabilities = slices.Clone(*in.Capabilities)
			}
			// 세션 시작 때의 임시 등록(훅·플러그인)은 이미 아는 작업 폴더를 바꾸지 않는다: 같은 세션을 다른 폴더의 창에서
			// 열면 그 창의 폴더가 오는데, 그대로 덮으면 숨김 턴이 엉뚱한 폴더에서 돈다
			if in.Cwd != nil && (card.Cwd == nil || !in.Provisional) {
				card.Cwd = in.Cwd
			}
			// 살아 있는 PID 는 유지한다 (훅이 찾은 정확한 PID 를 MCP 등이 덮어쓰지 않게)
			if in.Pid != nil && *in.Pid > 0 && (card.Pid == nil || !c.alive(&card) || (in.PidExact && !in.Shared) || (card.Shared && !in.Shared)) { // 창 PID 가 공유 서버 PID 보다 우선
				c.setPid(&card, *in.Pid)
				card.Shared = in.Shared
			}
		} else {
			card = AgentCard{
				ID: id, Kind: in.Kind, SessionID: sid,
				Name: defaultName(&AgentCard{Kind: in.Kind, SessionID: sid}), Capabilities: []string{},
				Cwd: in.Cwd, RegisteredAt: now, UpdatedAt: now, Gateway: in.gateway,
			}
			if in.Name != nil && *in.Name != "" {
				card.Name = *in.Name
			}
			if in.Description != nil {
				card.Description = *in.Description
			}
			if in.Capabilities != nil {
				card.Capabilities = slices.Clone(*in.Capabilities)
			}
			if in.Pid != nil && *in.Pid > 0 {
				c.setPid(&card, *in.Pid)
				card.Shared = in.Shared
			}
		}
		if card.Capabilities == nil {
			card.Capabilities = []string{}
		}
		switch { // 창 없이 도는 세션(헤드리스)은 PID 없이. 창(프로세스)이 다시 등록하면 헤드리스가 아님
		case in.Headless && !card.Headless && c.alive(&card):
			// CLI 창이 떠 있음 ([보이기]로 연 창) → 헤드리스 턴이 등록해도 숨김으로 되돌리지 않는다 (메시지는 그 창으로)
			in.Provisional = false
		case in.Headless:
			card.Headless, card.Pid, card.PidStart, card.Shared = true, nil, "", false
			in.Provisional = false
		case in.Pid != nil && *in.Pid > 0 && card.Headless:
			c.setPid(&card, *in.Pid)
			card.Headless, card.Shared = false, in.Shared
		case in.Window && card.Headless: // 다른 PC 의 창이 다시 등록 (PID 는 오지 않음)
			card.Headless = false
		}
		if err := c.applyHost(&card, in); err != nil {
			return err
		}
		c.agents[id] = &card
		c.saveCard(&card)
		c.retireSameProcess(&card)
		if !had {
			card.Provisional = in.Provisional
			if in.Name == nil || *in.Name == "" {
				res.InheritedFrom, res.PreviousRoom = c.inheritCard(&card)
			}
		} else {
			// 이전 세션이 돌아옴: 이 세션을 이어받으려던 임시 카드(아직 사람이 쓰지 않은 새 세션)는 지운다
			c.dropProvisionalSuccessors(id)
		}

		if m, ok := c.memberships[id]; ok {
			if m.State == StateAway {
				c.markBack(id)
			}
			res.Recovery = c.buildRecovery(id, 0)
		} else if rec := c.reclaimFromSuccessor(id, prevSuccessor); rec != nil {
			// 이전 세션으로 복귀 → 이 세션을 이어받았던 세션이 쓰지 않고 있으면 그 방 자리를 되찾는다
			res.Recovery = rec
			c.agents[id].LastRoom = ""
			c.saveCard(c.agents[id])
		} else if cur := c.agents[id]; had && cur.LastRoom != "" {
			// 이전 세션으로 복귀 → 그때 있던 방으로 (자리 비움 유예가 지나 자동 퇴장됐어도)
			r := cur.LastRoom
			cur.LastRoom = ""
			c.saveCard(cur)
			if _, err := c.requireRoom(r, true); err == nil {
				c.joinInternal(id, r, RoleMember, "", false) // 복귀 — 이미 인사한 방
				res.Recovery = c.buildRecovery(id, 0)
			}
		}
		if cur := c.agents[id]; cur != nil && cur.SpawnedBy == "" { // 누가 띄웠나: atalk spawn 표식, 아니면 부모 프로세스가 등록된 에이전트
			if p, ok := c.spawns[in.Spawn]; in.Spawn != "" && ok && c.now().Sub(p.At) <= spawnTTL {
				delete(c.spawns, in.Spawn)
				cur.SpawnedBy, spawnRoom, spawnBy, inviter = p.By, p.Room, p.By, p.Inviter
				if p.Name != "" {
					cur.Name = p.Name
				}
				c.markClone(cur, p)
			} else if c.isLocal(cur) {
			find:
				for _, pid := range in.Ancestors {
					for oid, o := range c.agents {
						if oid != id && o.Pid != nil && *o.Pid == pid && c.isLocal(o) && o.RetiredBy == nil {
							cur.SpawnedBy = oid
							break find
						}
					}
				}
			}
			if cur.SpawnedBy != "" {
				c.saveCard(cur)
				card.SpawnedBy, card.Name = cur.SpawnedBy, cur.Name
			}
		}
		action := "register"
		if had {
			action = "update"
		}
		c.emit(Event{Type: "agent", Data: map[string]any{"agent": id, "action": action}})
		res.Agent, res.Created = c.view(&card), !had
		return nil
	})
	return
}

// backfillHosts 는 PC 정보·작업 이름이 생기기 전에 등록된 카드(이 PC 것)에 그 값을 채운다.
// 실행 중인 세션은 다시 등록하지 않으므로 데몬이 시작할 때 한 번 채운다. 사용자가 바꾼 작업 이름(숨김 포함)은 건드리지 않는다.
func (c *Atalk) backfillHosts() {
	for _, card := range c.agents {
		if !c.isLocal(card) {
			continue
		}
		changed := false
		if card.Host == nil {
			card.Host, changed = &Host{ID: c.machineID, OS: LocalOS()}, true
		}
		if card.Cwd != nil && card.WorkspaceID == "" {
			card.WorkspaceID, changed = WorkspaceID(c.machineID, LocalOS(), *card.Cwd), true
		}
		if card.Cwd != nil && card.Workspace == nil {
			card.Workspace, changed = ptr(WorkspaceLabel(*card.Cwd)), true
		}
		if changed {
			c.saveCard(card)
		}
	}
}

// LocalOS 는 이 PC 의 OS 를 windows | mac | linux | 그 밖(GOOS) 으로.
func LocalOS() string {
	switch runtime.GOOS {
	case "darwin":
		return "mac"
	default:
		return runtime.GOOS
	}
}

// isLocal 은 카드가 이 데몬과 같은 PC 의 것인지 (PC ID 로 판단. 이름은 누구나 똑같이 지을 수 있으므로 쓰지 않는다).
func (c *Atalk) isLocal(card *AgentCard) bool {
	return card.Host == nil || card.Host.ID == c.machineID
}

func (c *Atalk) machineName() string {
	if n := c.readConfig().MachineName; n != "" {
		return n
	}
	return DefaultMachineName(c.machineID)
}

// DefaultMachineName 은 PC ID 로 만든 기본 이름 "PC-7F3A".
func DefaultMachineName(id string) string {
	id = strings.ToUpper(strings.ReplaceAll(id, "-", ""))
	if len(id) > 4 {
		id = id[:4]
	}
	return "PC-" + id
}

// WorkspaceID 는 해시(PC ID + 정규화한 경로) 앞 16자. 같은 PC 의 같은 폴더면 같고, 경로는 되살릴 수 없다.
func WorkspaceID(machine, osName, path string) string {
	p := filepath.Clean(path)
	if abs, err := filepath.Abs(p); err == nil && osName == LocalOS() {
		p = abs
	}
	p = strings.ReplaceAll(p, "\\", "/")
	if osName == "windows" || osName == "mac" { // 대소문자를 가리지 않는 파일 시스템
		p = strings.ToLower(p)
	}
	sum := sha256.Sum256([]byte(machine + "\n" + strings.TrimRight(p, "/")))
	return hex.EncodeToString(sum[:8])
}

// WorkspaceLabel 은 작업 폴더에서 화면에 보일 작업 이름을 정한다: git 저장소 안이면 저장소 폴더 이름, 아니면 폴더 이름.
// 사용자 계정명이 드러나는 홈 폴더 자체는 "~" 로 한다.
func WorkspaceLabel(cwd string) string {
	dir := filepath.Clean(cwd)
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	home, _ := os.UserHomeDir()
	label := func(d string) string {
		if home != "" && samePath(d, home) {
			return "~"
		}
		if b := filepath.Base(d); b != "" && b != "." && b != string(filepath.Separator) && !strings.HasSuffix(b, ":\\") {
			return b
		}
		return strings.TrimRight(filepath.VolumeName(d), "\\/") // 드라이브 루트
	}
	for d, i := dir, 0; i < 40; i++ {
		if home != "" && samePath(d, home) {
			break // 홈 폴더 위로는 올라가지 않는다 (홈 전체가 저장소여도 계정명을 쓰지 않음)
		}
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return label(d)
		}
		p := filepath.Dir(d)
		if p == d {
			break
		}
		d = p
	}
	return label(dir)
}

// applyHost 는 등록 때 PC 정보와 작업 이름·작업 위치 ID 를 채운다.
func (c *Atalk) applyHost(card *AgentCard, in RegisterInput) error {
	if in.Host != nil && in.Host.ID != "" && in.Host.ID != c.machineID { // 다른 PC
		h := Host{ID: in.Host.ID, Name: strings.TrimSpace(in.Host.Name), OS: in.Host.OS}
		if len([]rune(h.Name)) > 40 || len(h.ID) > 64 || len(h.OS) > 16 {
			return bad("invalid_host", "host 값이 너무 김 (id ≤ 64, name ≤ 40, os ≤ 16)")
		}
		card.Host = &h
		if in.WorkspaceID != "" {
			card.WorkspaceID = in.WorkspaceID
		}
		// 다른 PC 의 경로·PID 는 받지 않는다. PID 는 이 PC 에서 살아 있는지 확인할 수 없어 오프라인 판정을 망친다 (생존 확인은 서버 작업의 heartbeat 로)
		card.Cwd, card.Pid, card.PidStart = nil, nil, ""
	} else {
		card.Host = &Host{ID: c.machineID, OS: LocalOS()} // 이름은 볼 때 설정에서 읽는다
		if card.Cwd != nil {
			card.WorkspaceID = WorkspaceID(c.machineID, LocalOS(), *card.Cwd)
		}
	}
	if in.Workspace != nil {
		w, err := checkWorkspace(*in.Workspace)
		if err != nil {
			return err
		}
		card.Workspace = &w
	} else if card.Workspace == nil && card.Cwd != nil && c.isLocal(card) {
		card.Workspace = ptr(WorkspaceLabel(*card.Cwd))
	}
	return nil
}

func checkWorkspace(w string) (string, error) {
	w = strings.TrimSpace(w)
	if len([]rune(w)) > 60 || strings.ContainsAny(w, "\r\n") {
		return "", bad("invalid_workspace", "작업 이름은 한 줄, 60자 이하")
	}
	return w, nil
}

// sameWorkspace 는 두 카드가 같은 PC 의 같은 작업 폴더인지 본다. 작업 위치 ID 가 있으면 그것으로, 없으면(예전 카드) 경로로.
func (c *Atalk) sameWorkspace(a, b *AgentCard) bool {
	if a.WorkspaceID != "" && b.WorkspaceID != "" {
		return a.WorkspaceID == b.WorkspaceID
	}
	return a.Cwd != nil && b.Cwd != nil && c.isLocal(a) && c.isLocal(b) && samePath(*a.Cwd, *b.Cwd)
}

// inheritCard: 새로 시작한 세션이 같은 종류·같은 작업 폴더의 이전 세션(끝났거나 자리 비움, 또는 같은 프로세스) 이름표를
// 이어받는다. 이름·설명·능력·사람 별칭을 옮기고 이전 카드는 retired_by 로 표시한다.
// 방 자리는 옮기지 않는다 — 이전 카드가 방에 있었으면 자리 비움으로 두고, 새 세션이 그 방에 입장(request)하면
// 승인 없이 그 자리(역할·읽은 위치)를 이어받는다. 자리 비움 유예가 지나면 보통처럼 퇴장 처리된다.
func (c *Atalk) inheritCard(card *AgentCard) (from, room string) {
	if card.Cwd == nil && card.WorkspaceID == "" {
		return
	}
	if cfg := c.readConfig(); cfg.AutoResume != nil && !*cfg.AutoResume {
		return
	}
	var best *AgentCard
	for id, old := range c.agents {
		if id == card.ID || old.Kind != card.Kind || old.Provisional || !c.sameWorkspace(old, card) { // 쓰지 않은 임시 카드는 이어받을 대상이 아님
			continue
		}
		if old.RetiredBy != nil && *old.RetiredBy != card.ID { // 이미 다른 세션이 이어받음 (그 세션이 후보)
			continue
		}
		samePid := card.Pid != nil && old.Pid != nil && *card.Pid == *old.Pid
		m := c.memberships[id]
		ended := old.OfflineSince != nil || (old.Pid != nil && !c.alive(old)) || (m != nil && m.State == StateAway)
		if !samePid && !ended {
			continue // 아직 살아 있는 다른 세션
		}
		if best == nil || old.UpdatedAt > best.UpdatedAt {
			best = old
		}
	}
	if best == nil {
		return
	}
	card.Name, card.Description = best.Name, best.Description
	if card.Avatar == "" {
		card.Avatar = best.Avatar
	}
	if best.Workspace != nil {
		card.Workspace = ptr(*best.Workspace) // 사용자가 바꾼 작업 이름(숨김 포함)을 유지
	}
	if len(card.Capabilities) == 0 {
		card.Capabilities = slices.Clone(best.Capabilities)
	}
	if len(card.Skills) == 0 {
		card.Skills = slices.Clone(best.Skills)
	}
	if len(card.Cautions) == 0 {
		card.Cautions = slices.Clone(best.Cautions)
	}
	if card.Human == nil {
		card.Human = best.Human
	}
	card.InheritFrom = best.ID
	c.saveCard(card)
	if m, ok := c.memberships[best.ID]; ok {
		room = m.Room
	} else {
		room = best.LastRoom
	}
	if !card.Provisional { // 임시 카드는 확정될 때 넘겨받는다
		c.takeOverCard(card, best)
	}
	return best.ID, room
}

// takeOverCard 는 card 가 이전 세션 best 의 이름표를 넘겨받았다고 확정한다 (best 는 retired, 방 자리는 자리 비움).
func (c *Atalk) takeOverCard(card, best *AgentCard) {
	best.RetiredBy = ptr(card.ID)
	best.UpdatedAt = c.ts()
	c.saveCard(best)
	if _, ok := c.memberships[best.ID]; ok {
		c.markAway(best.ID, "새 세션 "+card.ID+" 이 이름표를 이어받음")
	}
}

// activateLocked 는 임시 카드를 확정한다 (사람이 처음 입력했거나 방에 들어감). 이어받을 이전 세션이 아직 돌아오지 않았으면 그때 넘겨받는다.
func (c *Atalk) activateLocked(agent string) {
	card, ok := c.agents[agent]
	if !ok || !card.Provisional {
		return
	}
	card.Provisional = false
	card.UpdatedAt = c.ts()
	c.saveCard(card)
	if best, ok := c.agents[card.InheritFrom]; ok && best.RetiredBy == nil {
		c.takeOverCard(card, best)
	}
	c.emit(Event{Type: "agent", Data: map[string]any{"agent": agent, "action": "update"}})
}

// Activate 는 사람이 이 세션에 처음 입력했을 때 훅·플러그인이 부른다.
func (c *Atalk) Activate(agent string) error {
	return c.guard(func() error {
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		c.activateLocked(agent)
		return nil
	})
}

// reclaimFromSuccessor 는 돌아온 세션(id)을 이어받았던 세션(들)을 따라가서, 방 자리를 가진 세션이 지금 쓰이지 않으면
// (자리 비움이거나 프로세스가 끝남) 그 자리를 되찾는다. "사용자가 복귀한 세션이 그 에이전트" 라는 원칙.
// 이어받은 세션이 아직 쓰이고 있으면 건드리지 않는다.
func (c *Atalk) reclaimFromSuccessor(id, successor string) *Recovery {
	if _, inRoom := c.memberships[id]; inRoom || successor == "" {
		return nil
	}
	cur := successor
	for i := 0; i < 8 && cur != "" && cur != id; i++ {
		s, ok := c.agents[cur]
		if !ok {
			return nil
		}
		if m, ok := c.memberships[cur]; ok {
			idle := m.State == StateAway || (s.Pid != nil && c.isLocal(s) && !c.alive(s))
			if !idle {
				return nil
			}
			if rec, err := c.takeoverLocked(id, cur); err == nil {
				return rec
			}
			return nil
		}
		if s.RetiredBy == nil {
			return nil
		}
		cur = *s.RetiredBy
	}
	return nil
}

// sameProcessInRoom 은 같은 PC·같은 프로세스·같은 종류의 다른(확정된) 세션이 방에 들어가 있는지 본다.
func (c *Atalk) sameProcessInRoom(card *AgentCard) bool {
	if card.Pid == nil || !c.isLocal(card) {
		return false
	}
	for oid, o := range c.agents {
		if oid == card.ID || o.Provisional || o.Kind != card.Kind || o.Pid == nil || *o.Pid != *card.Pid || !c.isLocal(o) {
			continue
		}
		if _, ok := c.memberships[oid]; ok {
			return true
		}
	}
	return false
}

// dropProvisionalSuccessors 는 이전 세션(id)이 돌아왔을 때, 그 이름표를 이어받으려던 임시 카드들을 지운다.
// 같은 프로세스(opencode 한 개)가 켜자마자 만든 쓰지 않은 임시 세션도 지운다 (사용자가 그 프로세스에서 다른 세션으로 복귀함).
func (c *Atalk) dropProvisionalSuccessors(id string) {
	back := c.agents[id]
	for oid, other := range c.agents {
		if oid == id || !other.Provisional {
			continue
		}
		sameProc := back != nil && back.Pid != nil && other.Pid != nil && *back.Pid == *other.Pid && other.Kind == back.Kind
		if other.InheritFrom != id && !sameProc {
			continue
		}
		if _, inRoom := c.memberships[oid]; !inRoom {
			c.removeCard(oid, "이전 세션 "+id+" 이 돌아와 쓰지 않은 새 세션 정리")
		}
	}
}

// predecessorIn 은 r 방에 자리가 있는 카드 중 retired_by 를 따라가면 agent 에 닿는 것(= agent 의 이전 세션)을 찾는다.
func (c *Atalk) predecessorIn(agent, r string) string {
	for id, m := range c.memberships {
		if m.Room != r || id == agent {
			continue
		}
		cur := id
		for i := 0; i < 8; i++ {
			a, ok := c.agents[cur]
			if !ok || a.RetiredBy == nil {
				break
			}
			cur = *a.RetiredBy
			if cur == agent {
				return id
			}
		}
	}
	return ""
}

// retireSameProcess: Claude Code 는 프로세스 하나에 세션이 하나다. 세션을 다시 열면(resume) 훅에는 새 세션 ID 가 오지만
// Bash 의 CLAUDE_CODE_SESSION_ID 는 예전 ID 로 남아, 같은 프로세스가 카드 두 장으로 갈린다.
// 그래서 같은 PID 의 다른 claude-code 카드가 방에 없으면 "새 카드가 이어받음" 으로 표시한다 (CLI 는 retired_by 를 따라간다).
// 방에 있는 카드는 자동 이어받기(ResumePrevious, 같은 PID 허용)가 방 자리째 넘긴다.
// opencode 는 프로세스 하나에 세션이 여럿일 수 있어서 하지 않는다.
func (c *Atalk) retireSameProcess(card *AgentCard) {
	if card.Kind != "claude-code" || !c.alive(card) {
		return
	}
	for id, other := range c.agents {
		if id == card.ID || other.Kind != card.Kind || other.Pid == nil || *other.Pid != *card.Pid || other.PidStart != "" && other.PidStart != card.PidStart || other.RetiredBy != nil {
			continue
		}
		if _, inRoom := c.memberships[id]; inRoom {
			continue
		}
		if other.Provisional { // 쓰지 않은 새 세션 (예: Claude 를 켜자마자 /resume) → 지운다
			c.removeCard(id, "같은 프로세스가 다른 세션으로 바뀜 (쓰지 않은 새 세션)")
			continue
		}
		other.RetiredBy = ptr(card.ID)
		other.UpdatedAt = c.ts()
		c.saveCard(other)
	}
}

// defaultName 은 등록할 때 이름을 주지 않았을 때 붙는 이름.
func defaultName(a *AgentCard) string { return fmt.Sprintf("%s-%s", a.Kind, truncate(a.SessionID, 8)) }

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// IconMax 는 아이콘 이미지(data URL)의 최대 길이. 화면에서 128px 로 줄여 올리므로 보통 10KB 안팎이다.
const IconMax = 96 << 10

// CheckIcon 은 아이콘 값 검사: ""(기본), "emoji:…"(짧은 글자), 또는 png·jpeg·webp data URL.
func CheckIcon(s string) error {
	switch {
	case s == "":
		return nil
	case strings.HasPrefix(s, "emoji:"):
		if e := strings.TrimPrefix(s, "emoji:"); e == "" || len([]rune(e)) > 8 || strings.ContainsAny(e, "<>\"'&") {
			return bad("invalid_icon", "이모지 아이콘은 8글자까지")
		}
		return nil
	case strings.HasPrefix(s, "data:image/png;base64,"), strings.HasPrefix(s, "data:image/jpeg;base64,"), strings.HasPrefix(s, "data:image/webp;base64,"):
		if len(s) > IconMax {
			return bad("icon_too_large", "아이콘 이미지가 너무 큼 (최대 %dKB)", IconMax>>10)
		}
		b64 := s[strings.Index(s, ",")+1:]
		if _, err := base64.StdEncoding.DecodeString(b64); err != nil {
			return bad("invalid_icon", "아이콘 이미지 형식이 잘못됨")
		}
		return nil
	}
	return bad("invalid_icon", "아이콘은 emoji:… 또는 png·jpeg·webp 이미지(data URL)")
}

// SetRoomIcon 은 방 아이콘을 바꾼다 ("" 이면 기본).
func (c *Atalk) SetRoomIcon(r, icon string) (v RoomView, err error) {
	err = c.guard(func() error {
		if err := CheckIcon(icon); err != nil {
			return err
		}
		room, err := c.requireRoom(r, false)
		if err != nil {
			return err
		}
		room.Icon = icon
		c.saveRoom(room)
		c.emit(Event{Type: "room", Data: map[string]any{"room": r, "action": "icon"}})
		v = c.roomView(room)
		return nil
	})
	return
}

func (c *Atalk) UpdateCard(id string, p CardPatch) (v AgentView, err error) {
	err = c.guard(func() error {
		card, err := c.requireAgent(id)
		if err != nil {
			return err
		}
		if p.Name != nil {
			card.Name = *p.Name
		}
		if p.Description != nil {
			card.Description = *p.Description
		}
		if p.Capabilities != nil {
			card.Capabilities = slices.Clone(*p.Capabilities)
		}
		if p.Skills != nil {
			sk, err := checkSkills(*p.Skills)
			if err != nil {
				return err
			}
			card.Skills = sk
		}
		if p.Cautions != nil {
			card.Cautions = cleanList(*p.Cautions, 20, 500)
		}
		if p.Workspace != nil {
			w, err := checkWorkspace(*p.Workspace)
			if err != nil {
				return err
			}
			card.Workspace = &w
		}
		if p.Avatar != nil {
			if err := CheckIcon(*p.Avatar); err != nil {
				return err
			}
			card.Avatar = *p.Avatar
		}
		if p.Human != nil {
			if h := strings.TrimSpace(*p.Human); h == "" {
				card.Human = nil
			} else if err := checkAlias(h); err != nil {
				return err
			} else {
				card.Human = &h
			}
		}
		card.UpdatedAt = c.ts()
		c.saveCard(card)
		c.emit(Event{Type: "agent", Data: map[string]any{"agent": id, "action": "update"}})
		v = c.view(card)
		return nil
	})
	return
}

func (c *Atalk) Unregister(id string) error {
	return c.guard(func() error {
		if _, err := c.requireAgent(id); err != nil {
			return err
		}
		if _, ok := c.memberships[id]; ok {
			c.leaveInternal(id, "leave", "등록 해제")
		}
		c.removeCard(id, "등록 해제")
		return nil
	})
}

func (c *Atalk) GetAgent(id string) (v AgentView, err error) {
	err = c.guard(func() error {
		card, err := c.requireAgent(id)
		if err != nil {
			return err
		}
		v = c.view(card)
		return nil
	})
	return
}

func (c *Atalk) ListAgents(status, kind string) (out []AgentView, err error) {
	err = c.guard(func() error {
		out = []AgentView{}
		for _, card := range c.agents {
			v := c.view(card)
			if (status == "" || v.Status == status) && (kind == "" || v.Kind == kind) {
				out = append(out, v)
			}
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].RegisteredAt != out[j].RegisteredAt {
				return out[i].RegisteredAt < out[j].RegisteredAt
			}
			return out[i].ID < out[j].ID
		})
		return nil
	})
	return
}

// ───────────────────────── 대화방 ─────────────────────────

// CreateRoom 은 설명 없이 방을 만든다 (CreateRoomWith 참고).
func (c *Atalk) CreateRoom(agent, roomID, title string, maxMessages int) (RoomView, error) {
	return c.CreateRoomWith(agent, roomID, title, "", maxMessages)
}

func checkDescription(d string) (string, error) {
	d = strings.TrimSpace(d)
	if len([]rune(d)) > 1000 {
		return "", bad("invalid_description", "방 설명은 1000자까지")
	}
	return d, nil
}

// SetRoomDescription 은 방 설명(목적)을 바꾼다. by 는 바꾼 에이전트, 사람이면 "".
func (c *Atalk) SetRoomDescription(r, desc, by string) (v RoomView, err error) {
	err = c.guard(func() error {
		room, err := c.requireRoom(r, false)
		if err != nil {
			return err
		}
		if desc, err = checkDescription(desc); err != nil {
			return err
		}
		if room.Description != desc {
			room.Description = desc
			c.saveRoom(room)
			who := c.humanOf("") + "(사람)"
			if by != "" {
				who = c.nameOf(by)
			}
			body := "방 설명 지움 (" + who + ")"
			if desc != "" {
				body = "방 설명 변경 (" + who + "): " + desc
			}
			c.systemMessage(r, body, false)
			c.emit(Event{Type: "room", Data: map[string]any{"room": r, "action": "description"}})
		}
		v = c.roomView(room)
		return nil
	})
	return
}

// CreateRoomWith 는 방을 만든다. agent 가 방장이 되어 바로 들어간다.
// agent 가 "" 이면 사람이 (화면·터미널에서) 방장 없이 만든 방: 비어 있어도 닫히지 않고, 처음 들어오는 에이전트가 방장이 된다.
func (c *Atalk) CreateRoomWith(agent, roomID, title, description string, maxMessages int) (v RoomView, err error) {
	err = c.guard(func() error {
		description, err := checkDescription(description)
		if err != nil {
			return err
		}
		if agent != "" {
			if _, err := c.requireAgent(agent); err != nil {
				return err
			}
			if err := c.gatewayRoomOK(agent, roomID); err != nil {
				return err
			}
		}
		if roomID == "" { // ID 를 정하지 않으면 제목에서 만든다. 예전에 쓴 ID 는 피한다
			roomID = c.freeRoomID(RoomSlug(title))
		}
		if !IsValidRoomID(roomID) {
			return bad("invalid_room_id", "방 ID 는 문자/숫자/-/_ 로 된 1~64자여야 함")
		}
		if _, ok := c.rooms[roomID]; ok {
			return conflict("room_exists", "이미 있는 방: %s", roomID)
		}
		if c.roomIDUsed(roomID) { // 지운 방의 ID 를 다시 쓰면 예전 방과 섞인다 (방별 세션 등)
			return conflict("room_id_used", "예전에 지운 방이 쓰던 ID: %s — 휴지통에서 그 방을 복원하거나 다른 ID 를 쓰세요 (예: %s)", roomID, c.freeRoomID(roomID))
		}
		if title == "" {
			title = roomID
		}
		if maxMessages > MaxStoredMessages {
			maxMessages = MaxStoredMessages
		}
		if maxMessages <= 0 {
			maxMessages = MaxStoredMessages
			if cfg := c.readConfig(); cfg.DefaultMaxMessages != nil {
				maxMessages = *cfg.DefaultMaxMessages
			}
		}
		room := &Room{
			RoomID: roomID, Title: title, Description: description, CreatedAt: c.ts(),
			Invites: []Invite{}, Requests: []JoinRequest{}, Policy: Policy{MaxMessages: maxMessages}, Rules: DefaultRules(),
		}
		if agent != "" {
			room.Owner = ptr(agent)
		} else {
			room.Persistent = true
		}
		c.rooms[roomID] = room
		c.lastSeq[roomID] = 0
		c.cursors[roomID] = map[string]int{}
		c.saveRoom(room)
		c.saveCursors(roomID)
		if agent != "" {
			c.joinInternal(agent, roomID, RoleOwner, "", false) // 방을 만든 방장 — 맞이하는 쪽
		} else {
			c.systemMessage(roomID, c.humanOf("")+"(사람) 이 방을 만듦 — 처음 들어오는 에이전트가 방장이 됩니다", false)
		}
		c.emit(Event{Type: "room", Data: map[string]any{"room": roomID, "action": "create"}})
		v = c.roomView(room)
		return nil
	})
	return
}

// RenameRoom 은 방 제목을 바꾼다 (방 ID 는 폴더 이름이라 바꾸지 않음). by 는 바꾼 에이전트, 사람이 화면/CLI 에서 바꾸면 "".
func (c *Atalk) RenameRoom(r, title, by string) (v RoomView, err error) {
	err = c.guard(func() error {
		room, err := c.requireRoom(r, false)
		if err != nil {
			return err
		}
		title = strings.TrimSpace(title)
		if title == "" || len([]rune(title)) > 100 || strings.ContainsAny(title, "\r\n") {
			return bad("invalid_title", "제목은 1~100자, 줄바꿈 불가")
		}
		if old := room.Title; old != title {
			room.Title = title
			c.saveRoom(room)
			who := ""
			if by != "" {
				who = " (" + c.nameOf(by) + ")"
			}
			c.systemMessage(r, fmt.Sprintf("제목 변경: %s → %s%s", old, title, who), false)
			c.emit(Event{Type: "room", Data: map[string]any{"room": r, "action": "rename", "title": title}})
		}
		v = c.roomView(room)
		return nil
	})
	return
}

// SetRoomLimit 는 방의 메시지 한도를 바꾼다.
func (c *Atalk) SetRoomLimit(r string, n int) (v RoomView, err error) {
	err = c.guard(func() error {
		room, err := c.requireRoom(r, false)
		if err != nil {
			return err
		}
		if n < 10 || n > MaxStoredMessages {
			return bad("invalid_limit", "메시지 한도는 10 ~ %d", MaxStoredMessages)
		}
		if room.Policy.MaxMessages != n {
			room.Policy.MaxMessages = n
			c.saveRoom(room)
			if last := c.lastSeq[r]; last > n {
				c.st.PruneMessages(r, last-n)
			}
			c.systemMessage(r, fmt.Sprintf("메시지 한도 변경: %d", n), false)
			c.emit(Event{Type: "room", Data: map[string]any{"room": r, "action": "limit", "max_messages": n}})
		}
		v = c.roomView(room)
		return nil
	})
	return
}

// RoomSlug 는 제목으로 방 ID 를 만든다 (화면의 자동 ID 와 같은 규칙): 공백은 -, 문자·숫자·-·_ 만, 64자까지.
func RoomSlug(title string) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.Join(strings.Fields(title), "-") {
		if n >= 64 {
			break
		}
		if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '-' || r == '_' {
			b.WriteRune(r)
			n++
		}
	}
	return b.String()
}

// roomIDUsed: 휴지통의 지운 방이나 남아 있는 방별 세션이 그 ID 를 쓰고 있는가 (살아 있는 방은 따로 확인).
func (c *Atalk) roomIDUsed(id string) bool {
	if c.st.TrashHas(id) {
		return true
	}
	for _, a := range c.agents {
		if a.CloneRoom == id && a.RetiredBy == nil {
			return true
		}
	}
	return false
}

// freeRoomID 는 base 가 비어 있으면 base, 아니면 base-2, base-3 … 중 처음 비어 있는 ID.
// 살아 있는 방, 휴지통의 방, 방별 세션이 쓰는 ID 는 모두 피한다 — 새 방은 예전 방과 상관없게.
func (c *Atalk) freeRoomID(base string) string {
	if !IsValidRoomID(base) {
		base = "room"
	}
	free := func(id string) bool { _, live := c.rooms[id]; return !live && IsValidRoomID(id) && !c.roomIDUsed(id) }
	if free(base) {
		return base
	}
	for i := 2; ; i++ {
		suf := fmt.Sprintf("-%d", i)
		b := []rune(base)
		if len(b)+len(suf) > 64 {
			b = b[:64-len(suf)]
		}
		if id := string(b) + suf; free(id) {
			return id
		}
	}
}

// TrashList 는 휴지통의 지운 방 목록 (최근에 지운 것부터).
func (c *Atalk) TrashList() (list []TrashEntry) {
	_ = c.guard(func() error { list = c.st.TrashList(); return nil })
	return
}

// RestoreRoom 은 휴지통의 방(id)을 되살린다. 원래 ID 를 다른 방이 쓰고 있으면 비어 있는 새 ID(…-2)로.
// 멤버는 돌아오지 않는다: 방장 없는 방(사람이 만든 방처럼)으로 살아나고, 처음 들어오는 에이전트가 방장이 된다.
// 방 생성 시각은 그대로라 그 방의 예전 방별 세션은 다시 초대할 때 이어서 쓴다.
func (c *Atalk) RestoreRoom(id int64) (v RoomView, err error) {
	err = c.guard(func() error {
		var entry *TrashEntry
		for _, e := range c.st.TrashList() {
			if e.ID == id {
				entry = &e
				break
			}
		}
		if entry == nil {
			return notFound("trash_not_found", "휴지통에 없음: #%d", id)
		}
		rid := entry.RoomID
		if _, live := c.rooms[rid]; live || !IsValidRoomID(rid) {
			rid = c.freeRoomID(rid)
		}
		room, last, err := c.st.RestoreTrash(id, rid)
		if err != nil {
			return err
		}
		room.Owner, room.Persistent, room.ClosedAt = nil, true, nil
		room.Invites, room.Requests = []Invite{}, []JoinRequest{}
		if room.Rules == nil {
			room.Rules = DefaultRules()
		}
		normalizeRoom(room)
		c.rooms[rid] = room
		c.lastSeq[rid] = last
		c.cursors[rid] = map[string]int{}
		c.saveRoom(room)
		c.saveCursors(rid)
		note := "휴지통에서 복원"
		if rid != entry.RoomID {
			note += " (원래 ID " + entry.RoomID + " 를 다른 방이 써서 " + rid + " 로)"
		}
		c.systemMessage(rid, c.humanOf("")+"(사람) 이 방을 "+note+" — 처음 들어오는 에이전트가 방장이 됩니다", false)
		c.logMembership(MembershipEvent{TS: c.ts(), Agent: "-", Room: rid, Event: "restore", Detail: fmt.Sprintf("휴지통 #%d", id)})
		c.emit(Event{Type: "room", Data: map[string]any{"room": rid, "action": "create"}})
		v = c.roomView(room)
		return nil
	})
	return
}

// TrashInfo 는 휴지통(삭제한 방)의 개수와 크기.
func (c *Atalk) TrashInfo() (count int, size int64) {
	_ = c.guard(func() error { count, size = c.st.TrashInfo(); return nil })
	return
}

// EmptyTrash 는 휴지통을 비운다. olderThan > 0 이면 그보다 오래된 것만.
func (c *Atalk) EmptyTrash(olderThan time.Duration) (removed int, err error) {
	err = c.guard(func() error {
		before := ""
		if olderThan > 0 {
			before = c.now().Add(-olderThan).UTC().Format("2006-01-02T15:04:05.000Z")
		}
		removed = c.st.EmptyTrash(before)
		return nil
	})
	return
}

// DeleteRoom 은 방을 지운다. 멤버는 모두 방에서 나오고(대기 상태), 대화 기록은 휴지통으로 간다.
// 휴지통은 설정의 보관 기간(기본 30일)이 지나면 비워진다.
func (c *Atalk) DeleteRoom(r string) (trash string, err error) {
	err = c.guard(func() error {
		room, err := c.requireRoom(r, false)
		if err != nil {
			return err
		}
		now := c.ts()
		var members []string
		for _, e := range c.membersOf(r) {
			members = append(members, e.agent)
			delete(c.memberships, e.agent)
			c.logMembership(MembershipEvent{TS: now, Agent: e.agent, Room: r, Event: "room_deleted", Detail: "방 삭제"})
		}
		c.saveMemberships()
		id := c.st.TrashRoom(room, now)
		trash = fmt.Sprintf("휴지통 #%d", id)
		delete(c.rooms, r)
		delete(c.lastSeq, r)
		delete(c.cursors, r)
		c.logMembership(MembershipEvent{TS: now, Agent: "-", Room: r, Event: "delete", Detail: trash})
		for _, a := range members {
			c.emit(Event{Type: "membership", To: []string{a}, Data: map[string]any{"agent": a, "room": r, "action": "leave", "reason": "방 삭제"}})
		}
		c.emit(Event{Type: "room", Data: map[string]any{"room": r, "action": "delete"}})
		return nil
	})
	return
}

func (c *Atalk) GetRoom(r string) (v RoomView, err error) {
	err = c.guard(func() error {
		room, err := c.requireRoom(r, false)
		if err != nil {
			return err
		}
		v = c.roomView(room)
		return nil
	})
	return
}

func (c *Atalk) ListRooms(includeClosed bool) (out []RoomView, err error) {
	err = c.guard(func() error {
		out = []RoomView{}
		for _, r := range c.sortedRooms() {
			if includeClosed || r.ClosedAt == nil {
				out = append(out, c.roomView(r))
			}
		}
		return nil
	})
	return
}

func (c *Atalk) Invite(owner, r, target string) (RoomView, error) {
	return c.inviteBy(owner, owner, r, target)
}

// inviteBy 는 Invite 와 같고, 권한은 owner 로 보되 초대한 쪽은 inviter 로 적는다
// (방장이 아닌 에이전트가 새 세션을 띄워 자기 방에 들일 때 사람이 초대한 것으로 남지 않게).
func (c *Atalk) inviteBy(owner, inviter, r, target string) (v RoomView, err error) {
	err = c.guard(func() error {
		target, newCard, err := c.gatewayTarget(target, r)
		if err != nil {
			return err
		}
		// 사람은 닫힌 방에도 초대할 수 있다: 방을 다시 열고(기록은 그대로) 처음 들어오는 에이전트가 방장이 된다
		room, err := c.requireRoom(r, owner != "")
		if err != nil {
			return err
		}
		if owner == "" && room.ClosedAt != nil {
			if _, err := c.requireAgent(target); err != nil {
				return err
			}
			if m, ok := c.memberships[target]; ok && m.Room == r { // 닫힌 방에는 멤버가 없지만 혹시 남아 있으면
				return conflict("already_member", "%s 는 이미 이 방 멤버", target)
			}
			room.ClosedAt = nil
			c.saveRoom(room)
			c.logMembership(MembershipEvent{TS: c.ts(), Agent: "-", Room: r, Event: "reopen", Detail: "사람이 " + target + " 초대"})
			c.systemMessage(r, "대화방 다시 열림 ("+c.humanOf("")+" (사람)이 "+c.nameOf(target)+" 초대)", false)
			c.emit(Event{Type: "room", Data: map[string]any{"room": r, "action": "reopen"}})
		}
		by := inviter
		if inviter == "" { // 사람이 화면·터미널에서 초대 (방장이 없거나 있어도)
			by = c.humanOf("") + " (사람)"
		}
		if owner != "" {
			if err := c.requireOwner(owner, room); err != nil {
				return err
			}
		}
		if _, err := c.requireAgent(target); err != nil {
			return err
		}
		if m, ok := c.memberships[target]; ok && m.Room == r {
			return conflict("already_member", "%s 는 이미 이 방 멤버", target)
		}
		for _, i := range room.Invites {
			if i.Agent == target && i.Status == "pending" {
				return conflict("already_invited", "%s 는 이미 초대됨", target)
			}
		}
		room.Invites = append(room.Invites, Invite{Agent: target, By: by, At: c.ts(), Status: "pending", NewCard: newCard})
		c.saveRoom(room)
		if c.autoAccepts(owner, target) {
			// 같은 PC 안에서 대기 중인 에이전트 → 초대를 바로 수락해 입장시킨다 (이전 세션 자리가 있으면 그 자리로)
			c.joinInternal(target, r, RoleMember, c.invitedBy(by), true)
			v = c.roomView(room)
			return nil
		}
		c.emit(Event{Type: "invite", To: []string{target}, Data: map[string]any{"room": r, "title": room.Title, "by": by}})
		v = c.roomView(room)
		return nil
	})
	return
}

// autoAccepts 는 초대를 받는 즉시 입장시킬지 본다: 초대한 쪽(방장 에이전트 또는 이 PC 화면의 사람)과 받는 에이전트가
// 같은 PC 이고, 받는 에이전트가 대기 중(방에 없고 살아 있음)일 때. 설정 auto_accept_invites=false 면 하지 않는다.
// 다른 PC(서버 연결)는 아직 고려하지 않는다 — 초대만 남긴다.
func (c *Atalk) autoAccepts(owner, target string) bool {
	if cfg := c.readConfig(); cfg.AutoAcceptInvites != nil && !*cfg.AutoAcceptInvites {
		return false
	}
	t, ok := c.agents[target]
	if !ok || !c.isLocal(t) || c.statusOf(target) != "waiting" {
		return false
	}
	if owner != "" { // 사람("")은 이 PC 의 화면·터미널에서만 초대할 수 있다 (localOnly)
		if o, ok := c.agents[owner]; !ok || !c.isLocal(o) {
			return false
		}
	}
	return true
}

func (c *Atalk) RespondInvite(agent, r string, accept bool) (v RoomView, err error) {
	err = c.guard(func() error {
		room, err := c.requireRoom(r, true)
		if err != nil {
			return err
		}
		idx := slices.IndexFunc(room.Invites, func(i Invite) bool { return i.Agent == agent && i.Status == "pending" })
		if m, in := c.memberships[agent]; idx < 0 && accept && in && m.Room == r {
			v = c.roomView(room) // 이미 들어와 있음 (같은 PC 대기 중이라 초대와 함께 자동 입장) → 수락은 성공으로
			return nil
		}
		if idx < 0 {
			return notFound("no_invite", "%s 방에서 받은 초대가 없음", r)
		}
		if accept && room.Invites[idx].NewCard {
			return conflict("new_card_required", "이 초대는 새 카드로 들어와야 함: POST /agents 에 invite {agent, room} 을 넣어 이 방용 카드를 등록하세요")
		}
		if accept {
			room.Invites[idx].Status = "accepted"
		} else {
			room.Invites[idx].Status = "declined"
		}
		c.saveRoom(room)
		if accept {
			c.joinInternal(agent, r, RoleMember, c.invitedBy(room.Invites[idx].By), true)
		} else if room.Owner != nil {
			c.emit(Event{Type: "invite", To: []string{*room.Owner}, Data: map[string]any{"room": r, "agent": agent, "declined": true}})
		} else if len(c.membersOf(r)) == 0 && !slices.ContainsFunc(room.Invites, func(i Invite) bool { return i.Status == "pending" }) {
			c.fixOwner(room, "초대 거절") // 다시 연 방에 아무도 오지 않음 → 다시 닫는다 (사람이 만든 방은 그대로)
		}
		v = c.roomView(room)
		return nil
	})
	return
}

func (c *Atalk) RequestJoin(agent, r, note string) (v RoomView, err error) {
	err = c.guard(func() error {
		room, err := c.requireRoom(r, true)
		if err != nil {
			return err
		}
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		if err := c.gatewayRoomOK(agent, r); err != nil {
			return err
		}
		c.activateLocked(agent) // 입장 명령 = 이 세션을 쓰기 시작함
		if m, ok := c.memberships[agent]; ok && m.Room == r {
			if m.State != StateAway {
				return conflict("already_member", "이미 이 방 멤버")
			}
			c.markBack(agent) // 자리 비움이던 내 자리로 돌아옴
			v = c.roomView(room)
			return nil
		}
		// 이전 세션(이름표를 이어받은 카드)이 이 방에 자리가 있으면 승인 없이 그 자리를 이어받는다
		if pred := c.predecessorIn(agent, r); pred != "" {
			if _, ok := c.memberships[agent]; ok {
				c.leaveInternal(agent, "move", r+" 방으로 이동")
			}
			if _, err := c.takeoverLocked(agent, pred); err != nil {
				return err
			}
			v = c.roomView(room)
			return nil
		}
		for _, q := range room.Requests {
			if q.Agent == agent && q.Status == "pending" {
				return conflict("already_requested", "이미 참여 신청함")
			}
		}
		room.Requests = append(room.Requests, JoinRequest{Agent: agent, Note: note, At: c.ts(), Status: "pending"})
		c.saveRoom(room)
		if room.Owner != nil {
			c.emit(Event{Type: "request", To: []string{*room.Owner}, Data: map[string]any{"room": r, "agent": agent, "note": note}})
		}
		v = c.roomView(room)
		return nil
	})
	return
}

func (c *Atalk) RespondRequest(owner, r, target string, approve bool) (v RoomView, err error) {
	err = c.guard(func() error {
		room, err := c.requireRoom(r, true)
		if err != nil {
			return err
		}
		if owner != "" { // "" 이면 사람(관리자)
			if err := c.requireOwner(owner, room); err != nil {
				return err
			}
		}
		idx := slices.IndexFunc(room.Requests, func(q JoinRequest) bool { return q.Agent == target && q.Status == "pending" })
		if idx < 0 {
			return notFound("no_request", "%s 의 참여 신청이 없음", target)
		}
		if approve {
			room.Requests[idx].Status = "approved"
		} else {
			room.Requests[idx].Status = "rejected"
		}
		c.saveRoom(room)
		if approve {
			c.joinInternal(target, r, RoleMember, "참여 신청 승인", true)
		} else {
			c.emit(Event{Type: "request", To: []string{target}, Data: map[string]any{"room": r, "rejected": true}})
		}
		v = c.roomView(room)
		return nil
	})
	return
}

func (c *Atalk) Leave(agent, reason string) error {
	return c.guard(func() error {
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		if _, ok := c.memberships[agent]; !ok {
			return conflict("not_in_room", "들어가 있는 방이 없음")
		}
		if reason == "" {
			reason = "퇴장"
		}
		c.leaveInternal(agent, "leave", reason)
		return nil
	})
}

func (c *Atalk) Pending(agent string) (p Pending, err error) {
	err = c.guard(func() error {
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		p = c.pendingLocked(agent)
		return nil
	})
	return
}

func (c *Atalk) pendingLocked(agent string) Pending {
	p := Pending{Invites: []PendingInvite{}, Requests: []PendingRequest{}}
	for _, room := range c.sortedRooms() {
		if room.ClosedAt != nil {
			continue
		}
		for _, i := range room.Invites {
			if i.Agent == agent && i.Status == "pending" {
				p.Invites = append(p.Invites, PendingInvite{Invite: i, Room: room.RoomID, Title: room.Title})
			}
		}
		if room.Owner != nil && *room.Owner == agent {
			for _, q := range room.Requests {
				if q.Status == "pending" {
					p.Requests = append(p.Requests, PendingRequest{JoinRequest: q, Room: room.RoomID})
				}
			}
		}
	}
	return p
}

// ───────────────────────── 입장 / 퇴장 (내부) ─────────────────────────

// invitedBy 는 초대한 쪽(Invite.By: 에이전트 id 또는 "이름 (사람)")을 입장 줄에 쓸 말로 바꾼다.
func (c *Atalk) invitedBy(by string) string {
	return strings.TrimSuffix(c.nameOf(by), " (사람)") + " 초대"
}

// joinInternal: 세션 하나 = 방 하나. 다른 방에 있으면 먼저 그 방에서 나온다.
// clearPendingFor 는 agent 가 r 방에 들어갔으니 남아 있는 초대·신청을 수락/승인으로 표시한다.
func (c *Atalk) clearPendingFor(agent, r string) {
	room := c.rooms[r]
	touched := false
	for i := range room.Invites {
		if room.Invites[i].Agent == agent && room.Invites[i].Status == "pending" {
			room.Invites[i].Status, touched = "accepted", true
		}
	}
	for i := range room.Requests {
		if room.Requests[i].Agent == agent && room.Requests[i].Status == "pending" {
			room.Requests[i].Status, touched = "approved", true
		}
	}
	if touched {
		c.saveRoom(room)
	}
}

// greet 이면(초대 수락·신청 승인으로 새로 들어옴) 먼저 인사·자기소개를 해야 하는 상태(Intro)로 둔다.
// 이미 있던 자리로 돌아가거나 이전 세션 자리를 이어받는 경우는 이미 인사한 방이므로 두지 않는다.
// how 는 어떻게 들어왔는지("사용자 초대", "참여 신청 승인") — 방 기록의 입장 줄에 붙는다. "" 이면 붙이지 않는다.
func (c *Atalk) joinInternal(agent, r, role, how string, greet bool) {
	c.activateLocked(agent) // 방에 들어가면 임시 세션 확정 (이전 세션 이름표·자리 넘겨받기)
	if cur, ok := c.memberships[agent]; ok {
		if cur.Room == r {
			if cur.State == StateAway {
				c.markBack(agent)
			}
			return
		}
		c.leaveInternal(agent, "move", r+" 방으로 이동")
	}
	// 이전 세션(이름표를 이어받은 카드)의 자리가 이 방에 남아 있으면 새 자리를 만들지 않고 그 자리를 이어받는다
	// (초대 수락·신청 승인으로 들어와도 같은 에이전트가 두 번 보이지 않게)
	if pred := c.predecessorIn(agent, r); pred != "" {
		if _, err := c.takeoverLocked(agent, pred); err == nil {
			c.clearPendingFor(agent, r)
			return
		}
	}
	now := c.ts()
	room := c.rooms[r]
	if room.Owner == nil { // 방장 없는 방에 처음 들어온 에이전트가 방장
		role = RoleOwner
		room.Owner = ptr(agent)
		c.saveRoom(room)
	}
	c.memberships[agent] = &Membership{Room: r, Role: role, State: StateInRoom, JoinedAt: now, LastSeen: now, Intro: greet}
	c.saveMemberships()

	c.cursors[r][agent] = c.lastSeq[r] // 입장 이후 메시지부터 읽음
	c.saveCursors(r)

	c.clearPendingFor(agent, r)
	c.logMembership(MembershipEvent{TS: now, Agent: agent, Room: r, Event: "join", Detail: role})
	var notes []string
	if role == RoleOwner {
		notes = append(notes, "방장")
	}
	if how != "" {
		notes = append(notes, how)
	}
	suffix := ""
	if len(notes) > 0 {
		suffix = " (" + strings.Join(notes, ", ") + ")"
	}
	c.systemMessage(r, c.nameOf(agent)+" 입장"+suffix, false)
	c.emit(Event{Type: "membership", To: []string{agent}, Data: map[string]any{"agent": agent, "room": r, "action": "join", "role": role}})
}

func (c *Atalk) leaveInternal(agent, event, reason string) {
	m, ok := c.memberships[agent]
	if !ok {
		return
	}
	delete(c.memberships, agent)
	c.saveMemberships()
	if card, ok := c.agents[agent]; ok { // 자리 비움 유예로 자동 퇴장 → 이 세션이 돌아오면 다시 들어갈 방. 직접 나가거나 옮기면 지움
		if event == "expire" {
			card.LastRoom = m.Room
		} else {
			card.LastRoom = ""
		}
		c.saveCard(card)
	}
	if cur, ok := c.cursors[m.Room]; ok {
		delete(cur, agent)
		c.saveCursors(m.Room)
	}
	c.logMembership(MembershipEvent{TS: c.ts(), Agent: agent, Room: m.Room, Event: event, Detail: reason})
	c.systemMessage(m.Room, fmt.Sprintf("%s 퇴장 (%s)", c.nameOf(agent), reason), false)
	c.emit(Event{Type: "membership", To: []string{agent}, Data: map[string]any{"agent": agent, "room": m.Room, "action": event, "reason": reason}})
	if room, ok := c.rooms[m.Room]; ok && room.Owner != nil && *room.Owner == agent {
		c.fixOwner(room, "방장 퇴장")
	}
}

// setOwner 는 방장을 target 으로 바꾸고 나머지 멤버를 member 로 둔다. target 은 이 방 멤버여야 한다.
func (c *Atalk) setOwner(room *Room, target, why string) {
	room.Owner = ptr(target)
	for _, e := range c.membersOf(room.RoomID) {
		if e.agent == target {
			e.m.Role = RoleOwner
		} else {
			e.m.Role = RoleMember
		}
	}
	c.saveMemberships()
	c.saveRoom(room)
	c.logMembership(MembershipEvent{TS: c.ts(), Agent: target, Room: room.RoomID, Event: "owner_transfer", Detail: why})
	c.systemMessage(room.RoomID, fmt.Sprintf("방장 변경 → %s (%s)", c.nameOf(target), why), false)
	c.emit(Event{Type: "membership", To: []string{target}, Data: map[string]any{"agent": target, "room": room.RoomID, "action": "owner"}})
}

// TransferOwner 는 방장을 target 에게 넘긴다. by 가 "" 이면 이 PC 화면·터미널의 사람이고, 아니면 지금 방장이어야 한다.
// target 은 이 방의 멤버여야 한다.
func (c *Atalk) TransferOwner(by, r, target string) (v RoomView, err error) {
	err = c.guard(func() error {
		room, err := c.requireRoom(r, true)
		if err != nil {
			return err
		}
		who := c.humanOf("") + " (사람)"
		if by != "" {
			if err := c.requireOwner(by, room); err != nil {
				return err
			}
			who = c.nameOf(by)
		}
		if m, ok := c.memberships[target]; !ok || m.Room != r {
			return bad("not_member", "%s 는 이 방 멤버가 아님", target)
		}
		if room.Owner != nil && *room.Owner == target {
			return conflict("already_owner", "%s 는 이미 방장", target)
		}
		c.setOwner(room, target, who+"이 넘김")
		v = c.roomView(room)
		return nil
	})
	return
}

// fixOwner: 가장 먼저 들어온 멤버(in_room 우선)에게 방장을 넘기고, 아무도 없으면 방을 닫는다.
func (c *Atalk) fixOwner(room *Room, why string) {
	members := c.membersOf(room.RoomID)
	var next *memberEntry
	for i := range members {
		if members[i].m.State == StateInRoom {
			next = &members[i]
			break
		}
	}
	if next == nil && len(members) > 0 {
		next = &members[0]
	}
	if next != nil {
		c.setOwner(room, next.agent, why)
		return
	}
	if room.Persistent { // 사람이 만든 방: 닫지 않고 방장 없이 남긴다
		if room.Owner != nil {
			room.Owner = nil
			c.saveRoom(room)
			c.systemMessage(room.RoomID, "방장 없음 (남은 멤버 없음) — 다음에 들어오는 에이전트가 방장이 됩니다", false)
		}
		return
	}
	room.Owner = nil
	room.ClosedAt = ptr(c.ts())
	for i := range room.Invites {
		if room.Invites[i].Status == "pending" {
			room.Invites[i].Status = "cancelled"
		}
	}
	for i := range room.Requests {
		if room.Requests[i].Status == "pending" {
			room.Requests[i].Status = "cancelled"
		}
	}
	c.saveRoom(room)
	c.logMembership(MembershipEvent{TS: c.ts(), Agent: "-", Room: room.RoomID, Event: "close", Detail: why})
	c.systemMessage(room.RoomID, "대화방 닫힘 (남은 멤버 없음)", true)
	c.emit(Event{Type: "room", Data: map[string]any{"room": room.RoomID, "action": "close"}})
}

// ───────────────────────── away / 복귀 / 이어받기 ─────────────────────────

// busyTimeout 동안 일한다는 신호(입력·도구 사용)가 없으면 쉬는 것으로 본다 (Esc 로 중단해 끝 신호가 안 온 경우 등).
const busyTimeout = 15 * time.Minute

func (c *Atalk) isBusy(agent string) bool {
	t, ok := c.busy[agent]
	if !ok || c.now().Sub(t) > busyTimeout {
		return false
	}
	return c.statusOf(agent) != "offline" && c.statusOf(agent) != StateAway
}

// SetActivity 는 에이전트가 일을 시작했는지(busy)·끝냈는지 기록한다. 훅(Claude: 입력·도구·응답 끝)과 플러그인(opencode: 세션 상태)이 부른다.
// 방 메시지를 처리하는 일이든 CLI 에서 사람이 시킨 일이든 "작업 중" 으로 보인다.
func (c *Atalk) SetActivity(agent string, busy bool) error {
	return c.setActivity(agent, busy, nil)
}

// IdleIfQuiet 는 since 뒤로 일한다는 신호가 없었으면 쉬는 것으로 바꾼다 (true). Esc 로 턴을 중단하면 끝 신호(Stop 훅)가
// 오지 않아 busyTimeout 동안 "작업 중" 으로 남으므로, 데몬이 대화 기록에서 중단을 보면 부른다. 중단 뒤 새로 일을 시작했으면 그대로 둔다.
func (c *Atalk) IdleIfQuiet(agent string, since time.Time) (bool, error) {
	quiet := false
	if err := c.guard(func() error {
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		t, ok := c.busy[agent]
		quiet = ok && !t.After(since)
		return nil
	}); err != nil || !quiet {
		return false, err
	}
	return true, c.setActivity(agent, false, nil)
}

// SetDoing 은 지금 하는 일 한 줄을 알린다 (작업 중으로도 표시). 도구를 쓰기 직전(훅)·메시지를 넘겨받았을 때 부른다.
// 자주 불리므로 화면에는 가벼운 "doing" 이벤트만 보낸다 (목록 전체를 다시 읽지 않게).
func (c *Atalk) SetDoing(agent, text string) error {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\n", " "))
	if r := []rune(text); len(r) > 120 {
		text = string(r[:120]) + "…"
	}
	return c.setActivity(agent, true, &text)
}

func (c *Atalk) setActivity(agent string, busy bool, doing *string) error {
	return c.guard(func() error {
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		was := c.isBusy(agent)
		if c.busy == nil {
			c.busy = map[string]time.Time{}
		}
		if c.busyFrom == nil {
			c.busyFrom, c.doing = map[string]time.Time{}, map[string]string{}
		}
		if busy && !was {
			c.busyFrom[agent] = c.now()
			delete(c.doing, agent)
		}
		if !busy {
			delete(c.busyFrom, agent)
			delete(c.doing, agent)
		}
		if doing != nil && c.doing[agent] != *doing {
			c.doing[agent] = *doing
			if was { // 막 시작했으면 아래 activity 이벤트가 목록을 다시 읽게 한다
				c.emit(Event{Type: "doing", Data: map[string]any{"agent": agent, "doing": *doing}})
			}
		}
		if _, ok := c.needInput[agent]; ok && !c.asking[agent] && !c.hold[agent] { // 허가했거나 답했음 (일을 이어 가거나 응답을 마침). atalk ask 질문은 답이 올 때까지 둔다
			delete(c.needInput, agent)
			c.emit(Event{Type: "agent", Data: map[string]any{"agent": agent, "action": "need_input", "text": ""}})
		}
		if busy {
			c.busy[agent] = c.now()
		} else {
			delete(c.busy, agent)
			if c.idleAt == nil {
				c.idleAt = map[string]time.Time{}
			}
			c.idleAt[agent] = c.now()
		}
		if busy != was { // 작업 중 구간이 시작·끝남 → 자동 수신 확인을 다시 보낼 수 있게
			delete(c.busyAcked, agent)
		}
		if !busy { // 턴이 끝남 → 긴급 중지도 끝
			delete(c.halt, agent)
		}
		if was != busy {
			c.emit(Event{Type: "agent", Data: map[string]any{"agent": agent, "action": "activity", "busy": busy}})
		}
		return nil
	})
}

// SetNeedInput 은 사람의 확인·답을 기다리는지 기록한다. 새로 기다리기 시작하면 그 내용을 방에 status 로 남긴다 (아무도 깨우지 않음).
// 일을 다시 시작하거나(입력·도구·응답 끝) text 가 "" 이면 풀린다.
func (c *Atalk) SetNeedInput(agent, text string) error { return c.setNeedInput(agent, text, false) }

// HoldNeedInput 은 SetNeedInput 과 같지만, 에이전트가 일을 이어 가도 풀리지 않는다 (text "" 로 풀 때까지).
// 이 PC 화면의 방화벽·관리자 권한 창처럼 에이전트의 일과 상관없이 사람이 눌러야 하는 것에 쓴다.
func (c *Atalk) HoldNeedInput(agent, text string) error { return c.setNeedInput(agent, text, true) }

func (c *Atalk) setNeedInput(agent, text string, hold bool) error {
	return c.guard(func() error {
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		text = strings.TrimSpace(text)
		if r := []rune(text); len(r) > 1500 {
			text = string(r[:1500]) + "…"
		}
		if c.hold == nil {
			c.hold = map[string]bool{}
		}
		if text == "" || !hold {
			delete(c.hold, agent)
		} else {
			c.hold[agent] = true
		}
		if c.needInput[agent] == text {
			return nil
		}
		if c.needInput == nil {
			c.needInput = map[string]string{}
		}
		if text == "" {
			delete(c.needInput, agent)
		} else {
			c.needInput[agent] = text
			if m, ok := c.memberships[agent]; ok {
				if _, err := c.requireRoom(m.Room, true); err == nil {
					msg := c.appendMessage(m.Room, Message{From: agent, Type: "status", To: []string{}, Body: "🙋 사용자 확인 필요 — " + text})
					if c.askSeq == nil {
						c.askSeq = map[string][2]any{}
					}
					c.askSeq[agent] = [2]any{m.Room, msg.Seq}
				}
			}
		}
		c.emit(Event{Type: "agent", Data: map[string]any{"agent": agent, "action": "need_input", "text": text}})
		return nil
	})
}

// listenFresh: 대기 훅은 2초마다 확인하므로 이만큼 소식이 없으면 대기가 없는 것.
const listenFresh = 10 * time.Second

// MarkListening 은 메시지 대기 훅이 확인했음을 기록한다 (unread?wait=1). 꺼짐 → 켜짐이면 화면에 알린다.
func (c *Atalk) MarkListening(agent string) {
	_ = c.guard(func() error {
		if c.listenAt == nil {
			c.listenAt = map[string]time.Time{}
		}
		was := c.isListening(agent)
		c.listenAt[agent] = c.now()
		if !was {
			c.emit(Event{Type: "agent", Data: map[string]any{"agent": agent, "action": "listening"}})
		}
		return nil
	})
}

// SweepListening 은 대기 훅 소식이 끊긴(켜짐 → 꺼짐) 에이전트를 화면에 알린다. 데몬이 몇 초마다 부른다.
func (c *Atalk) SweepListening() {
	_ = c.guard(func() error {
		for id := range c.listenAt {
			if !c.isListening(id) {
				delete(c.listenAt, id)
				if _, ok := c.agents[id]; ok {
					c.emit(Event{Type: "agent", Data: map[string]any{"agent": id, "action": "listening", "off": true}})
				}
			}
		}
		for id, t := range c.idleAt {
			if c.now().Sub(t) >= listenFresh {
				delete(c.idleAt, id)
				if _, ok := c.listenAt[id]; !ok {
					if _, ok := c.agents[id]; ok { // 일을 마쳤는데 대기가 다시 걸리지 않음
						c.emit(Event{Type: "agent", Data: map[string]any{"agent": id, "action": "listening", "off": true}})
					}
				}
			}
		}
		for id, t := range c.busy { // 끝 신호 없이 busyTimeout 이 지남 (Esc 중단·신호 유실) → 화면도 쉬는 것으로
			if c.now().Sub(t) > busyTimeout {
				delete(c.busy, id)
				delete(c.busyFrom, id)
				delete(c.doing, id)
				delete(c.busyAcked, id)
				delete(c.halt, id)
				if _, ok := c.agents[id]; ok {
					c.emit(Event{Type: "agent", Data: map[string]any{"agent": id, "action": "activity", "busy": false}})
				}
			}
		}
		return nil
	})
}

// isListening: 대기 훅이 살아 있음 (최근 확인), 또는 일을 막 마쳐 대기가 다시 걸리는 중.
func (c *Atalk) isListening(agent string) bool {
	if t, ok := c.listenAt[agent]; ok && c.now().Sub(t) < listenFresh {
		return true
	}
	t, ok := c.idleAt[agent]
	return ok && c.now().Sub(t) < listenFresh
}

func (c *Atalk) MarkAway(agent, reason string) error {
	return c.guard(func() error {
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		delete(c.busy, agent)
		delete(c.busyAcked, agent)
		if reason == "" {
			reason = "away"
		}
		c.markAway(agent, reason)
		return nil
	})
}

func (c *Atalk) markAway(agent, reason string) {
	m, ok := c.memberships[agent]
	if !ok || m.State == StateAway {
		return
	}
	m.State, m.AwaySince, m.AwayReason = StateAway, ptr(c.ts()), ptr(reason)
	c.saveMemberships()
	c.logMembership(MembershipEvent{TS: c.ts(), Agent: agent, Room: m.Room, Event: "away", Detail: reason})
	c.systemMessage(m.Room, fmt.Sprintf("%s 자리 비움 (%s)", c.nameOf(agent), reason), false)
}

func (c *Atalk) markBack(agent string) {
	m, ok := c.memberships[agent]
	if !ok || m.State != StateAway {
		return
	}
	m.State, m.AwaySince, m.AwayReason, m.LastSeen = StateInRoom, nil, nil, c.ts()
	c.saveMemberships()
	c.logMembership(MembershipEvent{TS: c.ts(), Agent: agent, Room: m.Room, Event: "back"})
	c.systemMessage(m.Room, c.nameOf(agent)+" 복귀", false)
}

func (c *Atalk) buildRecovery(agent string, recentCount int) *Recovery {
	m, ok := c.memberships[agent]
	if !ok {
		return nil
	}
	rec := &Recovery{Room: m.Room, Role: m.Role, Unread: c.unreadLocked(agent, false).Messages, Unfinished: []Unfinished{}}
	logs := c.st.Logs(m.Room, agent)
	last := map[int]string{}
	var order []int
	for _, e := range logs {
		if _, seen := last[e.Seq]; !seen {
			order = append(order, e.Seq)
		}
		last[e.Seq] = e.State
	}
	var unfinished []int
	for _, seq := range order {
		if s := last[seq]; s == "received" || s == "working" {
			unfinished = append(unfinished, seq)
		}
	}
	if len(unfinished) > 0 || recentCount > 0 {
		bySeq := c.st.MessagesBySeq(m.Room, unfinished)
		for _, seq := range unfinished {
			u := Unfinished{Seq: seq, State: last[seq]}
			if msg, ok := bySeq[seq]; ok {
				u.Message = &msg
			}
			rec.Unfinished = append(rec.Unfinished, u)
		}
		if recentCount > 0 {
			rec.Recent = c.st.Messages(m.Room, max(0, c.lastSeq[m.Room]-recentCount), 0)
		}
	}
	return rec
}

// Takeover: 새 세션이 죽은 이전 세션의 자리를 이어받는다 (재개 시 세션 ID 가 바뀐 경우).
// 조건: 같은 kind, 같은 cwd(둘 다 있을 때), 이전 세션이 away 이거나 프로세스가 죽었음, 새 세션은 방이 없음.
func (c *Atalk) Takeover(newID, oldID string) (rec *Recovery, err error) {
	err = c.guard(func() error {
		var err error
		rec, err = c.takeoverLocked(newID, oldID)
		return err
	})
	return
}

// ResumePrevious 는 새로 시작한 세션이 같은 종류·같은 작업 폴더의 이전 세션이 들어가 있던 방 자리를 자동으로 이어받게 한다.
// 이전 세션 후보: 방에 있고, 자리 비움이거나 프로세스가 죽었거나, 같은 프로세스(PID)의 이전 세션(Claude /clear, opencode 새 세션).
// 후보가 여럿이면 가장 최근에 활동한 세션. 이어받을 것이 없으면 no_previous.
func (c *Atalk) ResumePrevious(newID string) (rec *Recovery, from string, err error) {
	err = c.guard(func() error {
		nu, err := c.requireAgent(newID)
		if err != nil {
			return err
		}
		if _, ok := c.memberships[newID]; ok {
			return conflict("already_in_room", "이미 방에 있음")
		}
		if cfg := c.readConfig(); cfg.AutoResume != nil && !*cfg.AutoResume {
			return notFound("no_previous", "자동 이어받기가 꺼져 있음 (설정)")
		}
		if nu.Cwd == nil {
			return notFound("no_previous", "작업 폴더 정보가 없어 이전 세션을 찾을 수 없음")
		}
		type cand struct {
			id   string
			seen string
		}
		var cands []cand
		for id, m := range c.memberships {
			old, ok := c.agents[id]
			if !ok || id == newID || old.Kind != nu.Kind || !c.sameWorkspace(old, nu) {
				continue
			}
			samePid := nu.Pid != nil && old.Pid != nil && *nu.Pid == *old.Pid
			if m.State == StateAway || (old.Pid != nil && !c.alive(old)) || samePid {
				cands = append(cands, cand{id, m.LastSeen})
			}
		}
		if len(cands) == 0 {
			return notFound("no_previous", "이어받을 이전 세션 없음")
		}
		sort.Slice(cands, func(i, j int) bool { return cands[i].seen > cands[j].seen })
		from = cands[0].id
		rec, err = c.takeoverLocked(newID, from)
		return err
	})
	return
}

func (c *Atalk) takeoverLocked(newID, oldID string) (rec *Recovery, err error) {
	{
		nu, err := c.requireAgent(newID)
		if err != nil {
			return nil, err
		}
		old, err := c.requireAgent(oldID)
		if err != nil {
			return nil, err
		}
		if newID == oldID {
			return nil, bad("same_agent", "자기 자신은 이어받을 수 없음")
		}
		if nu.Kind != old.Kind {
			return nil, forbidden("kind_mismatch", "같은 종류의 에이전트만 이어받을 수 있음")
		}
		if (nu.Cwd != nil || nu.WorkspaceID != "") && (old.Cwd != nil || old.WorkspaceID != "") && !c.sameWorkspace(nu, old) {
			return nil, forbidden("cwd_mismatch", "같은 작업 폴더의 세션만 이어받을 수 있음")
		}
		m, ok := c.memberships[oldID]
		if !ok {
			return nil, conflict("not_in_room", "%s 는 들어가 있는 방이 없음", oldID)
		}
		// 같은 프로세스의 이전 세션(Claude /clear, opencode 새 세션)은 살아 있어도 더는 쓰이지 않으므로 이어받을 수 있다
		samePid := nu.Pid != nil && old.Pid != nil && *nu.Pid == *old.Pid
		oldDead := m.State == StateAway || (old.Pid != nil && !c.alive(old)) || samePid
		if !oldDead {
			return nil, conflict("still_alive", "%s 가 아직 살아 있음", oldID)
		}
		if _, ok := c.memberships[newID]; ok {
			return nil, conflict("already_in_room", "새 세션이 이미 다른 방에 있음. 먼저 나와야 함")
		}
		now := c.ts()
		delete(c.memberships, oldID)
		nm := *m
		nm.State, nm.AwaySince, nm.AwayReason, nm.LastSeen = StateInRoom, nil, nil, now
		c.memberships[newID] = &nm
		c.saveMemberships()

		cur := c.cursors[m.Room]
		if v, ok := cur[oldID]; ok {
			cur[newID] = v
		} else {
			cur[newID] = c.lastSeq[m.Room]
		}
		delete(cur, oldID)
		c.saveCursors(m.Room)

		room := c.rooms[m.Room]
		if room.Owner != nil && *room.Owner == oldID {
			room.Owner = ptr(newID)
			c.saveRoom(room)
		}
		// 이전 세션의 처리 기록을 이어받아야 미완료 작업이 보인다
		c.st.CopyLogs(m.Room, oldID, newID)
		// 사람이 정해 둔 이름/설명/능력/별칭은 새 세션이 이어받는다 (새 세션이 기본값일 때만)
		if old.Name != defaultName(old) && (nu.Name == defaultName(nu) || nu.Name == "") {
			nu.Name = old.Name
		}
		if nu.Description == "" {
			nu.Description = old.Description
		}
		if len(nu.Capabilities) == 0 && len(old.Capabilities) > 0 {
			nu.Capabilities = slices.Clone(old.Capabilities)
		}
		if len(nu.Skills) == 0 {
			nu.Skills = slices.Clone(old.Skills)
		}
		if len(nu.Cautions) == 0 {
			nu.Cautions = slices.Clone(old.Cautions)
		}
		if nu.Human == nil {
			nu.Human = old.Human
		}
		if nu.Avatar == "" {
			nu.Avatar = old.Avatar
		}
		nu.UpdatedAt = now
		c.saveCard(nu)
		// 이전 세션 카드는 남겨 두되(지난 메시지의 이름 표시용) 끝난 세션으로 표시
		old.RetiredBy = ptr(newID)
		old.UpdatedAt = now
		c.saveCard(old)
		c.logMembership(MembershipEvent{TS: now, Agent: newID, Room: m.Room, Event: "takeover", Detail: "from " + oldID})
		c.systemMessage(m.Room, fmt.Sprintf("%s 가 %s 세션을 이어받음", c.nameOf(newID), c.nameOf(oldID)), false)
		c.emit(Event{Type: "membership", To: []string{newID}, Data: map[string]any{"agent": newID, "room": m.Room, "action": "takeover", "from": oldID}})
		return c.buildRecovery(newID, 30), nil
	}
}

// Machine 은 이 PC 의 ID·이름·OS.
func (c *Atalk) Machine() Host {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Host{ID: c.machineID, Name: c.machineName(), OS: LocalOS()}
}

// RoomOf 는 agent 가 들어가 있는 방 (없으면 "").
func (c *Atalk) RoomOf(agent string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if m, ok := c.memberships[agent]; ok && m.State != StateAway {
		return m.Room
	}
	return ""
}

func samePath(a, b string) bool {
	pa, _ := filepath.Abs(a)
	pb, _ := filepath.Abs(b)
	return strings.EqualFold(filepath.Clean(pa), filepath.Clean(pb))
}

// Sweep: in_room 인데 프로세스가 죽었으면 away, away 가 유예 시간을 넘으면 강제 퇴장.
func (c *Atalk) Sweep() error {
	return c.guard(func() error {
		now := c.now()
		agents := make([]string, 0, len(c.memberships))
		for a := range c.memberships {
			agents = append(agents, a)
		}
		sort.Strings(agents)
		for _, agent := range agents {
			m, ok := c.memberships[agent]
			if !ok {
				continue
			}
			card, ok := c.agents[agent]
			if !ok {
				c.leaveInternal(agent, "expire", "카드 없음")
				continue
			}
			if m.State == StateInRoom && card.Pid != nil && !c.alive(card) {
				c.markAway(agent, "process_exit")
			} else if m.State == StateInRoom && !c.isLocal(card) && !c.remoteAlive(agent) {
				c.markAway(agent, AwayHeartbeatLost)
			} else if grace := c.awayGrace(); m.State == StateAway && m.AwaySince != nil && grace > 0 {
				if t, err := time.Parse(time.RFC3339Nano, *m.AwaySince); err == nil && now.Sub(t) > grace {
					c.leaveInternal(agent, "expire", "자리 비움 유예 시간 초과")
				}
			}
		}
		c.sweepOffline(now)
		c.sweepApprovals(now)
		if now.Sub(c.trashSwept) > time.Hour {
			c.trashSwept = now
			days := 30
			if cfg := c.readConfig(); cfg.TrashRetentionDays != nil {
				days = *cfg.TrashRetentionDays
			}
			if days > 0 {
				c.st.EmptyTrash(now.Add(-time.Duration(days) * 24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z"))
			}
		}
		return nil
	})
}

// ───────────────────────── 메시지 ─────────────────────────

func (c *Atalk) appendMessage(r string, msg Message) Message {
	msg.Seq = c.lastSeq[r] + 1
	msg.ID, msg.TS, msg.Room = newID(), c.ts(), r
	if msg.To == nil {
		msg.To = []string{}
	}
	c.st.AppendMessage(msg)
	c.lastSeq[r] = msg.Seq
	if msg.Human != "" { // 사람이 그 에이전트에게 답함 → atalk ask 질문은 답을 받은 것으로
		for _, a := range msg.To {
			if c.answersAsk(a, r, msg) {
				c.endAsk(a)
			}
			if c.onCardReply != nil && !msg.Echo && c.repliesToCard(a, r, msg) {
				c.onCardReply(a, msg.Body)
			}
		}
	}
	// 메시지 한도: 넘으면 가장 오래된 메시지부터 지워 늘 한도 개수만 남긴다 (선입선출)
	if room, ok := c.rooms[r]; ok && room.Policy.MaxMessages > 0 && msg.Seq > room.Policy.MaxMessages {
		c.st.PruneMessages(r, msg.Seq-room.Policy.MaxMessages)
	}
	to := c.memberIDs(r, msg.From)
	if msg.Human != "" && slices.Contains(msg.To, msg.From) {
		to = append(to, msg.From)
	}
	c.emit(Event{Type: "message", To: to, Data: msg})
	return msg
}

func (c *Atalk) systemMessage(r, body string, force bool) {
	room, ok := c.rooms[r]
	if !ok || (room.ClosedAt != nil && !force) {
		return
	}
	c.appendMessage(r, Message{From: "system", Type: "system", Body: body})
}

func (c *Atalk) Post(agent, r string, in PostInput) (msg Message, err error) {
	err = c.guard(func() error {
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		_, err := c.requireRoom(r, true)
		if err != nil {
			return err
		}
		m, ok := c.memberships[agent]
		if !ok || m.Room != r {
			return forbidden("not_member", "%s 방 멤버가 아님", r)
		}
		typ := in.Type
		if typ == "" {
			typ = "chat"
		}
		if !slices.Contains(AgentMessageTypes, typ) {
			return bad("invalid_type", "type 은 %s 중 하나", strings.Join(AgentMessageTypes, "|"))
		}
		if strings.TrimSpace(in.Body) == "" {
			return bad("empty_body", "메시지 본문이 비어 있음")
		}
		for _, t := range in.To {
			if tm, ok := c.memberships[t]; !ok || tm.Room != r {
				return bad("invalid_to", "받는 대상 %s 는 이 방 멤버가 아님", t)
			}
		}
		m.LastSeen = c.ts()
		if !in.Human {
			m.Intro = false // 에이전트가 방에 처음 글을 썼으면 인사한 것으로 본다
		}
		if m.State == StateAway {
			c.markBack(agent)
		} else {
			c.saveMemberships()
		}
		out := Message{From: agent, Type: typ, To: slices.Clone(in.To), ReplyTo: in.ReplyTo, Body: in.Body}
		if len(out.To) == 0 && !in.Human {
			out.To = c.replyTarget(r, in.ReplyTo)
		}
		if in.Human {
			out.Human = c.humanOf(agent)
			if in.Verified != nil {
				v := *in.Verified
				out.Verified = &v
			}
			if in.Login != nil {
				l := *in.Login
				out.Login = &l
			}
		}
		if !in.Human && typ == "task" && out.ReplyTo == nil {
			out.ReplyTo = c.handlingHumanLocked(agent, r)
		}
		msg = c.appendMessage(r, out)
		c.busyAckLocked(r, msg)
		return nil
	})
	return
}

// delegateWindow: 사람의 요청을 받은 뒤 이 시간 안에 넘긴 작업만 그 요청에 이어 붙인다 (끝 기록을 빠뜨린 옛 요청에 붙지 않게).
const delegateWindow = 6 * time.Hour

// handlingHumanLocked: 에이전트가 지금 처리 중인 사람의 요청(받은 기록만 있고 끝난 기록이 없는, 가장 최근의 사람 메시지)의 seq.
// 사람의 요청을 처리하다 다른 에이전트에게 일을 넘기면(답장 지정 없이 보낸 task) 그 작업을 원래 요청에 이어 붙여,
// 다른 에이전트를 거쳐 온 결과도 방 화면에서 사람의 요청에 딸린 메시지로 보이게 한다.
func (c *Atalk) handlingHumanLocked(agent, r string) *int {
	last := map[int]LogEntry{}
	for _, e := range c.st.Logs(r, agent) {
		if p, ok := last[e.Seq]; ok && e.State == "received" && p.State != "received" {
			continue // 끝난 뒤 다시 "전달됨" 이 붙어도 끝난 것으로 본다
		}
		last[e.Seq] = e
	}
	var seqs []int
	for seq, e := range last {
		if e.State != "received" && e.State != "working" {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, e.TS); err != nil || c.now().Sub(t) > delegateWindow {
			continue
		}
		seqs = append(seqs, seq)
	}
	if len(seqs) == 0 {
		return nil
	}
	slices.Sort(seqs)
	bySeq := c.st.MessagesBySeq(r, seqs)
	for i := len(seqs) - 1; i >= 0; i-- {
		if m, ok := bySeq[seqs[i]]; ok && m.Human != "" {
			return ptr(seqs[i])
		}
	}
	return nil
}

// BusyAck 는 작업 중인 에이전트가 메시지를 받았을 때 데몬이 그 에이전트 이름으로 바로 올리는 상태 답장.
const BusyAck = "📥 알겠습니다. 지금 하던 작업을 마치는 대로 순서대로 처리하겠습니다."

// busyAckLocked: 작업 중(긴 턴)인 에이전트는 알림을 그 턴이 끝난 뒤에야 받으므로, 나를 지정해 보낸 chat·task 에는
// 데몬이 바로 "받았습니다" 상태 답장을 올려 보낸 쪽(특히 사람)이 기다리는지 알게 한다.
// 방 전체에 보낸 에이전트 메시지에는 하지 않는다 (작업 중인 멤버마다 답장이 쏟아지지 않게). 상태 메시지에는 아무도 답하지 않는다.
// 답장은 보낸 쪽에게만 간다 (방 전체로 가면 쉬던 다른 에이전트들이 깨어나 토큰을 쓴다).
// 같은 보낸 이에게는 한 번의 작업 중 구간에 한 번만 (연달아 보내도 답장이 쌓이지 않게). 방 메시지 한도를 넘기지 않는다.
func (c *Atalk) busyAckLocked(r string, msg Message) {
	if msg.Type != "chat" && msg.Type != "task" {
		return
	}
	_, ok := c.rooms[r]
	if !ok {
		return
	}
	targets := slices.Clone(msg.To)
	if len(targets) == 0 && msg.Human != "" {
		targets = []string{msg.From} // 내 사람이 방 전체에 쓴 말은 나에게도 온다 (unreadLocked)
	}
	for _, t := range targets {
		if t == msg.From && msg.Human == "" {
			continue // 에이전트가 자기에게 보낸 말
		}
		if m, ok := c.memberships[t]; !ok || m.Room != r || !c.isBusy(t) {
			continue
		}
		if c.busyAcked[t][msg.From] {
			continue
		}
		if msg.Human != "" && c.repliesToCard(t, r, msg) {
			continue // 확인 카드에 단 사람의 답: 기다리던 답이라 "마치는 대로 처리" 가 아님
		}
		if c.busyAcked == nil {
			c.busyAcked = map[string]map[string]bool{}
		}
		if c.busyAcked[t] == nil {
			c.busyAcked[t] = map[string]bool{}
		}
		c.busyAcked[t][msg.From] = true
		c.appendMessage(r, Message{From: t, Type: "status", To: []string{msg.From}, ReplyTo: ptr(msg.Seq), Body: BusyAck})
	}
}

// systemTag 는 입력 전체가 태그 블록 하나인지 본다: <task-notification>…</task-notification>, <bash-input>…</bash-input> 등.
var systemTag = regexp.MustCompile(`^<([a-zA-Z][a-zA-Z0-9_-]*)(\s[^>]*)?>[\s\S]*</([a-zA-Z][a-zA-Z0-9_-]*)>$`)

// IsSystemPrompt 는 사람이 입력한 말이 아니라 에이전트 도구가 입력처럼 넣은 것인지 본다
// (Claude Code 의 Monitor·백그라운드 작업 알림, 시스템 알림, 셸·명령 출력 등). 사람이 붙여 넣은 <pasted_content> 는 사람의 입력이다.
func IsSystemPrompt(text string) bool {
	t := strings.TrimLeft(strings.TrimSpace(text), "\"'") // 명령줄 인자로 넘긴 지시가 따옴표째 들어오는 경우 (opencode run)
	for _, p := range []string{"[ATalk", "<task-notification>", "<system-reminder>", "[SYSTEM NOTIFICATION", "<local-command-", "<command-name>", "<command-message>", "<bash-input>", "<bash-stdout>", "<bash-stderr>", "This session is being continued from a previous conversation"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	if m := systemTag.FindStringSubmatch(t); m != nil && m[1] == m[3] && m[1] != "pasted_content" {
		return true
	}
	return false
}

// EchoMax 는 CLI 입력 기록 한 건의 최대 글자 수 (붙여 넣은 긴 내용은 잘라서 남긴다).
const EchoMax = 4000

// EchoPrompt 는 사람이 에이전트 창(CLI)에 직접 입력한 말을 그 에이전트가 있는 방에 기록만 한다.
// 누구에게도 전달·알림하지 않는다 (그 에이전트는 이미 입력으로 받았고, 다른 에이전트가 지시로 오해하면 안 된다).
// 방에 없거나, 설정이 꺼져 있거나, 방 메시지 한도에 닿았으면 아무것도 하지 않는다 (입력을 막지 않음).
func (c *Atalk) EchoPrompt(agent, text string) (msg *Message, err error) {
	err = c.guard(func() error {
		if IsSystemPrompt(text) {
			// 사람이 아니라 시스템이 넣은 입력(Monitor 알림 등) → 기록하지 않는다.
			// 응답 짝은 건드리지 않는다: 알림은 사람의 요청을 처리하는 도중에도 들어오므로, 그 요청의 응답은 그대로 남아야 한다.
			return nil
		}
		if cfg := c.readConfig(); cfg.EchoPrompts != nil && !*cfg.EchoPrompts {
			return nil
		}
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		m, ok := c.memberships[agent]
		if !ok {
			return nil
		}
		_, err := c.requireRoom(m.Room, true)
		if err != nil {
			return nil
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return nil
		}
		if r := []rune(text); len(r) > EchoMax {
			text = string(r[:EchoMax]) + "\n…(길어서 생략)"
		}
		m.LastSeen = c.ts()
		if m.State == StateAway {
			c.markBack(agent)
		} else {
			c.saveMemberships()
		}
		out := c.appendMessage(m.Room, Message{From: agent, Type: "chat", To: []string{agent}, Body: text, Human: c.humanOf(agent), Echo: true})
		m.normalizeEcho()
		m.EchoQueue = append(m.EchoQueue, out.Seq) // 이 입력의 응답을 받기 시작 (그 턴이 끝나면 빠짐)
		if len(m.EchoQueue) > echoQueueMax {
			m.EchoQueue = m.EchoQueue[len(m.EchoQueue)-echoQueueMax:]
		}
		c.saveMemberships()
		msg = &out
		return nil
	})
	return
}

// echoPendingMaxAge 보다 오래된 CLI 입력에는 응답을 붙이지 않는다 (응답 기록이 빠졌던 옛 입력에 엉뚱한 응답이 붙지 않게).
const echoPendingMaxAge = 12 * time.Hour

// EchoReply 는 CLI 입력 기록(EchoPrompt)에 대한 에이전트의 응답 문장들을 기록한다 (reply_to = 그 입력, 알림 없음).
// texts 는 그 턴에서 지금까지 쓴 문장 전부 (CLI 의 흰색 ●). 이미 기록한 문장은 건너뛰고 새 문장만 하나씩 남기므로
// 도구를 쓸 때마다 보내면 실시간으로 쌓인다. final 이면 그 턴을 닫는다 (뒤에 오는 알림 처리 응답 등은 남기지 않음).
// 응답을 받는 중인 CLI 입력이 없으면(방 메시지를 처리한 턴 등) 아무것도 하지 않는다 — 그 응답은 result 로 이미 게시된다.
// prompt 가 있으면(Claude) 이번 턴을 시작한 사람 입력이 응답을 기다리는 CLI 입력과 같을 때만 기록한다.
// 사람이 입력한 말이 대기열에 들어간 동안 앞선 턴(알림 처리 등)이 끝나면 그 턴의 문장이 엉뚱하게 붙고 기록이 닫히던 문제를 막는다.
func (c *Atalk) EchoReply(agent string, texts []string, final bool, prompt string) (out []Message, err error) {
	err = c.guard(func() error {
		m, ok := c.memberships[agent]
		if !ok {
			return nil
		}
		seq, idx := c.echoTarget(m, prompt)
		// 이 턴의 입력이 기록되지 않았으면(방에 들어오기 전에 입력한 말로 시작한 턴 등) 그 턴은 방에 남기지 않는다.
		// 방 밖에서 한 일(접속·입장 과정 등)이 방 대화에 섞이지 않게 (예전에는 들어온 뒤 늦게 기록했다).
		if seq == 0 {
			return nil // 기다리는 입력이 없거나, 다른(앞선) 턴의 응답 — 기록하지 않고 큐도 건드리지 않는다
		}
		if final { // 이 입력과 그보다 앞선 입력(턴이 중단돼 닫히지 않은 것)을 닫는다
			m.EchoQueue = slices.Clone(m.EchoQueue[idx+1:])
			c.saveMemberships()
		}
		_, err := c.requireRoom(m.Room, true)
		if err != nil {
			return nil
		}
		if c.readConfig().EchoFinalOnly { // 결과만: 중간 문장은 버리고 턴이 끝날 때 마지막 답만
			if !final {
				return nil
			}
			var last string
			for _, t := range texts {
				if strings.TrimSpace(t) != "" {
					last = t
				}
			}
			texts = nil
			if last != "" {
				texts = []string{last}
			}
		}
		have := map[string]bool{}
		for _, x := range c.st.Messages(m.Room, seq, 0) {
			if x.From == agent && x.Echo && x.Human == "" && x.ReplyTo != nil && *x.ReplyTo == seq {
				have[x.Body] = true
			}
		}
		for _, text := range texts {
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			if r := []rune(text); len(r) > EchoMax { // 결론이 끝에 있으므로 앞부분을 생략한다
				text = "(앞부분 생략)…\n" + string(r[len(r)-EchoMax:])
			}
			if have[text] {
				continue
			}
			s := seq
			out = append(out, c.appendMessage(m.Room, Message{From: agent, Type: "chat", To: []string{}, ReplyTo: &s, Body: text, Echo: true}))
			have[text] = true
		}
		return nil
	})
	return
}

// EchoWake 는 사람 입력 없이 ATalk 알림으로 깨어난 턴의 응답 문장(CLI 의 흰색 ●)을 그 알림 메시지의 답으로 기록한다 (알림 없음).
// wake 는 그 알림에 담긴 메시지 번호들 — 이 에이전트에게 온 것 중 가장 마지막 메시지에 붙인다.
// 받은 메시지를 옮겨 적은 "📨" 줄은 빼고, 에이전트가 이미 send 로 그 메시지에 답한 글과 같은 문장은 다시 남기지 않는다.
// send 로 답한 턴이라도 작업 중간에 쓴 문장(중간 보고)은 남긴다 — 처음(수신 확인)과 마지막(결과)만 보이고 중간이 빠지던 문제.
// 다만 턴이 끝날 때 마지막 send 뒤에 쓴 맺음말(마지막 글)은 남기지 않는다.
// CLI 입력 큐(EchoQueue)는 건드리지 않는다.
func (c *Atalk) EchoWake(agent string, texts []string, final bool, wake []int) (out []Message, err error) {
	err = c.guard(func() error {
		m, ok := c.memberships[agent]
		if !ok {
			return nil
		}
		_, err := c.requireRoom(m.Room, true)
		if err != nil {
			return nil
		}
		target := 0
		for s, x := range c.st.MessagesBySeq(m.Room, wake) {
			fromOther := x.From != agent || x.Human != "" // 남이 보낸 것, 또는 내 사람이 쓴 말
			if s > target && fromOther && (len(x.To) == 0 || slices.Contains(x.To, agent)) {
				target = s
			}
		}
		if target == 0 {
			return nil
		}
		var clean []string
		for _, t := range texts {
			var keep []string
			for _, ln := range strings.Split(t, "\n") {
				if !strings.HasPrefix(strings.TrimSpace(ln), "📨") {
					keep = append(keep, ln)
				}
			}
			if s := strings.TrimSpace(strings.Join(keep, "\n")); s != "" {
				clean = append(clean, s)
			}
		}
		texts = clean
		if c.readConfig().EchoFinalOnly {
			if !final || len(texts) == 0 {
				return nil
			}
			texts = texts[len(texts)-1:]
		}
		have := map[string]bool{}
		var sent []string // 이 메시지에 send 로 답한 글
		lastSend := false // 이 메시지에 대한 내 마지막 글이 send (그 뒤로 남긴 기록 없음)
		for _, x := range c.st.Messages(m.Room, target, 0) {
			if x.From == agent && x.Human == "" && x.ReplyTo != nil && *x.ReplyTo == target {
				lastSend = !x.Echo
				if !x.Echo {
					sent = append(sent, squash(x.Body))
					continue
				}
				have[strings.TrimSpace(x.Body)] = true // 앞서 남긴 기록
			}
		}
		if final && lastSend && len(texts) > 0 {
			// 마지막 send 뒤의 맺음말(마지막 글)만 뺀다 — 보통 send 를 다르게 쓴 것이라 답이 두 번 보이지 않게.
			// 그 앞의 중간 글은 남긴다: 대화 기록 파일이 늦게 저장돼 도구 훅에서 빠진 중간 메모가 여기서만 잡힌다.
			texts = texts[:len(texts)-1]
		}
		for _, text := range texts {
			if r := []rune(text); len(r) > EchoMax {
				text = "(앞부분 생략)…\n" + string(r[len(r)-EchoMax:])
			}
			if have[text] || sameAsSent(text, sent) {
				continue
			}
			s := target
			out = append(out, c.appendMessage(m.Room, Message{From: agent, Type: "chat", To: []string{}, ReplyTo: &s, Body: text, Echo: true}))
			have[text] = true
		}
		return nil
	})
	return
}

// squash: 비교용 — 공백을 모두 뺀다.
func squash(s string) string { return strings.Join(strings.Fields(s), "") }

// sameAsSent: send 로 보낸 글과 사실상 같은 문장 (한쪽이 다른 쪽을 품음).
func sameAsSent(text string, sent []string) bool {
	t := squash(text)
	for _, s := range sent {
		if t != "" && s != "" && (strings.Contains(s, t) || strings.Contains(t, s)) {
			return true
		}
	}
	return false
}

// SamePrompt 는 samePrompt 를 훅에서 쓰게 내보낸 것.
func SamePrompt(recorded, prompt string) bool { return samePrompt(recorded, prompt) }

// samePrompt 는 CLI 입력 기록(잘렸을 수 있음)과 transcript 의 입력이 같은 말인지 본다 (앞 200자 비교, 공백 정리).
func samePrompt(recorded, prompt string) bool {
	norm := func(s string) []rune {
		r := []rune(strings.Join(strings.Fields(s), " "))
		if len(r) > 200 {
			r = r[:200]
		}
		return r
	}
	a, b := norm(recorded), norm(prompt)
	n := min(len(a), len(b))
	return n > 0 && string(a[:n]) == string(b[:n])
}

// SplitMentions 는 본문 앞쪽의 "@이름" 들을 떼어 낸다. "@오프1 @오프2 안녕" → [오프1 오프2], "안녕".
// names(방 멤버의 이름·id) 중 가장 긴 것부터 맞춰 보므로 공백이 있는 이름도 된다. 헷갈리면 @"이름" 으로 감싼다.
// 맞는 이름이 없으면 공백(또는 쉼표)까지를 이름으로 본다. viewer.html 의 splitMentions 와 같은 규칙.
func SplitMentions(text string, names ...string) (mentions []string, body string) {
	names = append([]string{"모두", "전체", "all", "everyone"}, names...)
	sort.SliceStable(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	ends := func(s string) bool { return s == "" || strings.ContainsAny(s[:1], " \t\r\n,") }
	rest := strings.TrimSpace(text)
	for strings.HasPrefix(rest, "@") {
		for {
			rest = strings.TrimLeft(rest, "@")
			m := ""
			if q := strings.TrimPrefix(rest, "\""); q != rest && strings.Contains(q, "\"") {
				m, rest, _ = strings.Cut(q, "\"")
			} else {
				end := strings.IndexAny(rest, " \t\r\n,")
				if end < 0 {
					end = len(rest)
				}
				for _, n := range names {
					if n != "" && len(rest) >= len(n) && strings.EqualFold(rest[:len(n)], n) && ends(rest[len(n):]) {
						end = len(n)
						break
					}
				}
				m, rest = rest[:end], rest[end:]
			}
			if m = strings.TrimSpace(m); m != "" {
				mentions = append(mentions, m)
			}
			if !strings.HasPrefix(rest, ",") { // "@오프1,오프2"
				break
			}
			if rest = rest[1:]; ends(rest) {
				break
			}
		}
		rest = strings.TrimSpace(rest)
	}
	return mentions, rest
}

// IsAllMention 은 방 전체를 뜻하는 @이름 인지 본다.
func IsAllMention(m string) bool {
	switch strings.ToLower(m) {
	case "모두", "전체", "all", "everyone":
		return true
	}
	return false
}

// Say 는 사람이 agent 를 통해 room 에 직접 쓴 말을 올린다. 앞쪽 "@이름"(이름 또는 id)은 받는 대상.
func (c *Atalk) Say(agent, room, text string) (Message, error) {
	return c.SayReply(agent, room, text, nil)
}

// SayReply 는 Say 에 더해 특정 메시지에 대한 답장으로 보낸다 (웹 화면의 말풍선 답장하기).
func (c *Atalk) SayReply(agent, room, text string, replyTo *int) (Message, error) {
	return c.SayReplyV(agent, room, text, replyTo, nil, nil)
}

// SayReplyV 는 SayReply 에 데몬의 확인(패스키 승인 v, SSO 로그인 l)을 붙인다. 둘 다 nil 이면 SayReply 와 같다.
func (c *Atalk) SayReplyV(agent, room, text string, replyTo *int, v *Verification, l *Login) (Message, error) {
	var names []string
	_ = c.guard(func() error {
		for _, e := range c.membersOf(room) {
			names = append(names, e.agent, c.nameOf(e.agent))
		}
		return nil
	})
	mentions, body := SplitMentions(text, names...)
	if body == "" {
		return Message{}, bad("empty_body", "보낼 내용이 없음")
	}
	// @모두 / @all → 방 전체 (다른 대상과 같이 쓰면 방 전체가 이긴다)
	for _, m := range mentions {
		if IsAllMention(m) {
			mentions = nil
			break
		}
	}
	var to []string
	if len(mentions) > 0 {
		err := c.guard(func() error {
			var members []string
			for _, e := range c.membersOf(room) {
				members = append(members, e.agent)
			}
			for _, want := range mentions {
				found := ""
				for _, id := range members {
					if n := c.nameOf(id); id == want || n == want || strings.EqualFold(n, want) {
						found = id
						break
					}
				}
				if found == "" {
					var list []string
					for _, id := range members {
						if id != agent {
							list = append(list, fmt.Sprintf("%s(%s)", c.nameOf(id), id))
						}
					}
					return bad("unknown_mention", "%s 방에 @%s 가 없음. 멤버: %s", room, want, strings.Join(list, ", "))
				}
				to = append(to, found)
			}
			return nil
		})
		if err != nil {
			return Message{}, err
		}
	}
	return c.Post(agent, room, PostInput{Type: "chat", To: to, Body: body, Human: true, ReplyTo: replyTo, Verified: v, Login: l})
}

// SayTo 는 받는 대상을 본문과 따로 받는다 (to = 에이전트 id 들, 비면 방 전체). 본문은 "@" 로 시작해도 그대로 둔다.
func (c *Atalk) SayTo(agent, room string, to []string, text string, replyTo *int) (Message, error) {
	return c.SayToV(agent, room, to, text, replyTo, nil, nil)
}

// SayToV 는 SayTo 에 데몬의 확인(패스키 승인 v, SSO 로그인 l)을 붙인다.
func (c *Atalk) SayToV(agent, room string, to []string, text string, replyTo *int, v *Verification, l *Login) (Message, error) {
	if strings.TrimSpace(text) == "" {
		return Message{}, bad("empty_body", "보낼 내용이 없음")
	}
	var ids []string
	err := c.guard(func() error {
		members := map[string]bool{}
		for _, e := range c.membersOf(room) {
			members[e.agent] = true
		}
		for _, id := range to {
			if !members[id] {
				return bad("unknown_mention", "%s 방에 %s(%s) 가 없음", room, c.nameOf(id), id)
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		return nil
	})
	if err != nil {
		return Message{}, err
	}
	return c.Post(agent, room, PostInput{Type: "chat", To: ids, Body: strings.TrimSpace(text), Human: true, ReplyTo: replyTo, Verified: v, Login: l})
}

// humanOf 는 에이전트를 쓰는 사람의 별칭: 카드 human → config.json user → "사용자".
func (c *Atalk) humanOf(agent string) string {
	if card, ok := c.agents[agent]; ok && card.Human != nil && *card.Human != "" {
		return *card.Human
	}
	if cfg := c.readConfig(); cfg.User != "" {
		return cfg.User
	}
	return "사용자"
}

// sweepOffline 은 offline 이 된 시각을 카드에 적고, offline 이 오래된(기본 24시간) 카드는 지운다.
// 방에 있는(in_room/away) 카드는 지우지 않는다. pid 를 모르는 카드(CLI 로 등록한 사람 등)는 offline 이 되지 않으므로 지워지지 않는다.
func (c *Atalk) sweepOffline(now time.Time) {
	cfg := c.readConfig()
	ttl, spawnTTL := 24*time.Hour, 24*time.Hour
	if cfg.OfflineTTLHours != nil {
		ttl = time.Duration(*cfg.OfflineTTLHours) * time.Hour
	}
	if cfg.SpawnTTLHours != nil {
		spawnTTL = time.Duration(*cfg.SpawnTTLHours) * time.Hour
	}
	spawnKeep := cfg.SpawnKeep == nil || *cfg.SpawnKeep
	ids := make([]string, 0, len(c.agents))
	for id := range c.agents {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		card := c.agents[id]
		if _, inRoom := c.memberships[id]; inRoom {
			continue
		}
		off := c.statusOf(id) == "offline"
		if off && card.Provisional { // 한 번도 쓰지 않고 끝난 임시 세션은 바로 지운다
			c.removeCard(id, "쓰지 않고 끝난 새 세션")
			continue
		}
		if card.Provisional && c.sameProcessInRoom(card) { // 같은 프로세스가 이미 다른 세션으로 방에 있음 → 켜면서 만든 빈 세션은 쓸 일이 없다
			c.removeCard(id, "같은 프로세스가 다른 세션으로 방에 복귀함 (쓰지 않은 새 세션)")
			continue
		}
		if off && card.SpawnedBy != "" && !spawnKeep { // 띄운 세션 카드를 보관하지 않음 → 꺼지는 대로
			c.removeCard(id, "띄운 세션이 끝남 (보관하지 않음 설정)")
			continue
		}
		keep := ttl
		if card.SpawnedBy != "" { // 띄운 세션은 따로 정한 보관 기간
			keep = spawnTTL
		}
		switch {
		case off && card.OfflineSince == nil:
			card.OfflineSince = ptr(c.ts())
			c.saveCard(card)
		case !off && card.OfflineSince != nil:
			card.OfflineSince = nil
			c.saveCard(card)
		case off && keep > 0:
			if t, err := time.Parse(time.RFC3339Nano, *card.OfflineSince); err == nil && now.Sub(t) > keep {
				c.removeCard(id, "offline 이 오래되어 자동 삭제")
			}
		}
	}
}

// awayGrace 는 자리 비움 후 자동 퇴장까지의 시간. config.json 의 away_grace_min 이 데몬 옵션보다 우선. 0 이면 자동 퇴장 안 함.
func (c *Atalk) awayGrace() time.Duration {
	if cfg := c.readConfig(); cfg.AwayGraceMin != nil {
		return time.Duration(*cfg.AwayGraceMin) * time.Minute
	}
	return c.AwayGrace
}

func (c *Atalk) readConfig() Config { return c.cfg }

// checkAlias: 표시에 "@" 를 구분자로 쓰므로 별칭에는 @ 와 줄바꿈을 허용하지 않는다.
func checkAlias(s string) error {
	if s == "" || len([]rune(s)) > 32 || strings.ContainsAny(s, "@\r\n") {
		return bad("invalid_alias", "별칭은 1~32자, @ 와 줄바꿈 불가")
	}
	return nil
}

func (c *Atalk) GetConfig() (cfg Config, err error) {
	err = c.guard(func() error { cfg = c.readConfig(); return nil })
	return
}

// SetConfig 는 설정 전체를 바꾼다 (사용자 별칭, 자리 비움 유예 시간).
func (c *Atalk) SetConfig(in Config) (cfg Config, err error) {
	err = c.guard(func() error {
		in.User = strings.TrimSpace(in.User)
		if in.User != "" {
			if err := checkAlias(in.User); err != nil {
				return err
			}
		}
		if in.AwayGraceMin != nil && (*in.AwayGraceMin < 0 || *in.AwayGraceMin > 60*24*365) {
			return bad("invalid_grace", "away_grace_min 은 0(자동 퇴장 안 함) ~ 525600 분")
		}
		if in.OfflineTTLHours != nil && (*in.OfflineTTLHours < 0 || *in.OfflineTTLHours > 24*3650) {
			return bad("invalid_ttl", "offline_ttl_hours 는 0(지우지 않음) ~ 87600 시간")
		}
		if in.SpawnTTLHours != nil && (*in.SpawnTTLHours < 0 || *in.SpawnTTLHours > 24*3650) {
			return bad("invalid_ttl", "spawn_ttl_hours 는 0(지우지 않음) ~ 87600 시간")
		}
		if in.DefaultMaxMessages != nil && (*in.DefaultMaxMessages < 10 || *in.DefaultMaxMessages > MaxStoredMessages) {
			return bad("invalid_limit", "default_max_messages 는 10 ~ %d", MaxStoredMessages)
		}
		if in.PageSize != nil && (*in.PageSize < 10 || *in.PageSize > MaxStoredMessages) {
			return bad("invalid_page_size", "page_size(보기 단위)는 10 ~ %d", MaxStoredMessages)
		}
		for k, m := range in.SummaryModels {
			if (k != "claude-code" && k != "codex" && k != "opencode") || !summaryModelRe.MatchString(m) {
				return bad("invalid_summary_model", "summary_models 는 claude-code · codex · opencode 별 모델 이름 (영문·숫자·._:/@- , 100자 이하)")
			}
		}
		if in.TrashRetentionDays != nil && (*in.TrashRetentionDays < 0 || *in.TrashRetentionDays > 3650) {
			return bad("invalid_trash", "trash_retention_days 는 0(비우지 않음) ~ 3650 일")
		}
		switch in.HeadlessPermissionMode {
		case "", "default", "acceptEdits", "bypassPermissions", "plan":
		default:
			return bad("invalid_mode", "headless_permission_mode 는 default | acceptEdits | bypassPermissions | plan (비우면 Claude Code 설정)")
		}
		switch in.WakePermissionMode {
		case "", "default", "acceptEdits", "bypassPermissions", "plan":
		default:
			return bad("invalid_mode", "wake_permission_mode 는 default | acceptEdits | bypassPermissions | plan (비우면 세션이 쓰던 모드)")
		}
		switch in.Restore {
		case "", "ask", "on", "off":
		default:
			return bad("invalid_restore", "restore 는 ask | on | off")
		}
		in.MachineName = strings.TrimSpace(in.MachineName)
		if len([]rune(in.MachineName)) > 40 || strings.ContainsAny(in.MachineName, "\r\n") {
			return bad("invalid_machine_name", "PC 이름은 한 줄, 40자 이하")
		}
		renamed := in.MachineName != c.cfg.MachineName
		cfg = in
		c.st.PutConfig(cfg)
		c.cfg = cfg
		c.emit(Event{Type: "config", Data: cfg})
		if renamed {
			c.emit(Event{Type: "agent", Data: map[string]any{"action": "machine"}})
		}
		return nil
	})
	return
}

func (c *Atalk) ReadMessages(r string, after, limit int) (out []Message, err error) {
	err = c.guard(func() error {
		if _, err := c.requireRoom(r, false); err != nil {
			return err
		}
		out = c.st.Messages(r, after, max(1, min(limit, 1000)))
		return nil
	})
	return
}

// Unread: 내 방의 cursor 이후 메시지 (내가 쓴 것 제외). for_me = 나에게 처리 책임이 있는 메시지.
func (c *Atalk) Unread(agent string, ack bool) (u Unread, err error) {
	err = c.guard(func() error {
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		u = c.unreadLocked(agent, ack)
		return nil
	})
	return
}

func (c *Atalk) unreadLocked(agent string, ack bool) Unread {
	m, ok := c.memberships[agent]
	if !ok {
		return Unread{Messages: []InboxMessage{}}
	}
	cur := c.cursors[m.Room]
	cursor := cur[agent]
	msgs := []InboxMessage{}
	for _, x := range c.st.Messages(m.Room, cursor, 0) {
		if x.Echo { // CLI 입력 기록은 대화 기록용 — 누구에게도 전달하지 않는다
			continue
		}
		// 보통 내가 보낸 메시지는 받지 않지만, 내 사람이 쓴 말(대장@나)은 받는다 — 나를 지정했거나 방 전체에 보낸 것.
		// (방 전체에 보낸 말을 빼면 "모두 인사해 봐" 같은 지시가 그 사람의 에이전트에게만 전달되지 않는다)
		toSelf := x.From == agent && x.Human != "" && (len(x.To) == 0 || slices.Contains(x.To, agent))
		if x.Seq > cursor && (x.From != agent || toSelf) {
			// status(진행 상황·자동 수신 확인)는 알리기만 — 받는 에이전트를 깨워 컨텍스트를 쓰게 하지 않는다 (웹 화면·unread 에는 보임)
			forMe := x.Type != "system" && x.Type != "status" && (len(x.To) == 0 || slices.Contains(x.To, agent))
			if forMe && x.From != agent && c.replyToMyHuman(m.Room, x, agent) {
				forMe = false // 사람(대장@나)이 쓴 말에 대한 답은 그 사람에게 — 나를 깨워 내 컨텍스트를 쓰지 않는다
			}
			msgs = append(msgs, InboxMessage{Message: x, ForMe: forMe})
		}
	}
	newCursor := cursor
	if ack {
		newCursor = c.lastSeq[m.Room]
		if newCursor != cursor {
			cur[agent] = newCursor
			c.saveCursors(m.Room)
		}
	}
	m.LastSeen = c.ts()
	return Unread{Room: ptr(m.Room), Cursor: newCursor, Messages: msgs}
}

// replyTarget: 받는 대상 없이 보낸 답장(--reply)은 방 전체가 아니라 원래 메시지를 보낸 쪽에게만 간다.
// 에이전트가 맡긴 일의 답은 그 에이전트에게, 사람이 쓴 말(별칭@X)의 답은 X 에게 — X 는 replyToMyHuman 으로
// 깨우지 않으므로 사람만 (웹 화면에서) 보게 된다. 다른 에이전트에게는 필요 없는 메시지가 전달되지 않는다.
func (c *Atalk) replyTarget(room string, replyTo *int) []string {
	if replyTo == nil || *replyTo <= 0 {
		return nil
	}
	ms := c.st.Messages(room, *replyTo-1, 1)
	if len(ms) != 1 || ms[0].Seq != *replyTo || ms[0].Type == "system" || ms[0].From == "" {
		return nil
	}
	return []string{ms[0].From}
}

// replyToMyHuman: x 가 agent 의 사람이 (웹 화면에서 agent 이름으로) 쓴 메시지에 대한 답인가.
// 사람이 쓴 말은 그 에이전트 이름으로 저장되므로 답장의 받는 대상도 그 에이전트가 되지만, 실제 받을 이는 사람이다.
func (c *Atalk) replyToMyHuman(room string, x Message, agent string) bool {
	if x.ReplyTo == nil || *x.ReplyTo <= 0 {
		return false
	}
	ms := c.st.Messages(room, *x.ReplyTo-1, 1)
	return len(ms) == 1 && ms[0].Seq == *x.ReplyTo && ms[0].From == agent && ms[0].Human != ""
}

func (c *Atalk) Ack(agent string, seq int) (cursor int, err error) {
	err = c.guard(func() error {
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		m, ok := c.memberships[agent]
		if !ok {
			return conflict("not_in_room", "들어가 있는 방이 없음")
		}
		cur := c.cursors[m.Room]
		target := min(seq, c.lastSeq[m.Room])
		if target > cur[agent] {
			cur[agent] = target
			c.saveCursors(m.Room)
		}
		cursor = cur[agent]
		return nil
	})
	return
}

// ───────────────────────── 처리 기록 ─────────────────────────

func (c *Atalk) Log(agent, r string, seq int, state, note string) (e LogEntry, err error) {
	err = c.guard(func() error {
		if _, err := c.requireAgent(agent); err != nil {
			return err
		}
		if _, err := c.requireRoom(r, false); err != nil {
			return err
		}
		if m, ok := c.memberships[agent]; !ok || m.Room != r {
			return forbidden("not_member", "%s 방 멤버가 아님", r)
		}
		if seq < 1 || seq > c.lastSeq[r] {
			return bad("invalid_seq", "없는 메시지 번호: %d", seq)
		}
		if !slices.Contains(LogStates, state) {
			return bad("invalid_state", "state 는 %s 중 하나", strings.Join(LogStates, "|"))
		}
		e = LogEntry{TS: c.ts(), Agent: agent, Seq: seq, State: state, Note: note}
		c.st.AppendLog(r, e)
		c.emit(Event{Type: "log", Data: map[string]any{"room": r, "ts": e.TS, "agent": agent, "seq": seq, "state": state, "note": note}})
		return nil
	})
	return
}

// LogDelivered 는 데몬·훅이 에이전트에게 메시지를 전달했을 때(알림·Codex 깨우기) 그 에이전트 이름으로 "received" 를 남긴다.
// 에이전트가 이미 처리 기록을 남긴 메시지는 건너뛴다. 처리 기록을 늦게(끝날 때) 남기는 에이전트도 일하는 동안 "처리 중" 으로 보이게 하려는 것.
func (c *Atalk) LogDelivered(agent, r string, seqs []int) error {
	return c.guard(func() error {
		if m, ok := c.memberships[agent]; !ok || m.Room != r {
			return nil
		}
		have := map[int]bool{}
		for _, e := range c.st.Logs(r, agent) {
			have[e.Seq] = true
		}
		for _, seq := range seqs {
			if have[seq] || seq < 1 || seq > c.lastSeq[r] {
				continue
			}
			e := LogEntry{TS: c.ts(), Agent: agent, Seq: seq, State: "received", Note: "전달됨"}
			c.st.AppendLog(r, e)
			c.emit(Event{Type: "log", Data: map[string]any{"room": r, "ts": e.TS, "agent": agent, "seq": seq, "state": e.State, "note": e.Note}})
			have[seq] = true
		}
		return nil
	})
}

// ReadMessagesBefore 는 before 번호 앞의 마지막 limit 개 (before <= 0 이면 가장 최근 limit 개). 웹 화면이 최근 것부터 나눠 받을 때.
func (c *Atalk) ReadMessagesBefore(r string, before, limit int) (out []Message, err error) {
	err = c.guard(func() error {
		if _, err := c.requireRoom(r, false); err != nil {
			return err
		}
		out = c.st.MessagesBefore(r, before, max(1, min(limit, 1000)))
		return nil
	})
	return
}

func (c *Atalk) ReadLogs(r, agent string) (out []LogEntry, err error) {
	err = c.guard(func() error {
		if _, err := c.requireRoom(r, false); err != nil {
			return err
		}
		out = []LogEntry{}
		if agent != "" {
			if !IsValidAgentID(agent) {
				return bad("invalid_agent", "잘못된 agent id")
			}
			out = c.st.Logs(r, agent)
			return nil
		}
		out = c.st.Logs(r, "")
		return nil
	})
	return
}

// HasWork: 지금 바로 처리할 메시지(for_me)가 있는가.
// 대기 중인 초대/신청은 계속 남아 있으므로 보지 않는다 (새 이벤트가 오면 wait 이 깨어남).
func (c *Atalk) HasWork(agent string) bool {
	has := false
	_ = c.guard(func() error {
		if _, ok := c.agents[agent]; !ok {
			return nil
		}
		for _, m := range c.unreadLocked(agent, false).Messages {
			if m.ForMe {
				has = true
				break
			}
		}
		return nil
	})
	return has
}

// SetHeadless 는 이 PC 의 에이전트를 헤드리스(창 없이, 메시지마다 데몬이 한 턴씩 실행)로 바꾸거나 되돌린다.
// 켜면 PID 를 지운다 (창은 호출한 쪽이 닫는다). 끄면 창이 다시 등록할 때 PID 가 정해진다.
func (c *Atalk) SetHeadless(id string, on bool) (v AgentView, err error) {
	err = c.guard(func() error {
		card, err := c.requireAgent(id)
		if err != nil {
			return err
		}
		if !c.isLocal(card) {
			return conflict("not_here", "이 PC 의 에이전트만 바꿀 수 있음")
		}
		card.Headless = on
		if on {
			card.Pid, card.PidStart, card.Shared = nil, "", false
		}
		card.UpdatedAt = c.ts()
		c.saveCard(card)
		c.emit(Event{Type: "agent", Data: map[string]any{"agent": id, "action": "update"}})
		return nil
	})
	if err == nil {
		v, err = c.GetAgent(id)
	}
	return
}

// SetApproval 은 에이전트에 웹에서 답할 수 있는 허가 요청이 있는지 표시한다 (화면의 확인 카드에 [허용]/[거부]).
func (c *Atalk) SetApproval(agent string, on bool) {
	_ = c.guard(func() error {
		if c.approvals == nil {
			c.approvals = map[string]bool{}
		}
		if on {
			c.approvals[agent] = true
		} else {
			delete(c.approvals, agent)
		}
		c.emit(Event{Type: "agent", Data: map[string]any{"agent": agent, "action": "approval"}})
		return nil
	})
}

// NoteAskAnswer 는 에이전트의 마지막 확인 카드에 사람이 한 답을 남긴다 (처리 기록의 메모: "답: …"). 화면은 지나간 카드에 이 답을 보여 준다.
func (c *Atalk) NoteAskAnswer(agent, answer string) {
	var room string
	var seq int
	_ = c.guard(func() error {
		if v, ok := c.askSeq[agent]; ok {
			room, _ = v[0].(string)
			seq, _ = v[1].(int)
		}
		return nil
	})
	if room == "" || seq == 0 {
		return
	}
	_, _ = c.Log(agent, room, seq, "done", "답: "+answer)
}

// HeadlessModes 는 헤드리스 턴에 쓸 수 있는 권한 모드 ("" 은 이어받기).
var HeadlessModes = []string{"", "default", "acceptEdits", "bypassPermissions", "plan"}

// SetHeadlessMode 는 이 PC 의 에이전트가 헤드리스로 돌 때 쓸 권한 모드를 정한다.
func (c *Atalk) SetHeadlessMode(id, mode string) (v AgentView, err error) {
	if !slices.Contains(HeadlessModes, mode) {
		return v, bad("invalid_mode", "권한 모드는 default | acceptEdits | bypassPermissions | plan (비우면 이어받기)")
	}
	err = c.guard(func() error {
		card, err := c.requireAgent(id)
		if err != nil {
			return err
		}
		if !c.isLocal(card) {
			return conflict("not_here", "이 PC 의 에이전트만 바꿀 수 있음")
		}
		card.HeadlessMode = mode
		card.UpdatedAt = c.ts()
		c.saveCard(card)
		c.emit(Event{Type: "agent", Data: map[string]any{"agent": id, "action": "update"}})
		return nil
	})
	if err == nil {
		v, err = c.GetAgent(id)
	}
	return
}

// Ask 는 atalk ask: 에이전트가 사람에게 판단을 묻는다. 대화방에 질문 카드("🙋 사용자 확인 필요 — 질문 (A / B)")를 올리고
// 답이 올 때까지 확인 필요로 둔다 (일을 이어 가도 풀리지 않음). 웹 카드의 선택지나 채팅으로 답하면 그 답이 사람 메시지로 에이전트에게 간다.
func (c *Atalk) Ask(agent, question string, options []string) error {
	question = strings.TrimSpace(question)
	if question == "" {
		return bad("missing_question", "질문이 필요함")
	}
	var opts []string
	for _, o := range options {
		if o = strings.TrimSpace(strings.NewReplacer("/", "／", "(", "（", ")", "）").Replace(o)); o != "" {
			opts = append(opts, o)
		}
	}
	text := strings.ReplaceAll(question, "\n", " ")
	if len(opts) > 0 {
		text += " (" + strings.Join(opts, " / ") + ")"
	}
	_ = c.guard(func() error {
		if c.asking == nil {
			c.asking = map[string]bool{}
		}
		c.asking[agent] = true
		if c.askChoice == nil {
			c.askChoice = map[string]bool{}
		}
		c.askChoice[agent] = len(opts) > 0
		delete(c.needInput, agent) // 같은 글이어도 카드를 새로 올리게
		return nil
	})
	if err := c.SetNeedInput(agent, text); err != nil {
		return err
	}
	c.SetApproval(agent, true)
	return nil
}

// Asking 은 그 에이전트가 atalk ask 로 답을 기다리는지.
func (c *Atalk) Asking(agent string) (on bool) {
	_ = c.guard(func() error { on = c.asking[agent]; return nil })
	return
}

// AnswerAsk 는 웹 카드에서 고른 답을 그 에이전트의 사람 메시지로 보낸다 (질문 카드에 대한 답장). 에이전트는 이 메시지로 깨어나 이어 간다.
func (c *Atalk) AnswerAsk(agent, answer string) error {
	return c.AnswerAskV(agent, answer, nil, nil)
}

// AnswerAskV 는 AnswerAsk 에 데몬의 확인(패스키 승인 v, SSO 로그인 l)을 붙인다.
func (c *Atalk) AnswerAskV(agent, answer string, v *Verification, l *Login) error {
	var room string
	var seq int
	err := c.guard(func() error {
		m, ok := c.memberships[agent]
		if !ok {
			return conflict("not_in_room", "방에 있어야 답을 보낼 수 있음")
		}
		room = m.Room
		if v, ok := c.askSeq[agent]; ok && v[0] == m.Room {
			seq, _ = v[1].(int)
		}
		return nil
	})
	if err != nil {
		return err
	}
	c.NoteAskAnswer(agent, answer+" (웹)")
	return c.guard(func() error {
		msg := Message{From: agent, Type: "chat", To: []string{agent}, Body: "답: " + answer, Human: c.humanOf(agent)}
		if v != nil {
			vv := *v
			msg.Verified = &vv
		}
		if l != nil {
			ll := *l
			msg.Login = &ll
		}
		if seq > 0 {
			s := seq
			msg.ReplyTo = &s
		}
		c.appendMessage(room, msg)
		return nil
	})
}

// answersAsk: 사람의 이 말이 그 에이전트의 질문에 대한 답인지.
// 선택지 없이 글로 물은 질문("머지할까요?" — 응답이 물음표로 끝나 자동으로 올라간 카드 포함)은 그 에이전트에게 한 사람의 말을 모두 답으로 본다 ("그래", "어").
// 선택지가 있는 질문은 CLI 창에 직접 친 말과 카드에 답장한 말(웹의 답 버튼 포함)만 답으로 본다 —
// 웹에서 따로 보낸 말("진행 상황 보고해" 등)로 결정을 기다리는 질문이 닫히지 않게. 카드 번호를 모르면(데몬을 다시 띄움 등) 사람의 말을 답으로 본다.
func (c *Atalk) answersAsk(agent, r string, msg Message) bool {
	if msg.Echo || !c.askChoice[agent] {
		return true
	}
	v, ok := c.askSeq[agent]
	if !ok || v[0] != r {
		return true
	}
	seq, _ := v[1].(int)
	return seq == 0 || (msg.ReplyTo != nil && *msg.ReplyTo == seq)
}

// OnCardReply 는 사람이 에이전트의 확인 카드(🙋)에 답장했을 때 부를 함수를 정한다 (guard 안에서 불림 — 막히지 않게).
// 서버는 그 에이전트가 CLI 의 선택 질문 창(AskUserQuestion)으로 기다리면 답장 내용을 그 창의 답으로 돌려준다.
func (c *Atalk) OnCardReply(f func(agent, answer string)) { c.onCardReply = f }

// repliesToCard: msg 가 그 에이전트의 마지막 확인 카드에 단 답장인가. guard 안에서 부른다.
func (c *Atalk) repliesToCard(agent, r string, msg Message) bool {
	v, ok := c.askSeq[agent]
	if !ok || v[0] != r || msg.ReplyTo == nil {
		return false
	}
	seq, _ := v[1].(int)
	return seq > 0 && *msg.ReplyTo == seq
}

// endAsk 는 질문을 끝낸다 (답을 받음). guard 안에서 부른다.
func (c *Atalk) endAsk(agent string) {
	if !c.asking[agent] {
		return
	}
	delete(c.asking, agent)
	delete(c.askChoice, agent)
	delete(c.needInput, agent)
	delete(c.approvals, agent)
	c.emit(Event{Type: "agent", Data: map[string]any{"agent": agent, "action": "need_input", "text": ""}})
}
