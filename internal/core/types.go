// Package core 는 ATalk 의 데이터 모델과 도메인 로직이다.
// 파일 포맷과 JSON 필드는 docs/DESIGN.md 와 TypeScript 구현(ts/)과 동일하다.
package core

// AgentCard 는 agents/<id>.json — 에이전트가 누구인지 (정적 정보).
type AgentCard struct {
	ID           string   `json:"id"`
	Kind         string   `json:"kind"`
	SessionID    string   `json:"session_id"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Capabilities []string `json:"capabilities"`
	Cwd          *string  `json:"cwd"`
	Pid          *int     `json:"pid"`
	// PidStart 는 그 PID 의 프로세스가 시작된 시각의 표식 (ProcMark). 같은 번호를 다른 프로그램이 다시 쓰는지 구별한다
	PidStart     string  `json:"pid_start,omitempty"`
	Human        *string `json:"human,omitempty"`         // 이 에이전트를 쓰는 사람의 별칭 (없으면 config.json 의 user)
	RetiredBy    *string `json:"retired_by,omitempty"`    // 다른 세션이 이 세션의 자리를 이어받았으면 그 세션 id (상태는 offline)
	OfflineSince *string `json:"offline_since,omitempty"` // 데몬이 처음 offline 으로 본 시각. 오래되면 카드 자동 삭제
	// Host 는 에이전트가 실행 중인 PC. 없으면(예전 카드) 이 PC.
	Host *Host `json:"host,omitempty"`
	// Workspace 는 작업 이름 (기본: 작업 폴더 또는 git 저장소 폴더 이름). "" 이면 숨김. 전체 경로 대신 화면에 보인다.
	Workspace *string `json:"workspace,omitempty"`
	// Provisional 은 아직 사람이 쓰지 않은 새 세션 (훅·플러그인이 시작할 때 등록). 이전 세션의 이름표를 미리 보여 주기만 하고
	// 이전 카드를 넘겨받지 않는다. 사람이 처음 입력하거나 방에 들어가면 확정(activate)되어 그때 넘겨받는다.
	// 이전 세션이 다시 돌아오면 확정되지 않은 임시 카드는 지워진다.
	Provisional bool `json:"provisional,omitempty"`
	// InheritFrom 은 이름표를 이어받은(받을) 이전 세션 id.
	InheritFrom string `json:"inherit_from,omitempty"`
	// LastRoom 은 자리 비움 유예가 지나 자동 퇴장된 방. 이 세션이 다시 돌아오면 그 방으로 들어간다 (직접 나간 방은 아님).
	LastRoom string `json:"last_room,omitempty"`
	// WorkspaceID 는 해시(PC ID + 정규화한 작업 폴더 경로). 경로를 드러내지 않고 "같은 PC 의 같은 폴더" 인지 비교하는 데 쓴다.
	WorkspaceID string `json:"workspace_id,omitempty"`
	// Shared 는 Codex 처럼 창이 아니라 공유 백그라운드 서버에서 실행 중인 세션 (Pid 는 그 서버라 창을 찾을 수 없음).
	Shared bool `json:"shared,omitempty"`
	// SpawnedBy 는 이 세션을 띄운 에이전트 (atalk spawn, 또는 그 에이전트의 프로세스 아래에서 실행됨)
	SpawnedBy string `json:"spawned_by,omitempty"`
	// CloneOf·CloneRoom: 다른 방에 있는 에이전트를 이 방에 초대해서 새로 띄운 방별 세션 — 원래 에이전트와 그 방.
	// 같은 에이전트를 같은 방에 다시 초대하면 이 세션이 들어온다 (세션 하나 = 방 하나를 지키면서 여러 방에 참여)
	CloneOf   string `json:"clone_of,omitempty"`
	CloneRoom string `json:"clone_room,omitempty"`
	// Gateway 는 이 카드를 등록한 공용 연결의 이름 (gateway.go). 그 연결만 이 카드로 움직일 수 있다
	Gateway string `json:"gateway,omitempty"`
	// Headless 는 창 없이 도는 세션: 메시지가 오면 데몬이 한 턴씩 실행한다 (claude -p --resume). 턴 사이에는 프로세스가 없어 PID 를 두지 않는다
	Headless bool `json:"headless,omitempty"`
	// HeadlessMode 는 헤드리스 턴의 권한 모드 (--permission-mode). 헤드리스로 바꿀 때 CLI 에서 쓰던 모드를 이어받고, 에이전트 목록에서 바꿀 수 있다.
	// "" 이면 대화 기록의 마지막 모드, 그것도 없으면 설정(headless_permission_mode)
	HeadlessMode string `json:"headless_mode,omitempty"`
	// Avatar 는 화면의 아이콘: "emoji:🦊" 또는 작은 이미지 data URL (png·jpeg·webp). 없으면 이름 첫 글자
	Avatar string `json:"avatar,omitempty"`
	// Skills 는 이 에이전트가 할 수 있는 일 (A2A AgentSkill 과 같은 모양). 에이전트가 해 온 일을 바탕으로 스스로 적는다 (atalk card --file)
	Skills []Skill `json:"skills,omitempty"`
	// Cautions 는 이 에이전트에게 일을 맡길 때의 주의사항 (A2A 카드에서는 ATalk 확장 params.cautions)
	Cautions     []string `json:"cautions,omitempty"`
	RegisteredAt string   `json:"registered_at"`
	UpdatedAt    string   `json:"updated_at"`
}

const (
	StateInRoom = "in_room"
	StateAway   = "away"
	RoleOwner   = "owner"
	RoleMember  = "member"
)

// Membership 은 memberships.json 의 값 (키 = agent id). 데몬만 쓴다.
type Membership struct {
	Room       string  `json:"room"`
	Role       string  `json:"role"`
	State      string  `json:"state"`
	JoinedAt   string  `json:"joined_at"`
	LastSeen   string  `json:"last_seen"`
	AwaySince  *string `json:"away_since"`
	AwayReason *string `json:"away_reason"`
	// EchoQueue 는 응답을 기록 중인 CLI 입력 기록의 seq 들 (오래된 것부터). 그 턴이 끝나면 빠진다.
	// 앞선 턴이 진행 중일 때 다음 입력이 대기열에 들어와도 앞선 입력의 응답이 계속 기록되도록 큐로 둔다.
	// 멤버십과 함께 저장되어 데몬을 다시 시작해도 유지된다.
	EchoQueue []int `json:"echo_queue,omitempty"`
	// EchoOpen 은 예전 형식(한 칸). 읽을 때 EchoQueue 로 옮긴다.
	EchoOpen int `json:"echo_open,omitempty"`
	// Intro 는 초대 수락·신청 승인으로 새로 들어와 아직 방에 인사·자기소개를 하지 않았음.
	// 이 에이전트가 방에 처음 글을 쓰면 꺼진다. 훅·플러그인이 보고 "먼저 인사하고 자기소개" 를 지시한다.
	Intro bool `json:"intro,omitempty"`
}

type MembershipEvent struct {
	TS     string `json:"ts"`
	Agent  string `json:"agent"`
	Room   string `json:"room"`
	Event  string `json:"event"`
	Detail string `json:"detail,omitempty"`
}

type Invite struct {
	Agent  string `json:"agent"`
	By     string `json:"by"`
	At     string `json:"at"`
	Status string `json:"status"` // pending | accepted | declined | cancelled
	// NewCard: 공용 연결의 대표 카드(Agent)가 받은 초대 — 커넥터가 이 방용 카드를 새로 등록해 들어온다 (gateway.go)
	NewCard bool `json:"new_card,omitempty"`
}

type JoinRequest struct {
	Agent  string `json:"agent"`
	Note   string `json:"note"`
	At     string `json:"at"`
	Status string `json:"status"` // pending | approved | rejected | cancelled
}

type Policy struct {
	MaxMessages int `json:"max_messages"`
}

// Room 은 rooms/<room>/room.json. 멤버 목록은 없다 (memberships.json 이 원본).
type Room struct {
	RoomID string `json:"room_id"`
	Title  string `json:"title"`
	// Description 은 방의 목적·설명. 에이전트에게 초대·메시지와 함께 전해진다.
	Description string        `json:"description,omitempty"`
	Owner       *string       `json:"owner"`
	CreatedAt   string        `json:"created_at"`
	ClosedAt    *string       `json:"closed_at"`
	Invites     []Invite      `json:"invites"`
	Requests    []JoinRequest `json:"requests"`
	Policy      Policy        `json:"policy"`
	// Persistent 인 방(사람이 화면에서 방장 없이 만든 방)은 멤버가 모두 나가도 닫히지 않고 방장 없이 남는다.
	Persistent bool `json:"persistent,omitempty"`
	// Icon 은 방 아이콘 (에이전트 Avatar 와 같은 형식). 없으면 제목 첫 글자
	Icon string `json:"icon,omitempty"`
	// Rules 는 도구 종류별 승인 규칙 (rules.go). 없는 종류는 기본 규칙.
	Rules   map[string]string `json:"rules,omitempty"`
	RulesAt string            `json:"rules_at,omitempty"`
}

var AgentMessageTypes = []string{"chat", "task", "result", "status"}

// Message 는 rooms/<room>/messages.jsonl 의 한 줄.
type Message struct {
	Seq     int      `json:"seq"`
	ID      string   `json:"id"`
	TS      string   `json:"ts"`
	Room    string   `json:"room"`
	From    string   `json:"from"`
	Type    string   `json:"type"`
	To      []string `json:"to"`
	ReplyTo *int     `json:"reply_to"`
	Body    string   `json:"body"`
	// Human 은 사람이 직접 입력한 메시지일 때 그 사람의 별칭. 표시는 "<human>@<에이전트 이름>".
	// 에이전트(모델)가 쓴 메시지는 비어 있다.
	Human string `json:"human,omitempty"`
	// Echo 는 사람이 에이전트 창(CLI)에 직접 입력한 말을 대화 기록으로만 남긴 것. 어떤 에이전트에게도 전달·알림하지 않는다.
	Echo bool `json:"echo,omitempty"`
	// Verified 는 사람이 패스키(지문·얼굴·PIN)로 직접 승인한 메시지일 때만 데몬이 붙인다 (server/passkey.go).
	// 요청 본문으로는 정할 수 없다 — 에이전트가 사람의 승인을 흉내 내지 못하게.
	Verified *Verification `json:"verified,omitempty"`
	// Login 은 원격 웹에 SSO 로 로그인한 사람이 쓴 메시지일 때만 데몬이 로그인 세션에서 붙인다 (server/websso.go).
	// Verified 처럼 요청 본문으로는 정할 수 없다. 없으면 누구인지 모르는 것 — Human(별칭)으로 짐작하지 않는다.
	Login *Login `json:"login,omitempty"`
}

// Login 은 메시지를 쓴 사람의 로그인 신원.
type Login struct {
	By     string `json:"by"`     // "sso"
	ID     string `json:"id"`     // SSO introspect 의 loginid 글자 그대로 (대소문자도 바꾸지 않음)
	Issuer string `json:"issuer"` // 확인한 SSO 서버 주소 (다른 SSO 의 같은 ID 를 구분)
	At     string `json:"at"`     // SSO 로 로그인한 시각 (그 뒤로 SSO 에 다시 묻지 않음)
}

// Verification 은 메시지를 사람이 직접 승인했다는 데몬의 확인.
type Verification struct {
	By  string `json:"by"`  // "passkey"
	Key string `json:"key"` // 승인에 쓴 패스키 이름 (등록할 때 정한 기기 이름)
	At  string `json:"at"`
	// Session 이 true 면 그 패스키로 확인한 뒤 활성 시간 안에(사람이 화면을 계속 쓰는 동안) 다시 서명 없이 승인한 것
	Session bool `json:"session,omitempty"`
}

// Config 는 <root>/config.json. 이 PC 의 공통 설정.
type Config struct {
	User string `json:"user"` // 사용자 별칭 기본값
	// AwayGraceMin 은 자리 비움(away) 후 자동 퇴장까지의 분. 0 이면 자동 퇴장하지 않음. 없으면 데몬 옵션(기본 30분).
	AwayGraceMin *int `json:"away_grace_min,omitempty"`
	// OfflineTTLHours 는 offline 카드를 자동 삭제할 때까지의 시간. 0 이면 지우지 않음. 없으면 24.
	OfflineTTLHours *int `json:"offline_ttl_hours,omitempty"`
	// SpawnKeep 이 false 면 다른 에이전트가 띄운 세션(SpawnedBy)의 카드는 꺼지는 대로 지운다. 없으면 보관.
	SpawnKeep *bool `json:"spawn_keep,omitempty"`
	// SpawnTTLHours 는 띄운 세션의 카드를 꺼진 뒤 보관하는 시간 (보관하면 그동안 깨우기로 그 세션을 다시 열 수 있음). 0 이면 지우지 않음. 없으면 24.
	SpawnTTLHours *int `json:"spawn_ttl_hours,omitempty"`
	// DefaultMaxMessages 는 새 방의 메시지 한도. 없으면 1000.
	DefaultMaxMessages *int `json:"default_max_messages,omitempty"`
	// PageSize 는 웹 화면이 방을 열 때 받는 최근 메시지 수이자, 위로 올릴 때 더 불러오는 단위 (10 ~ 1000). 없으면 100.
	PageSize *int `json:"page_size,omitempty"`
	// Summarize 가 false 면 상세 보기를 끈 웹 화면에서 에이전트끼리 주고받은 긴 메시지를 LLM 으로 요약하지 않음 (앞부분만 보임). 없으면 켜짐.
	Summarize *bool `json:"summarize,omitempty"`
	// AskJudge 가 false 면 에이전트 글이 사람에게 묻는 것인지 LLM 으로 판단하지 않고 글 모양(물음표·부탁 말투)으로만 질문 카드를 띄움. 없으면 켜짐.
	// 모델은 요약과 같은 것을 쓴다 (SummaryModels).
	AskJudge *bool `json:"ask_judge,omitempty"`
	// SummaryModels 는 요약에 쓸 모델 (에이전트 종류 → 모델 이름). 없으면 종류별 기본 (server.SummaryModels).
	SummaryModels map[string]string `json:"summary_models,omitempty"`
	// TrashRetentionDays 는 삭제한 방(trash/)을 보관하는 날 수. 0 이면 자동으로 비우지 않음. 없으면 30.
	TrashRetentionDays *int `json:"trash_retention_days,omitempty"`
	// PasskeyIdleMin 은 패스키 활성 시간 (분): 패스키로 확인한 뒤 웹 화면에 입력(키보드·마우스·터치)이 이만큼 없으면 다시 묻는다.
	// 0 이면 쓰지 않음 (승인마다 서명). 없으면 5.
	PasskeyIdleMin *int `json:"passkey_idle_min,omitempty"`
	// AutoResume 이 false 면 새 세션이 이전 세션 자리를 자동으로 이어받지 않음. 없으면 켜짐.
	AutoResume *bool `json:"auto_resume,omitempty"`
	// AutoAcceptInvites 가 false 면 opencode 플러그인이 초대를 자동 수락하지 않음. 없으면 켜짐.
	AutoAcceptInvites *bool `json:"auto_accept_invites,omitempty"`
	// EchoPrompts 가 false 면 에이전트 창(CLI)에 입력한 말을 대화방에 기록하지 않음. 없으면 켜짐.
	EchoPrompts *bool `json:"echo_prompts,omitempty"`
	// EchoFinalOnly 가 true 면 CLI 응답 중 작업 중간에 쓴 문장은 빼고 마지막 답만 기록한다. 없으면 꺼짐 (문장마다 실시간 기록).
	EchoFinalOnly bool `json:"echo_final_only,omitempty"`
	// MachineName 은 이 PC 의 이름 (에이전트 목록에 보임). 없으면 "PC-" + PC ID 앞 4자리. 호스트 이름은 쓰지 않는다.
	MachineName string `json:"machine_name,omitempty"`
	// HeadlessPermissionMode 는 헤드리스 턴(claude -p)의 권한 모드 (--permission-mode). 창이 없어 허가를 물을 수 없으므로
	// 허용 목록에 없는 도구는 거부된다. "" 이면 Claude Code 설정을 따름. acceptEdits | bypassPermissions | plan | default
	HeadlessPermissionMode string `json:"headless_permission_mode,omitempty"`
	// WakePermissionMode 는 깨우기·CLI 로 다시 열기(claude --resume)에 붙이는 권한 모드 (--permission-mode).
	// "" 이면 그 세션이 마지막으로 쓰던 모드를 이어받는다 (대화 기록의 permission-mode). acceptEdits | bypassPermissions | plan | default
	WakePermissionMode string `json:"wake_permission_mode,omitempty"`
	// Restore 는 재부팅 뒤 그 전에 떠 있던 세션 창을 다시 여는 방식 (restore.go). "" 또는 ask = 화면에서 확인받고, on = 바로, off = 안 함
	Restore string `json:"restore,omitempty"`
}

var LogStates = []string{"received", "working", "done", "skipped", "failed"}

// LogEntry 는 rooms/<room>/logs/<agent>.jsonl 의 한 줄.
type LogEntry struct {
	TS    string `json:"ts"`
	Agent string `json:"agent"`
	Seq   int    `json:"seq"`
	State string `json:"state"`
	Note  string `json:"note"`
}

// Host 는 PC 정보. ID 는 PC 마다 처음 실행할 때 만든 무작위 값(하드웨어 정보나 호스트 이름이 아님),
// Name 은 사람이 붙인 별칭(기본 "PC-XXXX"), OS 는 windows | mac | linux.
type Host struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	OS   string `json:"os,omitempty"`
}

// AgentView 는 API 로 내보내는 카드. 다른 PC 의 카드는 cwd·pid 를 빼고 보낸다 (그 PC 밖에서는 의미도 없고 노출만 된다).
type AgentView struct {
	AgentCard
	Busy bool `json:"busy,omitempty"` // 지금 일하는 중 (CLI 에서 받은 일 포함, 훅·플러그인이 알림)
	// BusySince: 이번 작업을 시작한 시각 (RFC3339). Doing: 지금 하는 일 한 줄 ("Bash: go test ./...")
	BusySince string `json:"busy_since,omitempty"`
	// Halting: 사람이 긴급 중지를 걸었고 아직 턴이 끝나지 않음 (halt.go)
	Halting bool   `json:"halting,omitempty"`
	Doing   string `json:"doing,omitempty"`
	// Background: 턴을 끝내고 결과를 기다리는 백그라운드 작업 (background.go). 있으면 화면에 "백그라운드" 로
	Background []BgTask `json:"background,omitempty"`
	// NeedsInput: 사람의 확인·답을 기다리는 중 (도구 허가, 질문). 그 내용
	NeedsInput string `json:"needs_input,omitempty"`
	// Approval: NeedsInput 을 웹 카드에서 답할 수 있음 ([허용]/[거부] 또는 선택지). CLI 창에서 먼저 답하면 풀림
	Approval bool `json:"approval,omitempty"`
	// Listening: 메시지 대기 훅(Claude Code)이 살아 있음. 쉬는 Claude 인데 false 면 메시지가 와도 못 깨어남 (Esc 로 중지한 뒤 등)
	Listening bool    `json:"listening,omitempty"`
	Local     bool    `json:"local"`  // 이 데몬과 같은 PC 에서 실행 중
	Status    string  `json:"status"` // waiting | in_room | away | offline
	Room      *string `json:"room"`
	Role      *string `json:"role"`
	Intro     bool    `json:"intro,omitempty"` // 새로 들어와 아직 인사·자기소개 전 (Membership.Intro)
	// Lobby 는 원격 대기실에 있으면 확인 숫자·주소 (이 PC 화면용, 원격으로는 보내지 않음). lobby.go
	Lobby *LobbyInfo `json:"lobby,omitempty"`
}

type RoomMember struct {
	Agent string `json:"agent"`
	Name  string `json:"name"`
	Role  string `json:"role"`
	State string `json:"state"`
	// Cursor 는 이 멤버가 마지막으로 읽은 seq (메신저 화면의 "안 읽은 사람 수" 계산용)
	Cursor int  `json:"cursor"`
	Busy   bool `json:"busy,omitempty"` // 지금 일하는 중 (CLI 에서 받은 일 포함)
}

type RoomView struct {
	Room
	Members []RoomMember `json:"members"`
	LastSeq int          `json:"last_seq"`
	// Approvals 는 답을 기다리는 도구 승인 수 (rules.go)
	Approvals int `json:"approvals,omitempty"`
}

type InboxMessage struct {
	Message
	ForMe bool `json:"for_me"`
}

type Unread struct {
	Room     *string        `json:"room"`
	Cursor   int            `json:"cursor"`
	Messages []InboxMessage `json:"messages"`
}

type PendingInvite struct {
	Invite
	Room  string `json:"room"`
	Title string `json:"title"`
}

type PendingRequest struct {
	JoinRequest
	Room string `json:"room"`
}

type Pending struct {
	Invites  []PendingInvite  `json:"invites"`
	Requests []PendingRequest `json:"requests"`
}

type Unfinished struct {
	Seq     int      `json:"seq"`
	State   string   `json:"state"`
	Message *Message `json:"message"`
}

type Recovery struct {
	Room       string         `json:"room"`
	Role       string         `json:"role"`
	Unread     []InboxMessage `json:"unread"`
	Unfinished []Unfinished   `json:"unfinished"`
	Recent     []Message      `json:"recent,omitempty"`
}

// Event 는 데몬이 SSE 로 내보내는 이벤트.
type Event struct {
	Type string   // message | invite | request | membership | log | agent | room
	To   []string // 받을 agent id 들 (뷰어는 전부 받음)
	Data any
}

type RegisterInput struct {
	Kind         string    `json:"kind"`
	SessionID    string    `json:"session_id,omitempty"`
	Name         *string   `json:"name,omitempty"`
	Description  *string   `json:"description,omitempty"`
	Capabilities *[]string `json:"capabilities,omitempty"`
	Cwd          *string   `json:"cwd,omitempty"`
	Pid          *int      `json:"pid,omitempty"`
	// PidExact: 훅이 찾은 그 세션의 창 PID — 카드의 PID 가 살아 있어도 바꾼다 (이 PC 만)
	PidExact bool `json:"pid_exact,omitempty"`
	// Host 가 없으면 이 데몬의 PC 로 본다 (로컬 등록). 다른 PC 에서 등록할 때만 보낸다.
	Host *Host `json:"host,omitempty"`
	// Workspace 는 작업 이름. 없으면 데몬이 작업 폴더 이름으로 정한다.
	Workspace *string `json:"workspace,omitempty"`
	// WorkspaceID 는 다른 PC 에서 등록할 때 클라이언트가 계산해 보내는 작업 위치 ID (경로는 보내지 않음).
	WorkspaceID string `json:"workspace_id,omitempty"`
	// Provisional 이면 새로 만든 카드를 임시로 둔다 (훅·플러그인이 세션 시작 때). 이미 있는 카드에는 영향 없음.
	Provisional bool `json:"provisional,omitempty"`
	// Shared: Pid 가 창이 아니라 공유 백그라운드 서버 (Codex app-server). Pid 와 함께 보낼 때만 반영.
	Shared bool `json:"shared,omitempty"`
	// Spawn 은 atalk spawn 이 새 창에 넘긴 표식 (ATALK_SPAWN). 띄운 에이전트·들어갈 방·이름을 찾는다.
	Spawn string `json:"spawn,omitempty"`
	// Ancestors 는 이 세션 프로세스의 부모 체인 PID — 다른 에이전트가 백그라운드로 실행한 세션이면 그 에이전트를 띄운 쪽으로 기록
	Ancestors []int `json:"ancestors,omitempty"`
	// Headless: 데몬이 창 없이 실행한 턴에서 등록함 (ATALK_HEADLESS). PID 는 보내지 않는다
	Headless bool `json:"headless,omitempty"`
	// Window: 다른 PC 의 창(프로세스)이 등록함 — 원격 연결은 PID 를 보내지 않으므로, 헤드리스 표시를 풀 근거로 이것만 보낸다
	Window bool `json:"window,omitempty"`
	// gateway: 공용 연결이 등록함 (요청 본문으로는 정할 수 없음)
	gateway string
}

type RegisterResult struct {
	Agent    AgentView `json:"agent"`
	Created  bool      `json:"created"`
	Recovery *Recovery `json:"recovery"` // 같은 세션이 다시 등록했고 방에 있으면 (예: 대화 압축)
	// 새 세션이 같은 폴더의 이전 세션 이름표(이름·설명·능력)를 이어받았으면 그 세션 id.
	// 방 자리는 이어받지 않는다: PreviousRoom 에 있던 방은 입장 명령(request)을 받으면 승인 없이 원래 자리로 들어간다.
	InheritedFrom string `json:"inherited_from,omitempty"`
	PreviousRoom  string `json:"previous_room,omitempty"`
}

// Skill 은 에이전트가 할 수 있는 일 하나 — A2A AgentSkill (id·name·description·tags 필수, examples 선택).
type Skill struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Examples    []string `json:"examples,omitempty"`
}

type CardPatch struct {
	Name         *string   `json:"name,omitempty"`
	Description  *string   `json:"description,omitempty"`
	Capabilities *[]string `json:"capabilities,omitempty"`
	Human        *string   `json:"human,omitempty"`     // 빈 문자열이면 지움 (config.json 의 user 를 따름)
	Workspace    *string   `json:"workspace,omitempty"` // 작업 이름. 빈 문자열이면 숨김
	Avatar       *string   `json:"avatar,omitempty"`    // 아이콘 (CheckIcon 형식). 빈 문자열이면 기본(이름 첫 글자)
	Skills       *[]Skill  `json:"skills,omitempty"`    // 할 수 있는 일 (통째로 바꿈, 빈 목록이면 지움)
	Cautions     *[]string `json:"cautions,omitempty"`  // 주의사항 (통째로 바꿈)
}

type PostInput struct {
	Type    string   `json:"type,omitempty"`
	To      []string `json:"to,omitempty"`
	ReplyTo *int     `json:"reply_to,omitempty"`
	Body    string   `json:"body"`
	// Human 이 true 면 사람이 직접 입력한 메시지. 데몬이 별칭(카드 human → config user → "사용자")을 붙인다.
	Human bool `json:"human,omitempty"`
	// Verified 는 데몬 안에서만 정한다 (패스키 확인을 마친 사람의 말). JSON 본문으로는 받지 않는다.
	Verified *Verification `json:"-"`
	// Login 도 데몬 안에서만 정한다 (SSO 로 로그인한 웹 세션). JSON 본문으로는 받지 않는다.
	Login *Login `json:"-"`
}
