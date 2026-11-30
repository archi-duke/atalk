package server

// 보기 전용 사용자의 화면. 로컬 화면의 라우터를 걸러 쓰지 않고, 쓸 수 있는 것만 따로 둔다
// (새 기능이 로컬 라우터에 생겨도 보기 전용 사용자에게는 열리지 않음).

import (
	_ "embed"
	"html"
	"net/http"
	"slices"
	"strings"

	"atalk/internal/core"
)

//go:embed member.html
var memberSrc string

// memberHTML 은 로컬 화면의 마크다운 변환과 모양을 끼워 넣은 보기 전용 화면 (한 벌만 두려고).
var memberHTML = func() []byte {
	between := func(a, b string) string {
		_, s, ok := strings.Cut(string(viewerHTML), a)
		s, _, ok2 := strings.Cut(s, b)
		if !ok || !ok2 {
			panic("viewer.html: " + a + " 표시가 없음")
		}
		return s
	}
	return []byte(strings.NewReplacer(
		"/*ATALK_MD_CSS*/", between("/*[md]*/", "/*[/md]*/"),
		"/*ATALK_MD_JS*/", between("/*[mdjs]*/", "/*[/mdjs]*/"),
	).Replace(memberSrc))
}()

//go:embed users.html
var usersHTML []byte

// memberRoutes 는 보기 전용 사용자가 쓸 수 있는 전부.
func (s *Server) memberRoutes(u *WebUser) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { s.page(w, r, memberHTML) })
	mux.HandleFunc("GET /view/rooms", func(w http.ResponseWriter, r *http.Request) {
		out := []map[string]any{}
		for _, id := range u.Rooms {
			if room, err := s.Core.GetRoom(id); err == nil { // 지워진 방은 건너뜀
				out = append(out, map[string]any{"id": id, "title": room.Title, "description": room.Description})
			}
		}
		writeOK(w, map[string]any{"user": u.ID, "rooms": out})
	})
	mux.HandleFunc("GET /view/rooms/{r}/messages", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("r")
		if !slices.Contains(u.Rooms, id) {
			writeErr(w, &core.Error{Status: 404, Code: "not_found", Message: "볼 수 없는 방"})
			return
		}
		msgs, err := s.Core.ReadMessages(id, max(0, intQ(r, "after", 0)), 1000)
		if err != nil {
			writeErr(w, err)
			return
		}
		names, _ := s.Core.Names()
		name := func(id string) string {
			if n := names[id]; n != "" {
				return n
			}
			return id
		}
		out := []map[string]any{}
		for _, m := range msgs {
			from, to := name(m.From), []string{}
			for _, id := range m.To {
				to = append(to, name(id))
			}
			if m.Human != "" {
				from = m.Human + "@" + from
			}
			out = append(out, map[string]any{"seq": m.Seq, "ts": m.TS, "from": from, "type": m.Type, "body": m.Body,
				"to": to, "reply_to": m.ReplyTo, "human": m.Human != "", "echo": m.Echo})
		}
		writeOK(w, map[string]any{"messages": out})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &core.Error{Status: 404, Code: "not_found", Message: "보기 전용 사용자는 쓸 수 없음"})
	})
	return mux
}

func pageHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

// page 는 작은 화면 하나를 내보낸다 (게이트웨이 경로를 알려 줌, webPrefix 는 안전한 글자만).
func (s *Server) page(w http.ResponseWriter, r *http.Request, b []byte) {
	pageHeaders(w)
	_, _ = w.Write([]byte(strings.Replace(string(b), "<!--ATALK_DATA-->", `<script>window.ATALK_BASE="`+webPrefix(r)+`";</script>`, 1)))
}

// webNotice 는 한 문장 안내 화면 (ask 면 접속 신청 버튼).
func (s *Server) webNotice(w http.ResponseWriter, r *http.Request, title, text string, ask bool) {
	btn := `<a href="` + webPrefix(r) + `/login">로그인 화면으로</a>`
	if ask {
		btn = `<form method="post" action="` + webPrefix(r) + `/auth/request"><button>접속 신청</button></form>` + btn
	}
	pageHeaders(w)
	_, _ = w.Write([]byte(`<!doctype html><html lang="ko"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>ATalk</title>` +
		`<style>:root{color-scheme:light dark}body{font:16px/1.5 system-ui,sans-serif;max-width:420px;margin:15vh auto;padding:0 16px}h1{font-size:20px}button{font:inherit;padding:10px 20px;margin:0 0 16px}</style></head><body>` +
		`<h1>` + html.EscapeString(title) + `</h1><p>` + html.EscapeString(text) + `</p>` + btn + `</body></html>`))
}
