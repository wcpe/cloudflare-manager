// Cloudflare REST API 客户端。
// 关键点：身份完全由每次请求的 Authorization 头决定，因此可在同一进程内按账户切换。
const API_BASE = 'https://api.cloudflare.com/client/v4'

// 输出上限，避免一次列表把上下文撑爆
export const MAX_OUTPUT_CHARS = 24000

function buildUrl(path, query) {
  const base = path.startsWith('http') ? path : `${API_BASE}${path.startsWith('/') ? '' : '/'}${path}`
  const url = new URL(base)
  if (query && typeof query === 'object') {
    for (const [key, value] of Object.entries(query)) {
      if (value === undefined || value === null || value === '') continue
      if (Array.isArray(value)) {
        for (const item of value) url.searchParams.append(key, String(item))
      } else {
        url.searchParams.set(key, String(value))
      }
    }
  }
  return url
}

// 只读模式：设置 CF_READONLY=1 后拒绝一切写操作，用于「只想查不想改」的场景
export function isReadOnly() {
  const flag = process.env.CF_READONLY
  return flag === '1' || flag === 'true'
}

const WRITE_METHODS = new Set(['POST', 'PUT', 'PATCH', 'DELETE'])

export class CloudflareError extends Error {
  constructor(message, { status, errors, result } = {}) {
    super(message)
    this.name = 'CloudflareError'
    this.status = status
    this.errors = errors
    this.result = result
  }
}

// 发起一次 Cloudflare API 请求。
// account 只需提供 token；重试仅针对 429，避免把写操作重放出意外副本。
export async function cfRequest(account, options = {}) {
  const { method = 'GET', path, query, body, timeoutMs = 30000 } = options
  const upper = String(method).toUpperCase()

  if (isReadOnly() && WRITE_METHODS.has(upper)) {
    throw new CloudflareError(`已启用只读模式（CF_READONLY），拒绝执行 ${upper} 请求`, {})
  }
  if (!account?.token) {
    throw new CloudflareError('账户缺少 token，无法调用 API', {})
  }

  const url = buildUrl(path, query)
  const init = {
    method: upper,
    headers: {
      Authorization: `Bearer ${account.token}`,
      'Content-Type': 'application/json',
      Accept: 'application/json',
    },
  }
  if (body !== undefined && upper !== 'GET' && upper !== 'HEAD') {
    init.body = JSON.stringify(body)
  }

  const maxAttempts = upper === 'GET' ? 3 : 1
  let lastError

  for (let attempt = 1; attempt <= maxAttempts; attempt += 1) {
    let response
    try {
      response = await fetch(url, { ...init, signal: AbortSignal.timeout(timeoutMs) })
    } catch (err) {
      // 网络层异常，指数退避后重试
      lastError = new CloudflareError(`请求 ${upper} ${url.pathname} 失败：${err.message}`, {})
      if (attempt < maxAttempts) {
        await sleep(500 * attempt)
        continue
      }
      throw lastError
    }

    if (response.status === 429 && attempt < maxAttempts) {
      const retryAfter = Number(response.headers.get('retry-after'))
      await sleep(Number.isFinite(retryAfter) && retryAfter > 0 ? retryAfter * 1000 : 1000 * attempt)
      continue
    }

    const text = await response.text()
    let payload = null
    if (text.trim() !== '') {
      try {
        payload = JSON.parse(text)
      } catch {
        // 非 JSON 响应（例如网关错误页），原样返回片段便于排查
        payload = null
      }
    }

    const ok = response.ok && (payload === null || payload.success !== false)
    if (!ok) {
      const errors = payload?.errors ?? []
      const detail =
        errors.length > 0
          ? errors.map((e) => `${e.code ?? '?'}: ${e.message ?? '未知错误'}`).join('；')
          : text.slice(0, 500) || `HTTP ${response.status}`
      throw new CloudflareError(`${upper} ${url.pathname} 失败（HTTP ${response.status}）：${detail}`, {
        status: response.status,
        errors,
      })
    }

    return {
      result: payload !== null && 'result' in payload ? payload.result : payload,
      resultInfo: payload?.result_info ?? null,
      status: response.status,
    }
  }

  throw lastError ?? new CloudflareError('请求失败', {})
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms))
}

// 判断是否为账户级 token（cfat 前缀由 Cloudflare 固定分配，服务端无法伪造）
export function looksLikeAccountToken(token) {
  return typeof token === 'string' && token.startsWith('cfat_')
}

// 解析 account_id：显式配置优先，否则用 /accounts 探测。
// 结果按 token 缓存，避免每次调用都多打一次请求。
const accountIdCache = new Map()

export async function resolveAccountId(account) {
  if (account.account_id) return account.account_id

  const cached = accountIdCache.get(account.token)
  if (cached) return cached

  const { result } = await cfRequest(account, { method: 'GET', path: '/accounts' })
  const list = Array.isArray(result) ? result : []
  if (list.length === 0) {
    throw new CloudflareError(
      `账户「${account.name}」无法自动探测 account_id：该 token 没有 Account Settings: Read 权限，或不属于任何账户。请在账户记录里显式填写 account_id`,
      {},
    )
  }
  if (list.length > 1) {
    const names = list.map((a) => `${a.name}(${a.id})`).join('、')
    throw new CloudflareError(
      `账户「${account.name}」的 token 可访问多个账户（${names}），请在账户记录里显式填写 account_id`,
      {},
    )
  }
  accountIdCache.set(account.token, list[0].id)
  return list[0].id
}

// 域名 -> zone_id 的解析与缓存，按 token + 域名隔离，防止跨账户串号
const zoneCache = new Map()

export async function resolveZoneId(account, zone) {
  const key = `${account.token}::${String(zone).toLowerCase()}`
  const cached = zoneCache.get(key)
  if (cached) return cached

  // 已经是 32 位十六进制则视为 zone_id 直接使用
  if (/^[0-9a-f]{32}$/i.test(String(zone))) {
    zoneCache.set(key, zone)
    return zone
  }

  const { result } = await cfRequest(account, {
    method: 'GET',
    path: '/zones',
    query: { name: zone, per_page: 50 },
  })
  const list = Array.isArray(result) ? result : []
  const match = list.find((z) => z.name?.toLowerCase() === String(zone).toLowerCase())
  if (!match) {
    throw new CloudflareError(
      `在当前账户下找不到域名「${zone}」。请确认该域名属于「${account.name}」，或 token 具备 Zone: Read 权限`,
      {},
    )
  }
  zoneCache.set(key, match.id)
  return match.id
}
