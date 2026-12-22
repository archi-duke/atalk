// ATalk opencode TUI 플러그인 — `atalk install opencode` 가 설치한 파일입니다. 직접 고치지 말고 다시 설치하세요.
//
// 원칙: 이전 대화방 세션으로 복귀하면 그때 있던 방으로 들어간다.
// opencode 는 TUI 에서 세션을 고르기만 해서는 서버 플러그인에 알려 주지 않는다. 그래서 TUI 에서 지금 열린 세션을 보고,
// 그 세션이 예전에 ATalk 에 등록됐던(확정된) 세션이면 바로 다시 등록해 그 방으로 복귀시킨다.
// 처음 보는 세션이나 쓰지 않은 임시 세션은 건드리지 않는다 (켜자마자 만든 빈 세션이 이전 세션을 밀어내지 않게).
import { readFileSync } from "node:fs"
import { join } from "node:path"

const CONFIG_DIR = process.env.ATALK_CONFIG_DIR ?? "{{ATALK_CONFIG}}"
function baseUrl() {
  if (process.env.ATALK_URL) return process.env.ATALK_URL.replace(/\/+$/, "")
  try {
    const p = readFileSync(join(CONFIG_DIR, "port.txt"), "utf8").trim()
    if (/^\d+$/.test(p)) return `http://127.0.0.1:${p}`
  } catch {}
  return "http://127.0.0.1:7420"
}
const agentId = (sid: string) => "opencode_" + (sid.replace(/[^\p{L}\p{N}_-]/gu, "-").slice(0, 100) || "unknown")
const enc = encodeURIComponent

async function api(method: string, path: string, body?: unknown): Promise<any> {
  const res = await fetch(baseUrl() + path, {
    method,
    headers: body ? { "content-type": "application/json" } : {},
    body: body ? JSON.stringify(body) : undefined,
  })
  return res.json()
}

// 에이전트 대신 부른다: 데몬의 중계(/relay/<agent>/…)를 거쳐, 그 세션이 다른 PC 데몬에 연결돼 있으면 그쪽으로.
// 중계가 없는 예전 데몬이면 직접 부른다.
async function apiAs(agent: string, method: string, path: string, body?: unknown): Promise<any> {
  const j = await api(method, `/relay/${enc(agent)}${path}`, body)
  if (j?.error?.code === "no_route" && String(j?.error?.message ?? "").includes("/relay/")) return api(method, path, body)
  return j
}

export default {
  id: "atalk-tui",
  tui: async (tuiApi: any) => {
    let last = ""
    const check = async () => {
      try {
        const r = tuiApi?.route?.current
        const sid: string = r?.name === "session" ? String(r?.params?.sessionID ?? "") : ""
        if (!sid || sid === last) return
        last = sid
        const card = (await apiAs(agentId(sid), "GET", `/agents/${enc(agentId(sid))}`))?.agent
        if (!card || card.provisional) return // 처음 보는 세션·쓰지 않은 임시 세션은 그대로 둔다
        if (card.room && card.status === "in_room") return // 이미 방에 있음
        // 예전에 쓰던 세션으로 복귀 → 다시 등록 (데몬이 그 방 자리·그때 있던 방으로 돌려보낸다)
        // 작업 폴더는 보내지 않는다: 이 TUI 프로세스의 폴더는 세션의 폴더가 아닐 수 있다 (다른 폴더에서 연 창).
        // 그대로 보내면 카드의 작업 폴더가 바뀌고, 숨김 턴이 그 폴더에서 돌게 된다. 카드에 이미 있는 폴더를 그대로 쓴다
        const reg = await apiAs(agentId(sid), "POST", "/agents", { kind: "opencode", session_id: sid, pid: process.pid })
        const room = reg?.agent?.room
        if (room) tuiApi?.ui?.toast?.({ message: `ATalk: ${room} 방으로 복귀했습니다`, variant: "info" })
      } catch {}
    }
    setInterval(check, 1000)
  },
}
