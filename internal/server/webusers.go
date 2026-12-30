package server

// 웹 사용자: 원격 포트로 들어온 사람이 누구이고 무엇을 할 수 있는지 (remote-server/users.json).
//   - 어드민은 한 사람 (구글 이메일 하나와 사내 SSO 아이디 하나, 이 PC 에서만 정함). 이 PC 의 1회용 코드로 로그인한 사람도 어드민.
//   - 일반 사용자는 보기 전용이고, 어드민이 고른 방만 본다 (webmember.go).
//   - 등록되지 않은 사람은 본인 확인을 거친 뒤 접속을 신청하고, 어드민이 승인한다.
//
// 권한은 세션에 굳히지 않고 요청마다 이 파일에서 다시 정한다 → 차단·삭제·방 변경이 바로 적용된다.

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"atalk/internal/core"
)

const (
	userPending  = "pending"
	userApproved = "approved"
	userDenied   = "denied"
	userBlocked  = "blocked"

	codeUser = "code" // 세션의 사용자: 이 PC 에서 받은 1회용 코드로 로그인 (어드민)

	maxPending = 20
	pendingTTL = 7 * 24 * time.Hour
	deniedTTL  = 24 * time.Hour // 거절 뒤 다시 신청할 수 있을 때까지
	ticketTTL  = 10 * time.Minute
	maxTickets = 200

	requestCookie = "atalk_req"
)

// WebUser 는 어드민이 아닌 웹 사용자. ID 는 구글 이메일 또는 "sso:<아이디>" (소문자).
type WebUser struct {
	ID        string     `json:"id"`
	Sub       string     `json:"sub,omitempty"` // 구글 고유 번호: 첫 로그인 때 묶음 (주소가 남에게 다시 배정돼도 구분)
	Status    string     `json:"status"`
	Rooms     []string   `json:"rooms"` // 볼 수 있는 방
	Requested *time.Time `json:"requested_at,omitempty"`
	Decided   *time.Time `json:"decided_at,omitempty"`
	LastLogin *time.Time `json:"last_login,omitempty"`
}

type webUserDB struct {
	Admin    string     `json:"admin"`
	AdminSub string     `json:"admin_sub,omitempty"`
	AdminSSO string     `json:"admin_sso,omitempty"`     // sso:<아이디>
	SSOURL   string     `json:"admin_sso_url,omitempty"` // 그 아이디를 등록할 때의 SSO 서버. 다른 서버로 바꾸면 어드민이 아니다
	Users    []*WebUser `json:"users"`
}

// isAdmin: 어드민으로 등록된 아이디인지 (들어와도 되는지는 webVerified·webIdentity 가 따로 확인).
func (d *webUserDB) isAdmin(id string) bool { return id != "" && (id == d.Admin || id == d.AdminSSO) }

func (d *webUserDB) find(id string) *WebUser {
	for _, u := range d.Users {
		if u.ID == id {
			return u
		}
	}
	return nil
}

type webTicket struct {
	id, sub string
	exp     time.Time
}

type webUserState struct {
	mu      sync.Mutex
	nonces  map[string]brokerNonce // 인증 서버 로그인의 1회용 값 (webbroker.go)
	tickets map[string]webTicket // 본인 확인은 됐지만 등록되지 않은 사람의 신청권 (쿠키의 sha256 → 누구)
}

func (s *Server) usersFile() string { return filepath.Join(s.remoteDir, "users.json") }

// webUsersFile 은 예전 허용 목록 (이메일·sso:아이디의 배열). users.json 이 없을 때만 읽는다.
func (s *Server) webUsersFile() string { return filepath.Join(s.remoteDir, "web_users.json") }

