#!/usr/bin/env bash
# Web 服务端到端验证：启动二进制，走完登录与各只读端点，最后关闭。
# 用法：bash scripts/smoke-web.sh [二进制路径]
set -euo pipefail

BIN="${1:-./cloudflare-manager}"
PORT="${CF_WEB_PORT:-8799}"
BASE="http://127.0.0.1:${PORT}"
TMPDIR="$(mktemp -d)"
PASS=0
FAIL=0

cleanup() {
  if [[ -n "${SRV_PID:-}" ]]; then
    kill "$SRV_PID" 2>/dev/null || true
    wait "$SRV_PID" 2>/dev/null || true
  fi
  rm -rf "$TMPDIR"
}
trap cleanup EXIT

if [[ ! -x "$BIN" ]]; then
  echo "找不到可执行文件：$BIN（请先执行 npm run web:build）"
  exit 1
fi

# 用临时目录隔离账户与用户文件，避免污染真实配置
cat > "$TMPDIR/accounts.json" <<'JSON'
{
  "accounts": [
    { "name": "smoke-account-a", "token": "cfat_invalid_token_for_smoke", "account_id": "0123456789abcdef0123456789abcdef" },
    { "name": "smoke-account-b", "token": "cfat_invalid_token_for_smoke2", "account_id": "abcdef0123456789abcdef0123456789" }
  ]
}
JSON

export CF_ACCOUNTS_FILE="$TMPDIR/accounts.json"
export CF_USERS_FILE="$TMPDIR/users.json"
export CF_WEB_ADDR="127.0.0.1:${PORT}"
# 为 MCP 端点设置固定令牌，便于脚本验证鉴权分支
export CF_MCP_TOKEN="smoke-mcp-token"

# 启动服务并把日志写入临时文件
"$BIN" >"$TMPDIR/out.log" 2>&1 &
SRV_PID=$!

# 等待端口就绪
for _ in $(seq 1 50); do
  if curl -s -o /dev/null "$BASE/"; then break; fi
  sleep 0.1
done

if ! curl -s -o /dev/null "$BASE/"; then
  echo "服务启动失败，日志："
  cat "$TMPDIR/out.log"
  exit 1
fi

# 从启动日志提取初始密码（首次启动才会打印）
PW="$(grep -o '密码=[^ ]*' "$TMPDIR/out.log" | head -1 | cut -d= -f2 || true)"
if [[ -z "$PW" ]]; then
  echo "未能从日志提取初始密码"
  cat "$TMPDIR/out.log"
  exit 1
fi

check() {
  local desc="$1" want="$2" got="$3"
  if [[ "$got" == "$want" ]]; then
    echo "[PASS] $desc"
    PASS=$((PASS + 1))
  else
    echo "[FAIL] $desc — 期望 $want，实际 $got"
    FAIL=$((FAIL + 1))
  fi
}

code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }

# 1. 未登录应全部 401
check "未登录访问 /api/accounts 返回 401" 401 "$(code "$BASE/api/accounts")"
check "未登录访问 /api/me 返回 401" 401 "$(code "$BASE/api/me")"

# 2. 错误密码 401
check "错误密码返回 401" 401 \
  "$(code -X POST "$BASE/api/login" -H 'Content-Type: application/json' -d '{"username":"admin","password":"wrong"}')"

# 3. 正确密码 200 并取得 Cookie
LOGIN_CODE="$(curl -s -o /dev/null -w '%{http_code}' -c "$TMPDIR/cookies.txt" \
  -X POST "$BASE/api/login" -H 'Content-Type: application/json' \
  -d "{\"username\":\"admin\",\"password\":\"$PW\"}")"
check "正确密码登录返回 200" 200 "$LOGIN_CODE"

# 4. 登录后账户列表
check "登录后可读取账户列表" 200 "$(code -b "$TMPDIR/cookies.txt" "$BASE/api/accounts")"

# 5. 账户列表不得泄露完整 token
BODY="$(curl -s -b "$TMPDIR/cookies.txt" "$BASE/api/accounts")"
if echo "$BODY" | grep -q 'cfat_invalid_token_for_smoke'; then
  echo "[FAIL] 账户列表泄露了完整 token"
  FAIL=$((FAIL + 1))
