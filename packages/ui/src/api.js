// 统一的 API 请求封装。
// 所有请求都带 Cookie（同源），并在 401 时抛出特定错误，
// 让上层可以统一跳回登录页。

export class ApiError extends Error {
  constructor(message, status) {
    super(message)
    this.name = 'ApiError'
    this.status = status
  }
}

export class UnauthorizedError extends ApiError {
  constructor(message) {
    super(message, 401)
    this.name = 'UnauthorizedError'
  }
}

// 在途请求计数。顶栏进度条据此显示「正在加载」。
// 用模块级计数而非 Context，因为 request 是普通函数，不属于任何组件。
let inflight = 0
const inflightListeners = new Set()

function bump(delta) {
  inflight = Math.max(0, inflight + delta)
  for (const fn of inflightListeners) fn(inflight)
}

// subscribeInflight 订阅在途请求数变化，返回取消函数。
export function subscribeInflight(callback) {
  inflightListeners.add(callback)
  // 立即推一次当前值，避免组件首次挂载时拿不到状态
  callback(inflight)
  return () => inflightListeners.delete(callback)
}

async function request(path, options = {}) {
  bump(1)
  try {
    return await doRequest(path, options)
  } finally {
    bump(-1)
  }
}

async function doRequest(path, options = {}) {
  let response
  try {
    response = await fetch(path, {
      credentials: 'same-origin',
      headers: { Accept: 'application/json' },
      ...options,
    })
  } catch (err) {
    // 网络层失败（服务未启动、连接被拒）
    throw new ApiError(`无法连接服务：${err.message}`, 0)
  }

  if (response.status === 401) {
    throw new UnauthorizedError('会话已失效，请重新登录')
  }

  let body = null
  const text = await response.text()
  if (text.trim() !== '') {
    try {
      body = JSON.parse(text)
    } catch {
      throw new ApiError(`响应格式错误（HTTP ${response.status}）`, response.status)
    }
  }

  if (!response.ok) {
    const message = body?.error?.message ?? `请求失败（HTTP ${response.status}）`
    throw new ApiError(message, response.status)
  }

  return body
}

const encode = (value) => encodeURIComponent(value)

// 校验账户名必须是字符串。
// 若调用方误传了对象（例如把事件对象当成参数），直接抛错比让它变成
// "[object Object]" 拼进 URL 更好定位。
function assertAccount(account) {
  if (typeof account !== 'string' || account.trim() === '') {
    throw new ApiError(
      `账户名必须是字符串，收到 ${Object.prototype.toString.call(account)}`,
      0,
    )
  }
  return account
}