// loadUsers: s.webUsers.mu 를 잡고 부른다. 파일이 깨졌으면 오류 (빈 명단으로 덮어쓰지 않게).
func (s *Server) loadUsers() (*webUserDB, error) {
	d := &webUserDB{}
	if s.remoteDir == "" {
		return d, nil
	}
	b, err := os.ReadFile(s.usersFile())
	if errors.Is(err, os.ErrNotExist) { // 예전 허용 목록을 일반 사용자로 (볼 방은 어드민이 정함)
		var old []string
		if ob, err := os.ReadFile(s.webUsersFile()); err == nil {
			if err := json.Unmarshal(ob, &old); err != nil {
				return nil, err
			}
		}
		for _, id := range old {
			d.Users = append(d.Users, &WebUser{ID: id, Status: userApproved, Rooms: []string{}})
		}
		return d, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, d); err != nil {
		return nil, err
	}
	now := time.Now()
	d.Users = slices.DeleteFunc(d.Users, func(u *WebUser) bool {
		return u == nil ||
			u.Status == userPending && (u.Requested == nil || now.Sub(*u.Requested) > pendingTTL) ||
			u.Status == userDenied && (u.Decided == nil || now.Sub(*u.Decided) > deniedTTL)
	})
	return d, nil
}

func (s *Server) saveUsers(d *webUserDB) error {
	if err := os.MkdirAll(s.remoteDir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.usersFile() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.usersFile())
}

// editUsers 는 명단을 읽어 바꾸고 저장한다 (fn 이 오류면 저장하지 않음).
func (s *Server) editUsers(fn func(*webUserDB) error) error {
	if s.remoteDir == "" {
		return &core.Error{Status: 409, Code: "remote_unavailable", Message: "원격 기능을 쓸 수 없음"}
	}
	s.webUsers.mu.Lock()
	defer s.webUsers.mu.Unlock()
	d, err := s.loadUsers()
	if err != nil {
		return err
	}
	if err := fn(d); err != nil {
		return err
	}
	return s.saveUsers(d)
}

func (s *Server) readUsers() (*webUserDB, error) {
	s.webUsers.mu.Lock()
	defer s.webUsers.mu.Unlock()
	return s.loadUsers()
}

func normUser(id string) (string, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if sso, ok := strings.CutPrefix(id, ssoPrefix); ok {
		if !loginIDRe.MatchString(sso) {
			return "", &core.Error{Status: 400, Code: "bad_user", Message: "sso: 뒤에 SSO 로그인 아이디가 필요함 (예: sso:duke.kimm)"}
		}
	} else if !strings.Contains(id, "@") || strings.ContainsAny(id, " \t\r\n<>\"/") || len(id) > 254 {
		return "", &core.Error{Status: 400, Code: "bad_email", Message: "구글 이메일 주소 또는 sso:<SSO 아이디> 가 필요함"}
	}
	return id, nil
}

// SetWebAdmin 은 어드민을 정한다: 구글 이메일 또는 sso:<아이디> (각각 하나, "" 이면 둘 다 없앰). 이 PC 에서만.
func (s *Server) SetWebAdmin(id string) error {
	ssoURL := ""
	if id = strings.TrimSpace(id); id != "" {
		var err error
		if id, err = normUser(id); err != nil {
			return err
		}
		if strings.HasPrefix(id, ssoPrefix) {
			c, ok := s.ssoConfig()
			if !ok {
				return &core.Error{Status: 409, Code: "no_sso", Message: "사내 SSO 설정이 먼저 필요함: atalk remote web sso SSO주소 --base 이화면주소"}
			}
			if ssoLenient(c) {
				return &core.Error{Status: 409, Code: "sso_lenient", Message: "이 SSO 는 가짜 code 도 받아 주는 시험용이라 어드민으로 쓸 수 없음 (누구나 어드민이 됨): " + c.URL}
			}
			ssoURL = c.URL
		}
	}
	var drop []string // 예전 어드민의 로그인, 새 어드민이 일반 사용자였을 때의 로그인을 끊음
	err := s.editUsers(func(d *webUserDB) error {
		if ssoURL == "" && d.Admin != id {
			drop = append(drop, d.Admin, id)
			d.Admin, d.AdminSub = id, ""
		}
		if (id == "" || ssoURL != "") && (d.AdminSSO != id || d.SSOURL != ssoURL) {
			drop = append(drop, d.AdminSSO, id)
			d.AdminSSO, d.SSOURL = id, ssoURL
		}
		d.Users = slices.DeleteFunc(d.Users, func(u *WebUser) bool { return u.ID == id })
		return nil
	})
	if err == nil && len(drop) > 0 {
		s.dropUserSessions(drop...)
	}
	return err
}

