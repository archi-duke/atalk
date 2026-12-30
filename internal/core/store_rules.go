package core

import (
	"database/sql"
	"encoding/json"
)

// 방 승인 규칙의 저장 (rules.go). 방의 규칙 자체는 rooms 의 data 안에 있다.
const rulesSchema = `
CREATE TABLE IF NOT EXISTS approvals(id TEXT PRIMARY KEY, room TEXT NOT NULL, agent TEXT NOT NULL, request_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL, created_at TEXT NOT NULL, expires_at TEXT NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS approvals_status ON approvals(status, room);
CREATE INDEX IF NOT EXISTS approvals_request ON approvals(room, agent, request_id);
CREATE TABLE IF NOT EXISTS grants(id TEXT PRIMARY KEY, room TEXT NOT NULL, category TEXT NOT NULL, expires_at TEXT NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS grants_room ON grants(room);
CREATE TABLE IF NOT EXISTS rule_changes(id INTEGER PRIMARY KEY AUTOINCREMENT, room TEXT NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS rule_changes_room ON rule_changes(room);
`

// RulesStore 는 승인 규칙이 쓰는 저장소.
type RulesStore interface {
	PutApproval(a Approval)
	Approval(id string) (Approval, bool)
	ApprovalByRequest(room, agent, requestID string) (Approval, bool)
	Approvals(room string, pending bool) []Approval // room 이 "" 이면 모든 방
	PendingApprovals(room, now string) int
	PruneApprovals(before, now string) // before 전에 끝난 승인과 now 전에 만료된 허용을 지운다
	PutGrant(g Grant)
	Grants(room string) []Grant
	DeleteGrant(room, id string) bool
	DeleteGrants(room, category string)
	AppendRuleChange(room string, ch RuleChange)
	RuleChanges(room string, limit int) []RuleChange // 최근 것부터, limit <= 0 이면 전부
}

func scanJSON[T any](rows *sql.Rows, err error) []T {
	must(err)
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var s string
		var v T
		must(rows.Scan(&s))
		must(json.Unmarshal([]byte(s), &v))
		out = append(out, v)
	}
	must(rows.Err())
	return out
}

func (s *sqliteStore) PutApproval(a Approval) {
	s.exec("INSERT INTO approvals(id, room, agent, request_id, status, created_at, expires_at, data) VALUES(?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET status = excluded.status, data = excluded.data",
		a.ID, a.Room, a.Agent, a.RequestID, a.Status, a.CreatedAt, a.ExpiresAt, js(a))
}

func (s *sqliteStore) one(q string, args ...any) (Approval, bool) {
	l := scanJSON[Approval](s.x().Query(q, args...))
	if len(l) == 0 {
		return Approval{}, false
	}
	return l[0], true
}

func (s *sqliteStore) Approval(id string) (Approval, bool) {
	return s.one("SELECT data FROM approvals WHERE id = ?", id)
}

func (s *sqliteStore) ApprovalByRequest(room, agent, requestID string) (Approval, bool) {
	return s.one("SELECT data FROM approvals WHERE room = ? AND agent = ? AND request_id = ?", room, agent, requestID)
}

func (s *sqliteStore) Approvals(room string, pending bool) []Approval {
	return scanJSON[Approval](s.x().Query("SELECT data FROM approvals WHERE (? = '' OR room = ?) AND (? = 0 OR status = 'pending') ORDER BY created_at, id", room, room, pending))
}

func (s *sqliteStore) PendingApprovals(room, now string) (n int) {
	must(s.x().QueryRow("SELECT COUNT(*) FROM approvals WHERE status = 'pending' AND room = ? AND expires_at > ?", room, now).Scan(&n))
	return
}

func (s *sqliteStore) PruneApprovals(before, now string) {
	s.exec("DELETE FROM approvals WHERE status <> 'pending' AND created_at < ?", before)
	s.exec("DELETE FROM grants WHERE expires_at <= ?", now)
}

func (s *sqliteStore) PutGrant(g Grant) {
	s.exec("INSERT INTO grants(id, room, category, expires_at, data) VALUES(?, ?, ?, ?, ?)", g.ID, g.Room, g.Category, g.ExpiresAt, js(g))
}

func (s *sqliteStore) Grants(room string) []Grant {
	return scanJSON[Grant](s.x().Query("SELECT data FROM grants WHERE room = ? ORDER BY rowid", room))
}

func (s *sqliteStore) DeleteGrant(room, id string) bool {
	n, err := s.exec("DELETE FROM grants WHERE room = ? AND id = ?", room, id).RowsAffected()
	must(err)
	return n > 0
}

func (s *sqliteStore) DeleteGrants(room, category string) {
	s.exec("DELETE FROM grants WHERE room = ? AND category = ?", room, category)
}

func (s *sqliteStore) AppendRuleChange(room string, ch RuleChange) {
	s.exec("INSERT INTO rule_changes(room, data) VALUES(?, ?)", room, js(ch))
}

func (s *sqliteStore) RuleChanges(room string, limit int) []RuleChange {
	if limit <= 0 {
		limit = -1
	}
	return scanJSON[RuleChange](s.x().Query("SELECT data FROM rule_changes WHERE room = ? ORDER BY id DESC LIMIT ?", room, limit))
}

// dropRules 는 지운 방의 승인·허용·기록을 지운다 (같은 이름으로 다시 만든 방에 옛 허용이 붙지 않게).
func (s *sqliteStore) dropRules(room string) {
	for _, t := range []string{"approvals", "grants", "rule_changes"} {
		s.exec("DELETE FROM "+t+" WHERE room = ?", room)
	}
}