else
  echo "[PASS] 账户列表未泄露完整 token"
  PASS=$((PASS + 1))
fi

# 6. 未注册的方法应 405（PUT 没有对应的路由）
check "PUT /api/accounts 返回 405" 405 \
  "$(code -b "$TMPDIR/cookies.txt" -X PUT "$BASE/api/accounts")"

# 7. 非法参数应 400
check "非法 action 返回 400" 400 \
  "$(code -b "$TMPDIR/cookies.txt" "$BASE/api/accounts/smoke-account-a/abuse-reports?action=bad")"

# 8. 未知账户应 404
check "未知账户返回 404" 404 \
  "$(code -b "$TMPDIR/cookies.txt" "$BASE/api/accounts/nobody/zones")"

# 9. 未知 API 路径应 404
check "未知 API 路径返回 404" 404 "$(code -b "$TMPDIR/cookies.txt" "$BASE/api/nope")"

# 10. MCP 端点：未授权应 401
check "MCP 无令牌返回 401" 401 "$(code -X POST "$BASE/mcp" -d '{}')"
check "MCP 错误令牌返回 401" 401 "$(code -X POST "$BASE/mcp" -H 'Authorization: Bearer wrong' -d '{}')"

# 11. MCP 存活探测
check "MCP GET 探测返回 200" 200 "$(code "$BASE/mcp")"

# 12. MCP initialize
MCP_INIT="$(curl -s -X POST "$BASE/mcp" \
  -H 'Authorization: Bearer smoke-mcp-token' -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}')"
if echo "$MCP_INIT" | grep -q 'cloudflare-multi-account-mcp'; then
  echo "[PASS] MCP initialize 返回服务信息"
  PASS=$((PASS + 1))
else
  echo "[FAIL] MCP initialize 失败：$MCP_INIT"
  FAIL=$((FAIL + 1))
fi

# 13. MCP tools/list 应包含全部 7 个工具
MCP_TOOLS="$(curl -s -X POST "$BASE/mcp" \
  -H 'Authorization: Bearer smoke-mcp-token' -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}')"
TOOL_COUNT="$(echo "$MCP_TOOLS" | grep -o '"name":"cf_' | wc -l | tr -d ' ')"
check "MCP 返回 7 个工具" 7 "$TOOL_COUNT"

# 14. MCP 多账户：不指定账户应报错并提示候选
MCP_AMBIG="$(curl -s -X POST "$BASE/mcp" \
  -H 'Authorization: Bearer smoke-mcp-token' -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"cf_tunnels","arguments":{}}}')"
if echo "$MCP_AMBIG" | grep -q '请用 account 参数指定'; then
  echo "[PASS] MCP 多账户未指定时提示候选"
  PASS=$((PASS + 1))
else
  echo "[FAIL] MCP 多账户歧义处理不正确：$MCP_AMBIG"
  FAIL=$((FAIL + 1))
fi

# 15. MCP cf_accounts 不得泄露完整 token
MCP_ACCS="$(curl -s -X POST "$BASE/mcp" \
  -H 'Authorization: Bearer smoke-mcp-token' -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"cf_accounts","arguments":{}}}')"
if echo "$MCP_ACCS" | grep -q 'cfat_invalid_token_for_smoke'; then
  echo "[FAIL] MCP 账户列表泄露完整 token"
  FAIL=$((FAIL + 1))
else
  echo "[PASS] MCP 账户列表未泄露完整 token"
  PASS=$((PASS + 1))
fi

# 16. MCP search 工具可按关键词检索
MCP_SEARCH="$(curl -s -X POST "$BASE/mcp" \
  -H 'Authorization: Bearer smoke-mcp-token' -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"cf_search","arguments":{"keyword":"tunnel"}}}')"
if echo "$MCP_SEARCH" | grep -q 'cfd_tunnel'; then
  echo "[PASS] MCP search 能检索到 Tunnel 端点"
  PASS=$((PASS + 1))
else
  echo "[FAIL] MCP search 检索失败"
  FAIL=$((FAIL + 1))
fi