export const api = {
  login(username, password) {
    return request('/api/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ username, password }),
    })
  },

  logout() {
    return request('/api/logout', { method: 'POST' })
  },

  me() {
    return request('/api/me')
  },

  // 设置页数据：数据库路径、限流状态、版本与数据规模。
  settings() {
    return request('/api/settings')
  },

  // 举报通告流：跨账户汇总，数据来自服务端持久化快照（不打 Cloudflare）。
  abuseFeed(limit) {
    const qs = Number.isFinite(limit) && limit > 0 ? `?limit=${limit}` : ''
    return request(`/api/abuse-feed${qs}`)
  },

  // 同上，但额外返回历史层（90 天以上）的明细。
  // 单独一个方法是为了让默认请求保持轻量：历史层只在用户主动展开时才需要。
  abuseFeedAll() {
    return request('/api/abuse-feed?include=all')
  },

  // 立即巡检全部账户。与后台巡检互斥，已在巡检时返回 409。
  inspectNow() {
    return request('/api/inspect', { method: 'POST' })
  },

  // 邮件通知配置。读取时不返回密码明文，只有 hasPassword 标记。
  mailSettings() {
    return request('/api/mail-settings')
  },

  // 保存邮件配置。password 省略或传空串表示「保持原密码不变」。
  saveMailSettings(patch) {
    return request('/api/mail-settings', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(patch),
    })
  },

  // 用当前已保存的配置发一封测试邮件。
  testMail() {
    return request('/api/mail-settings/test', { method: 'POST' })
  },

  accounts() {
    return request('/api/accounts')
  },

  // 侧边栏摘要：邮箱、域名缩略、Tunnel/举报计数与时间戳。
  // 会为每个账户打多次 Cloudflare API，调用方务必配合缓存使用。
  accountSummaries(names) {
    const qs = names?.length ? `?names=${names.map(encode).join(',')}` : ''
    return request(`/api/accounts/summaries${qs}`)
  },

  // 强制重新拉取摘要（较慢，每个账户 4 次 Cloudflare 调用）。
  // 默认接口返回本地快照，毫秒级。
  refreshAccountSummaries(names) {
    const namesQs = names?.length ? `names=${names.map(encode).join(',')}` : ''
    const qs = namesQs ? `?refresh=true&${namesQs}` : '?refresh=true'
    return request(`/api/accounts/summaries${qs}`)
  },

  // 主动清空服务端缓存。不带 account 清全部，带则只清该账户。
  refresh(account) {
    const qs = account ? `?account=${encode(account)}` : ''
    return request(`/api/refresh${qs}`, { method: 'POST' })
  },

  // 巡检告警。since 为上次拿到的最大 id，只取增量，避免重复推送。
  alerts(since) {
    const qs = Number.isFinite(since) && since > 0 ? `?since=${since}` : ''
    return request(`/api/alerts${qs}`)
  },

  // 快照历史。每次刷新/巡检都会追加一条，用于和过去对比。
  snapshotHistory(account, { limit = 30, diff = false } = {}) {
    const params = new URLSearchParams()
    if (limit) params.set('limit', String(limit))
    if (diff) params.set('diff', 'true')
    const qs = params.toString()
    return request(`/api/accounts/${encode(assertAccount(account))}/snapshot-history${qs ? `?${qs}` : ''}`)
  },

  // 所有账户的最新对比结果，概览页一次拿全。
  snapshotDiffs() {
    return request('/api/snapshot-diffs')
  },

  // 拉取单个账户的邮箱与用户名（从 Cloudflare 账户名解析）。
  fetchIdentity(account) {
    return request(`/api/accounts/${encode(assertAccount(account))}/fetch-identity`, {
      method: 'POST',
    })
  },

  // 读取账户的控制台登录密码明文。单独接口，便于审计。
  loginCredential(account) {
    return request(`/api/accounts/${encode(assertAccount(account))}/login-credential`)
  },

  // 批量拉取所有账户的身份信息。
  fetchAllIdentities() {
    return request('/api/accounts/fetch-identities', { method: 'POST' })
  },

  // R2 的 S3 兼容凭据。reveal=true 时返回明文（用于复制/导出）。
  r2Credentials({ reveal = false } = {}) {
    const qs = reveal ? '?reveal=true' : ''
    return request(`/api/r2-credentials${qs}`)
  },

  saveR2(accountId, { accessKey, secretKey, endpoint, note }) {
    return request(`/api/r2-credentials/${encode(accountId)}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ accessKey, secretKey, endpoint, note }),
    })
  },

  deleteR2(accountId) {
    return request(`/api/r2-credentials/${encode(accountId)}`, { method: 'DELETE' })
  },

  // 账户分组。单层结构，用于侧边栏分类与折叠。
  groups() {
    return request('/api/groups')
  },

  // 新建分组。parentId 为 0 或省略表示顶级，否则建为指定分组的子级。
  createGroup(name, parentId = 0) {
    return request('/api/groups', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name, parentId }),
    })
  },

  updateGroup(id, patch) {
    return request(`/api/groups/${encode(String(id))}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(patch),
    })
  },

  // 把分组移动到新的父级下。newParentId 为 0 表示移到顶级。
  moveGroup(id, newParentId) {
    return request(`/api/groups/${encode(String(id))}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ parentId: newParentId }),
    })
  },

  deleteGroup(id) {
    return request(`/api/groups/${encode(String(id))}`, { method: 'DELETE' })
  },

  // 批量保存拖拽结果。items 形如 [{ name, groupId, position }]。
  reorderAccounts(items) {
    return request('/api/accounts/reorder', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ items }),
    })
  },

  // R2 存储桶。账户未开通 R2 时返回 enabled=false，不是错误。
  r2Buckets(account) {
    return request(`/api/accounts/${encode(assertAccount(account))}/r2/buckets`)
  },

  // Workers 脚本与路由。
  workerScripts(account) {
    return request(`/api/accounts/${encode(assertAccount(account))}/workers/scripts`)
  },

  // 批量导入账户。逐条处理，返回每条的结果（created/skipped/failed）。
  importAccounts(items) {
    return request('/api/accounts/import', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ items }),
    })
  },

  // 单个账户的可复制文本。includeToken=true 时返回明文 token，
  // includePassword=true 时额外带上控制台登录密码。
  accountCopyText(account, { includeToken = false, includePassword = false } = {}) {
    const params = new URLSearchParams()
    if (includeToken) params.set('include_token', 'true')
    if (includePassword) params.set('include_password', 'true')
    const qs = params.toString() ? `?${params}` : ''
    return request(`/api/accounts/${encode(assertAccount(account))}/copy-text${qs}`)
  },

  zones(account) {
    return request(`/api/accounts/${encode(assertAccount(account))}/zones`)
  },

  dns(account, zone) {
    return request(
      `/api/accounts/${encode(assertAccount(account))}/dns?zone=${encode(zone)}`,
    )
  },

  tunnels(account) {
    return request(`/api/accounts/${encode(assertAccount(account))}/tunnels`)
  },

  tunnelConfig(account, tunnelId) {
    return request(
      `/api/accounts/${encode(assertAccount(account))}/tunnels/${encode(tunnelId)}/config`,
    )
  },

  // 覆盖写入 Tunnel 的 ingress 配置。只对 config_src=cloudflare 的 Tunnel 有效。
  updateTunnelConfig(account, tunnelId, ingress) {
    return request(
      `/api/accounts/${encode(assertAccount(account))}/tunnels/${encode(tunnelId)}/config`,
      {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ingress }),
      },
    )
  },

  createDns(account, zone, record) {
    return request(`/api/accounts/${encode(assertAccount(account))}/dns?zone=${encode(zone)}`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(record),
    })
  },

  updateDns(account, zone, recordId, patch) {
    return request(
      `/api/accounts/${encode(assertAccount(account))}/dns/${encode(recordId)}?zone=${encode(zone)}`,
      {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(patch),
      },
    )
  },

  deleteDns(account, zone, recordId) {
    return request(
      `/api/accounts/${encode(assertAccount(account))}/dns/${encode(recordId)}?zone=${encode(zone)}`,
      { method: 'DELETE' },
    )
  },

  // 举报查询。除 action 外所有参数都可选，未提供即不加该筛选条件。
  abuseReports(
    account,
    {
      action = 'received',
      status,
      type,
      mitigationStatus,
      search,
      domain,
      createdAfter,
      createdBefore,
      sort,
      page,
      perPage,
    } = {},
  ) {
    const params = new URLSearchParams({ action })
    if (status) params.set('status', status)
    if (type) params.set('type', type)
    if (mitigationStatus) params.set('mitigation_status', mitigationStatus)
    if (search) params.set('search', search)
    if (domain) params.set('domain', domain)
    if (createdAfter) params.set('created_after', createdAfter)
    if (createdBefore) params.set('created_before', createdBefore)
    if (sort) params.set('sort', sort)
    if (page) params.set('page', String(page))
    if (perPage) params.set('per_page', String(perPage))
    return request(`/api/accounts/${encode(assertAccount(account))}/abuse-reports?${params}`)
  },

  // 域名流量趋势。days 取 1~30，1 天为小时粒度，多天为日粒度。
  analytics(account, zone, days = 7) {
    return request(
      `/api/accounts/${encode(assertAccount(account))}/analytics?zone=${encode(zone)}&days=${days}`,
    )
  },

  // DNS 批量删除。逐条执行，返回每条的 ok/reason。
  bulkDeleteDns(account, zone, ids) {
    return request(
      `/api/accounts/${encode(assertAccount(account))}/dns/bulk-delete?zone=${encode(zone)}`,
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ids }),
      },
    )
  },

  // 跨账户全局搜索：域名、DNS 记录、Tunnel。
  globalSearch(query, accounts) {
    const params = new URLSearchParams({ q: query })
    if (accounts?.length) params.set('accounts', accounts.join(','))
    return request(`/api/search?${params}`)
  },

  abuseMitigations(account, reportId) {
    return request(
      `/api/accounts/${encode(assertAccount(account))}/abuse-reports/${encode(reportId)}/mitigations`,
    )
  },

  // 单条举报详情。列表接口不含举报理由、涉及作品与被举报 URL，展开详情时单独拉。
  abuseReportDetail(account, reportId) {
    return request(
      `/api/accounts/${encode(assertAccount(account))}/abuse-reports/${encode(reportId)}`,
    )
  },

  // 针对处置发起复议。appeals 是 [{ id, reason }]，reason 只能是
  // removed（内容已移除）或 misclassified（判定有误）。
  // 也可传 { type: 'counter_notice', data } 提交 DMCA 反通知。
  appealMitigations(account, reportId, payload) {
    return request(
      `/api/accounts/${encode(assertAccount(account))}/abuse-reports/${encode(reportId)}/mitigations/appeal`,
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      },
    )
  },

  createTunnel(account, { name, configSrc = 'cloudflare' }) {
    return request(`/api/accounts/${encode(assertAccount(account))}/tunnels`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name, config_src: configSrc }),
    })
  },

  tunnelToken(account, tunnelId) {
    return request(
      `/api/accounts/${encode(assertAccount(account))}/tunnels/${encode(tunnelId)}/token`,
    )
  },

  // 删除 Tunnel。有活跃连接时后端会拒绝，需带 force 才能强制删。
  deleteTunnel(account, tunnelId, { force = false } = {}) {
    const qs = force ? '?force=true' : ''
    return request(
      `/api/accounts/${encode(assertAccount(account))}/tunnels/${encode(tunnelId)}${qs}`,
      { method: 'DELETE' },
    )
  },
}