// RemoveWebAdmin 은 어드민 하나(구글 이메일 또는 sso:<아이디>)만 없앤다. 이 PC 에서만.
func (s *Server) RemoveWebAdmin(id string) error {
	id, err := normUser(id)
	if err != nil {
		return err
	}
	err = s.editUsers(func(d *webUserDB) error {
		switch id {
		case d.Admin:
			d.Admin, d.AdminSub = "", ""
		case d.AdminSSO:
			d.AdminSSO, d.SSOURL = "", ""
		default:
			return &core.Error{Status: 404, Code: "not_found", Message: "그런 어드민이 없음"}
		}
		return nil
	})
	if err == nil {
		s.dropUserSessions(id)
	}
	return err
}

// ssoAdminOK: SSO 어드민을 등록할 때와 같은 SSO 서버를 지금도 쓰는지.
func (s *Server) ssoAdminOK(d *webUserDB) bool {
	c, ok := s.ssoConfig()
	return ok && d.AdminSSO != "" && c.URL == d.SSOURL
}

// WebUsers 는 승인된 일반 사용자의 아이디.
func (s *Server) WebUsers() []string {
	out := []string{}
	if d, err := s.readUsers(); err == nil {
		for _, u := range d.Users {
			if u.Status == userApproved {
				out = append(out, u.ID)
			}
		}
	}
	return out
}