# 17. 账户写操作：新增
CREATE_BODY='{"name":"smoke-created","token":"cfut_smoketokentest1234","note":"脚本创建"}'
CREATE_CODE="$(curl -s -o "$TMPDIR/create.json" -w '%{http_code}' -b "$TMPDIR/cookies.txt" \
  -X POST "$BASE/api/accounts" -H 'Content-Type: application/json' --data-binary "$CREATE_BODY")"
check "新增账户返回 201" 201 "$CREATE_CODE"

# 18. 新增后列表应包含该账户
LIST_AFTER="$(curl -s -b "$TMPDIR/cookies.txt" "$BASE/api/accounts")"
if echo "$LIST_AFTER" | grep -q 'smoke-created'; then
  echo "[PASS] 新增的账户出现在列表中"
  PASS=$((PASS + 1))
else
  echo "[FAIL] 新增的账户未出现在列表"
  FAIL=$((FAIL + 1))
fi

# 19. 新增响应不得泄露完整 token
if grep -q 'cfut_smoketokentest1234' "$TMPDIR/create.json"; then
  echo "[FAIL] 新增响应泄露了完整 token"
  FAIL=$((FAIL + 1))
else
  echo "[PASS] 新增响应未泄露完整 token"
  PASS=$((PASS + 1))
fi

# 20. 重名应 409
DUP_CODE="$(curl -s -o /dev/null -w '%{http_code}' -b "$TMPDIR/cookies.txt" \
  -X POST "$BASE/api/accounts" -H 'Content-Type: application/json' --data-binary "$CREATE_BODY")"
check "重名新增返回 409" 409 "$DUP_CODE"

# 21. 账户级 token 缺 account_id 应 400
NOID_CODE="$(curl -s -o /dev/null -w '%{http_code}' -b "$TMPDIR/cookies.txt" \
  -X POST "$BASE/api/accounts" -H 'Content-Type: application/json' \
  --data-binary '{"name":"no-id-account","token":"cfat_bbbbbbbbbbbbbbbbbbbb"}')"
check "cfat_ 缺 account_id 返回 400" 400 "$NOID_CODE"

# 22. 修改备注
PATCH_CODE="$(curl -s -o /dev/null -w '%{http_code}' -b "$TMPDIR/cookies.txt" \
  -X PATCH "$BASE/api/accounts/smoke-created" \
  -H 'Content-Type: application/json' --data-binary '{"note":"已修改"}')"
check "修改账户返回 200" 200 "$PATCH_CODE"

# 23. 删除账户
DEL_CODE="$(curl -s -o /dev/null -w '%{http_code}' -b "$TMPDIR/cookies.txt" \
  -X DELETE "$BASE/api/accounts/smoke-created")"
check "删除账户返回 200" 200 "$DEL_CODE"

# 24. 删除最后一个账户应被拒绝（剩两个，删一个后剩一个，再删应失败）
curl -s -o /dev/null -b "$TMPDIR/cookies.txt" -X DELETE "$BASE/api/accounts/smoke-account-b"
LAST_CODE="$(curl -s -o /dev/null -w '%{http_code}' -b "$TMPDIR/cookies.txt" \
  -X DELETE "$BASE/api/accounts/smoke-account-a")"
check "删除最后一个账户返回 400" 400 "$LAST_CODE"

# 25. 写操作需要登录
NOAUTH_CODE="$(curl -s -o /dev/null -w '%{http_code}' -X POST "$BASE/api/accounts" \
  -H 'Content-Type: application/json' --data-binary "$CREATE_BODY")"
check "未登录新增账户返回 401" 401 "$NOAUTH_CODE"

# 26. 登出后会话失效
curl -s -o /dev/null -b "$TMPDIR/cookies.txt" -X POST "$BASE/api/logout"
check "登出后访问返回 401" 401 "$(code -b "$TMPDIR/cookies.txt" "$BASE/api/accounts")"

# 11. 首页应返回 HTML
if curl -s "$BASE/" | grep -qi '<html'; then
  echo "[PASS] 首页返回 HTML"
  PASS=$((PASS + 1))
else
  echo "[FAIL] 首页未返回 HTML"
  FAIL=$((FAIL + 1))
fi

echo
echo "通过 $PASS 项，失败 $FAIL 项"
[[ "$FAIL" -eq 0 ]]
