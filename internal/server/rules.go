package server

// 방 단위 승인 규칙 API (core/rules.go, agent-platform docs/design/room-rules.md)

import (
	"net/http"
	"time"

	"atalk/internal/core"
)

const maxApprovalWait = 55 // 초. 게이트웨이의 60초 제한보다 짧게

func (s *Server) rulesRoutes(h func(string, handler)) {
	c := s.Core
	h("GET /rooms/{r}/rules", func(w http.ResponseWriter, r *http.Request) (any, error) { return c.RoomRules(r.PathValue("r")) })
	h("PUT /rooms/{r}/rules", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in core.SetRulesInput
		if err := readBody(r, &in); err != nil {
			return nil, err
		}
		// 이 PC 의 요청은 사람인지 에이전트인지 가릴 수 없다. 패스키를 쓰는 PC 면 풀기는 로그인한 원격 웹에서만 받는다
		in.CanLoosen = remoteAgentOf(r) == "" && (isRemoteWeb(r) || s.PasskeyCount() == 0)
		in.Login = loginOf(r)
		return c.SetRules(r.PathValue("r"), in)
	})
	h("POST /rooms/{r}/approvals", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in core.ApprovalInput
		if err := readActor(r, &in, &in.Agent); err != nil {
			return nil, err
		}
		a, err := c.RequestApproval(r.PathValue("r"), in)
		return map[string]any{"approval": a}, err
	})
	// 결과: wait 초까지 답을 기다린다
	h("GET /rooms/{r}/approvals/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		deadline := time.Now().Add(time.Duration(max(0, min(intQ(r, "wait", 0), maxApprovalWait))) * time.Second)
		tick := time.NewTicker(300 * time.Millisecond)
		defer tick.Stop()
		for {
			a, err := c.GetApproval(r.PathValue("r"), r.PathValue("id"))
			if err != nil {
				return nil, err
			}
			if me := remoteAgentOf(r); me != "" && a.Agent != me {
				return nil, &core.Error{Status: 403, Code: "forbidden_agent", Message: "자기 승인만 볼 수 있음"}
			}
			if a.Status != core.ApprovalPending || !time.Now().Before(deadline) {
				return map[string]any{"approval": a}, nil
			}
			select {
			case <-tick.C:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-s.stop:
				return map[string]any{"approval": a}, nil
			}
		}
	})
	h("POST /rooms/{r}/approvals/{id}/cancel", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var b struct {
			Agent string `json:"agent"`
		}
		if err := readActor(r, &b, &b.Agent); err != nil {
			return nil, err
		}
		a, err := c.CancelApproval(r.PathValue("r"), r.PathValue("id"), b.Agent)
		return map[string]any{"approval": a}, err
	})

	// ── 화면 (원격 에이전트에게는 열지 않음) ──
	h("GET /rooms/{r}/approvals", func(w http.ResponseWriter, r *http.Request) (any, error) {
		v, err := c.RoomApprovals(r.PathValue("r"))
		if err != nil {
			return nil, err
		}
		type item struct {
			core.Approval
			Mine bool `json:"mine"` // 이 화면에 로그인한 사람이 답할 수 있는가
		}
		pending := []item{}
		for _, a := range v.Pending {
			pending = append(pending, item{a, a.CanAnswer(loginOf(r))})
		}
		return map[string]any{"pending": pending, "grants": v.Grants, "log": v.Log}, nil
	})
	h("POST /rooms/{r}/approvals/{id}/answer", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var b struct {
			Allow  bool `json:"allow"`
			Always bool `json:"always"`
		}
		if err := readBody(r, &b); err != nil {
			return nil, err
		}
		a, err := c.AnswerApproval(r.PathValue("r"), r.PathValue("id"), b.Allow, b.Always, loginOf(r), nil)
		return map[string]any{"approval": a}, err
	})
	h("DELETE /rooms/{r}/grants/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return map[string]any{}, c.RevokeGrant(r.PathValue("r"), r.PathValue("id"))
	})
}