// SetWebUser 는 일반 사용자를 미리 등록하거나(on) 지운다. 지우면 그 사람의 로그인도 끊긴다.
func (s *Server) SetWebUser(id string, on bool) ([]string, error) {
	id, err := normUser(id)
	if err != nil {
		return nil, err
	}
	err = s.editUsers(func(d *webUserDB) error {
		if !on {
			d.Users = slices.DeleteFunc(d.Users, func(u *WebUser) bool { return u.ID == id })
			return nil
		}
		if d.isAdmin(id) {
			return &core.Error{Status: 400, Code: "is_admin", Message: "이미 어드민임"}
		}
		now := time.Now()
		u := d.find(id)
		if u == nil {
			u = &WebUser{ID: id, Rooms: []string{}}
			d.Users = append(d.Users, u)
		}
		u.Status, u.Decided = userApproved, &now
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !on {
		s.dropUserSessions(id)
	}
	return s.WebUsers(), nil
}

// DecideWebUser 는 이미 있는(신청한) 사용자를 승인·거절·차단하거나 볼 방을 바꾼다.
func (s *Server) DecideWebUser(id, status string, rooms *[]string) error {
	id, err := normUser(id)
	if err != nil {
		return err
	}
	switch status {
	case "", userApproved, userDenied, userBlocked:
	default:
		return &core.Error{Status: 400, Code: "bad_status", Message: "status 는 approved, denied, blocked 중 하나"}
	}
	if rooms != nil {
		for _, r := range *rooms {
			if _, err := s.Core.GetRoom(r); err != nil {
				return err
			}
		}
	}
	err = s.editUsers(func(d *webUserDB) error {
		u := d.find(id)
		if u == nil {
			return &core.Error{Status: 404, Code: "not_found", Message: "그런 사용자나 신청이 없음"}
		}
		if status != "" {
			now := time.Now()
			u.Status, u.Decided = status, &now
		}
		if rooms != nil {
			u.Rooms = append([]string{}, *rooms...)
		}
		return nil
	})
	if err == nil && status != "" && status != userApproved {
		s.dropUserSessions(id)
	}
	return err
}

// dropUserSessions 는 그 사람들의 로그인을 모두 지운다 (다시 등록돼도 옛 로그인이 살아나지 않게).
func (s *Server) dropUserSessions(ids ...string) {
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	s.loadWebSessions()
	for k, v := range s.remote.web {
		if slices.Contains(ids, v.User) {
			delete(s.remote.web, k)
		}
	}
	s.saveWebSessions()
}

// webIdentity 는 세션의 사용자가 지금 무엇인지: 어드민 (true, nil), 승인된 일반 사용자 (false, u), 그 밖 (false, nil).
func (s *Server) webIdentity(ses webSession) (bool, *WebUser) {
	if ses.User == codeUser {
		return true, nil
	}
	d, err := s.readUsers()
	if err != nil {
		return false, nil
	}
	if d.Admin != "" && ses.User == d.Admin {
		return ses.Sub != "" && ses.Sub == d.AdminSub, nil
	}
	if d.AdminSSO != "" && ses.User == d.AdminSSO {
		return ses.Sub == "" && s.ssoAdminOK(d), nil
	}
	if u := d.find(ses.User); u != nil && u.Status == userApproved && u.Sub == ses.Sub {
		return false, u
	}
	return false, nil
}

// webVerified 는 본인 확인이 끝난 사람(구글·SSO)을 들여보내거나, 등록되지 않았으면 접속 신청 화면을 보인다.
// login 은 SSO 로 확인했을 때 그 사람이 쓴 메시지에 붙일 신원 (구글이면 nil).
func (s *Server) webVerified(w http.ResponseWriter, r *http.Request, id, sub string, login *core.Login) {
	const (
		refused = iota
		in
		ask
		waiting
	)
	result := refused
	// 어드민은 PC 를 조작할 수 있으므로, 같은 주소의 SSO 가 시험용(아무 code 나 받음)으로 바뀌지 않았는지 들어올 때마다 본다 (명단 잠금 밖에서)
	lenient := false
	if d, err := s.readUsers(); err == nil && id == d.AdminSSO && id != "" {
		c, _ := s.ssoConfig()
		lenient = ssoLenient(c)
	}
	err := s.editUsers(func(d *webUserDB) error {
		if d.AdminSSO != "" && id == d.AdminSSO {
			if sub == "" && !lenient && s.ssoAdminOK(d) {
				result = in
			}
			return nil
		}
		if d.Admin != "" && id == d.Admin {
			if sub != "" && (d.AdminSub == "" || d.AdminSub == sub) {
				d.AdminSub, result = sub, in
			}
			return nil
		}
		u := d.find(id)
		switch {
		case u == nil:
			result = ask
		case u.Sub != "" && u.Sub != sub: // 같은 주소, 다른 구글 계정
		case u.Status == userApproved:
			now := time.Now()
			u.Sub, u.LastLogin, result = sub, &now, in
		case u.Status == userPending:
			result = waiting
		}
		return nil
	})
	if err != nil {
		s.loginPage(w, r, "사용자 명단을 읽거나 쓰지 못했습니다. 이 PC 에서 확인하세요.")
		return
	}
	switch result {
	case in:
		s.webLoggedIn(w, r, id, sub, login)
	case waiting:
		s.webNotice(w, r, "승인을 기다리는 중입니다", id+" 의 접속 신청이 이미 들어가 있습니다. 어드민이 승인한 뒤 다시 로그인하세요.", false)
	case ask:
		tok := s.newTicket(id, sub)
		if tok == "" {
			s.loginPage(w, r, "신청이 너무 많습니다. 잠시 뒤 다시 시도하세요.")
			return
		}
		http.SetCookie(w, &http.Cookie{Name: requestCookie, Value: tok, Path: webCookiePath(r), MaxAge: int(ticketTTL / time.Second), HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
		s.webNotice(w, r, "등록되지 않은 사용자입니다", id+" 은 이 PC 에 등록되어 있지 않습니다. 접속을 신청하면 어드민에게 전달됩니다.", true)
	default:
		s.loginPage(w, r, id+" 로는 들어올 수 없습니다.")
	}
}

// newTicket 은 접속 신청권을 만든다 (너무 많으면 "").
func (s *Server) newTicket(id, sub string) string {
	s.webUsers.mu.Lock()
	defer s.webUsers.mu.Unlock()
	now := time.Now()
	if s.webUsers.tickets == nil {
		s.webUsers.tickets = map[string]webTicket{}
	}
	for k, t := range s.webUsers.tickets {
		if now.After(t.exp) || t.id == id { // 한 사람에 하나
			delete(s.webUsers.tickets, k)
		}
	}
	if len(s.webUsers.tickets) >= maxTickets {
		return ""
	}
	tok := randToken(24)
	s.webUsers.tickets[hashToken(tok)] = webTicket{id, sub, now.Add(ticketTTL)}
	return tok
}

// webRequest: POST /auth/request — 신청권이 있는 사람의 접속 신청 (한 사람에 하나, 전체 20건).
func (s *Server) webRequest(w http.ResponseWriter, r *http.Request) {
	ck, err := r.Cookie(requestCookie)
	if r.Method != http.MethodPost || !sameOrigin(r) || err != nil {
		s.loginPage(w, r, "신청이 만료됐습니다. 다시 로그인하세요.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: requestCookie, Value: "", Path: webCookiePath(r), MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	s.webUsers.mu.Lock()
	t, ok := s.webUsers.tickets[hashToken(ck.Value)]
	delete(s.webUsers.tickets, hashToken(ck.Value))
	s.webUsers.mu.Unlock()
	if !ok || time.Now().After(t.exp) {
		s.loginPage(w, r, "신청이 만료됐습니다. 다시 로그인하세요.")
		return
	}
	full := false
	err = s.editUsers(func(d *webUserDB) error {
		if d.isAdmin(t.id) || d.find(t.id) != nil { // 그사이 등록·신청·차단됨: 그대로 둠
			return nil
		}
		n := 0
		for _, u := range d.Users {
			if u.Status == userPending {
				n++
			}
		}
		if full = n >= maxPending; full {
			return nil
		}
		now := time.Now()
		d.Users = append(d.Users, &WebUser{ID: t.id, Sub: t.sub, Status: userPending, Rooms: []string{}, Requested: &now})
		return nil
	})
	if err != nil || full {
		s.loginPage(w, r, "지금은 신청을 받을 수 없습니다. 어드민에게 직접 연락하세요.")
		return
	}
	s.webNotice(w, r, "접속을 신청했습니다", "어드민이 승인한 뒤 다시 로그인하세요. 신청은 7일 동안 유지됩니다.", false)
}

// webUserRoutes 는 사용자 관리 (이 PC 또는 로그인한 어드민). 어드민은 이 PC 에서만 정한다.
func (s *Server) webUserRoutes(h func(string, handler)) {
	view := func(r *http.Request) (any, error) {
		d, err := s.readUsers()
		if err != nil {
			return nil, err
		}
		users := []map[string]any{}
		for _, u := range d.Users {
			users = append(users, map[string]any{"id": u.ID, "status": u.Status, "rooms": u.Rooms, "requested_at": u.Requested, "last_login": u.LastLogin})
		}
		return map[string]any{"admin": d.Admin, "admin_sso": d.AdminSSO, "admin_sso_ok": s.ssoAdminOK(d), "users": users, "local": !isRemoteWeb(r)}, nil
	}
	h("GET /admin/web/users", func(w http.ResponseWriter, r *http.Request) (any, error) { return view(r) })
	localOnly := &core.Error{Status: 403, Code: "local_only", Message: "어드민은 이 PC 에서만 바꿀 수 있음"}
	h("DELETE /admin/web/admin/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if isRemoteWeb(r) {
			return nil, localOnly
		}
		if err := s.RemoveWebAdmin(r.PathValue("id")); err != nil {
			return nil, err
		}
		return view(r)
	})
	h("PUT /admin/web/admin", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if isRemoteWeb(r) {
			return nil, localOnly
		}
		var b struct {
			Email string `json:"email"` // 구글 이메일 또는 sso:<아이디>
		}
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		if err := s.SetWebAdmin(b.Email); err != nil {
			return nil, err
		}
		return view(r)
	})
	h("PUT /admin/web/users/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var b struct {
			Status string    `json:"status"`
			Rooms  *[]string `json:"rooms"`
		}
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		if err := s.DecideWebUser(r.PathValue("id"), b.Status, b.Rooms); err != nil {
			return nil, err
		}
		return view(r)
	})
	h("DELETE /admin/web/users/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := s.SetWebUser(r.PathValue("id"), false); err != nil {
			return nil, err
		}
		return view(r)
	})
	h("GET /users", func(w http.ResponseWriter, r *http.Request) (any, error) {
		http.Redirect(w, r, webPrefix(r)+"/#web-users", http.StatusSeeOther) // 예전 주소: 대화방 화면의 웹 사용자 창으로
		return skip{}, nil
	})
}
