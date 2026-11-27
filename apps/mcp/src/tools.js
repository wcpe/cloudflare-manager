// MCP 工具定义与分发。
// 设计原则：读取类工具开箱即用；写入类工具必须显式传 account，把误操作面收窄。
import {
  cfRequest,
  CloudflareError,
  isReadOnly,
  looksLikeAccountToken,
  MAX_OUTPUT_CHARS,
  resolveAccountId,
  resolveZoneId,
} from './api.js'
import { findAccount, loadAccounts, maskToken } from './accounts.js'
import { ENDPOINTS, scopeOf } from './openapi-index.js'

// 统一把结果压成 MCP 的 content 结构，超长内容截断并标注
function textResult(data) {
  let text
  if (typeof data === 'string') {
    text = data
  } else {
    try {
      text = JSON.stringify(data, null, 2)
    } catch {
      text = String(data)
    }
  }
  if (text.length > MAX_OUTPUT_CHARS) {
    const omitted = text.length - MAX_OUTPUT_CHARS
    text = `${text.slice(0, MAX_OUTPUT_CHARS)}\n\n--- 已截断 ${omitted} 个字符 ---`
  }
  return { content: [{ type: 'text', text }] }
}

// 业务错误作为工具结果返回，而不是协议错误，便于 agent 自己纠正后重试
function errorResult(err) {
  const message = err instanceof CloudflareError ? err.message : `内部错误：${err?.message ?? err}`
  return { content: [{ type: 'text', text: `错误：${message}` }], isError: true }
}

// 账户清单的表格化输出，绝不回显完整 token
function formatAccountList(accounts) {
  if (accounts.length === 0) return '（未配置任何账户）'
  return accounts
    .map((a, i) => {
      const parts = [`${i + 1}. ${a.name}`, `token=${maskToken(a.token)}`]
      parts.push(`account_id=${a.account_id ?? '(运行时探测)'}`)
      if (looksLikeAccountToken(a.token)) parts.push('[账户级 token，仅限单账户]')
      if (a.note) parts.push(`备注=${a.note}`)
      return parts.join('  ')
    })
    .join('\n')
}

// 解析账户，失败时给出可操作的引导信息
function requireAccount(selector) {
  const { file, accounts, error } = loadAccounts()
  if (error) {
    // error 里已经写明了数据库路径与补救方式，这里不再追加文件相关的旧指引
    throw new CloudflareError(error)
  }
  const account = findAccount(accounts, selector)
  if (!account) {
    const names = accounts.map((a) => a.name).join('、')
    throw new CloudflareError(
      `数据库中不存在账户「${selector}」。可用账户：${names || '（空）'}\n` +
        `数据库：${file}`,
    )
  }
  return account
}

// 根据路径里是否含 {account_id} 决定要不要补齐前缀
function resolvePath(path, accountId) {
  let resolved = String(path)
  if (resolved.includes('{account_id}')) {
    resolved = resolved.replaceAll('{account_id}', accountId)
  }
  // 相对路径统一补成 /accounts/{id} 或直接作为全局路径
  if (!resolved.startsWith('/')) resolved = `/${resolved}`
  if (resolved.startsWith('/accounts/{') || resolved.startsWith('/zones/{')) {
    throw new CloudflareError(`路径中仍存在未替换的占位符：${resolved}`)
  }
  return resolved
}

const ACCOUNT_PARAM = {
  type: 'string',
  description: '账户名称（或 account_id）。配置了多个账户时必填；只有一个账户时可省略。',
}
const ZONE_PARAM = {
  type: 'string',
  description: '域名（如 example.com）或 zone_id。',
}

export const TOOLS = [
  {
    name: 'cf_accounts',
    description:
      '列出本机配置的所有 Cloudflare 账户（名称、脱敏 token、account_id、备注）。用于确认当前可操作哪些账户，以及账户名该怎么写。不返回完整 token。',
    inputSchema: { type: 'object', properties: {}, additionalProperties: false },
    handler: async () => {
      const { file, accounts, error } = loadAccounts()
      if (error) return textResult(`数据库：${file}\n${error}`)
      return textResult(`数据库：${file}\n\n${formatAccountList(accounts)}`)
    },
  },
  {
    name: 'cf_request',
    description:
      '对 Cloudflare REST API 发起任意请求，可跨账户切换。这是通用出口：先用 cf_request 调 GET 探索，再用 POST/PATCH/PUT/DELETE 修改。path 使用 /client/v4 之后的部分，例如 "/accounts/{account_id}/cfd_tunnel"（占位符会自动替换）或 "/zones/{zone_id}/dns_records"。会自动补 /v4 前缀并处理 Authorization。',
    inputSchema: {
      type: 'object',
      properties: {
        account: ACCOUNT_PARAM,
        method: {
          type: 'string',
          enum: ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'],
          description: 'HTTP 方法，默认 GET。',
        },
        path: {
          type: 'string',
          description: 'API 路径，不含 /client/v4，例如 "/accounts/{account_id}/tokens/verify"。',
        },
        query: { type: 'object', description: '查询参数对象，可选。', additionalProperties: true },
        body: { type: 'object', description: '请求体对象（POST/PUT/PATCH 时使用），可选。', additionalProperties: true },
      },
      required: ['path'],
      additionalProperties: false,
    },
    handler: async (args) => {
      const account = requireAccount(args.account)
      const method = String(args.method ?? 'GET').toUpperCase()
      // 先按需探测 account_id，但纯 /accounts 查询不需要
      const needsAccountId = String(args.path ?? '').includes('{account_id}')
      const accountId = needsAccountId ? await resolveAccountId(account) : null
      const path = resolvePath(args.path, accountId)

      const { result, resultInfo, status } = await cfRequest(account, {
        method,
        path,
        query: args.query,
        body: args.body,
      })

      const payload = resultInfo ? { status, result, result_info: resultInfo } : { status, result }
      return textResult(payload)
    },
  },
  {
    name: 'cf_tunnels',
    description:
      '列出指定账户下的 Cloudflare Tunnel（含 id、名称、状态、类型）。status 可用于判断连接健康度（healthy / degraded / down / inactive）。',
    inputSchema: {
      type: 'object',
      properties: {
        account: ACCOUNT_PARAM,
        status: {
          type: 'string',
          enum: ['healthy', 'degraded', 'down', 'inactive'],
          description: '按状态过滤，可选。',
        },
        name: { type: 'string', description: '按名称模糊过滤，可选。' },
      },
      additionalProperties: false,
    },
    handler: async (args) => {
      const account = requireAccount(args.account)
      const accountId = await resolveAccountId(account)
      const query = { is_deleted: false }
      if (args.status) query.status = args.status
      if (args.name) query.name = args.name

      const { result } = await cfRequest(account, {
        method: 'GET',
        path: `/accounts/${accountId}/cfd_tunnel`,
        query,
      })
      const list = Array.isArray(result) ? result : []
      if (list.length === 0) return textResult('（没有匹配的 Tunnel）')
      const rows = list.map((t) => ({
        id: t.id,
        name: t.name,
        status: t.status,
        tun_type: t.tun_type,
        config_src: t.config_src,
        created_at: t.created_at,
        connections: Array.isArray(t.connections) ? t.connections.length : 0,
      }))
      return textResult(rows)
    },
  },
  {
    name: 'cf_tunnel_config',
    description:
      '读取某个 Tunnel 的 ingress 配置（公网主机名 -> 本地服务的映射规则）。注意：只有 config_src 为 "cloudflare"（远程管理）的 Tunnel 才有服务端配置；local 模式的配置在各自机器的 config.yml 里，本工具看不到也改不了。参数 tunnel 可传 Tunnel 名称或 UUID。',
    inputSchema: {
      type: 'object',
      properties: {
        account: ACCOUNT_PARAM,
        tunnel: { type: 'string', description: 'Tunnel 名称或 UUID。' },
      },
      required: ['tunnel'],
      additionalProperties: false,
    },
    handler: async (args) => {
      const account = requireAccount(args.account)
      const accountId = await resolveAccountId(account)
      const tunnelId = await resolveTunnelId(account, accountId, args.tunnel)
      const { result } = await cfRequest(account, {
        method: 'GET',
        path: `/accounts/${accountId}/cfd_tunnel/${tunnelId}/configurations`,
      })
      if (!result || (result.config === undefined && result.source === undefined)) {
        return textResult(`该 Tunnel 没有远程配置（可能是 local 模式）：\n${JSON.stringify(result, null, 2)}`)
      }
      return textResult(result)
    },
  },
  {
    name: 'cf_dns_list',
    description: '列出某个域名下的 DNS 记录，可按名称或类型过滤。zone 可传域名或 zone_id。',
    inputSchema: {
      type: 'object',
      properties: {
        account: ACCOUNT_PARAM,
        zone: ZONE_PARAM,
        name: { type: 'string', description: '按记录名精确过滤，可选，如 www.example.com。' },
        type: {
          type: 'string',
          description: '按记录类型过滤，可选，如 A、AAAA、CNAME、TXT、MX。',
        },
      },
      required: ['zone'],
      additionalProperties: false,
    },
    handler: async (args) => {
      const account = requireAccount(args.account)
      const zoneId = await resolveZoneId(account, args.zone)
      const query = { per_page: 100 }
      if (args.name) query.name = args.name
      if (args.type) query.type = args.type

      const { result, resultInfo } = await cfRequest(account, {
        method: 'GET',
        path: `/zones/${zoneId}/dns_records`,
        query,
      })
      const list = Array.isArray(result) ? result : []
      if (list.length === 0) return textResult('（没有匹配的 DNS 记录）')
      const rows = list.map((r) => ({
        id: r.id,
        type: r.type,
        name: r.name,
        content: r.content,
        proxied: r.proxied,
        ttl: r.ttl,
        priority: r.priority,
      }))
      const meta = resultInfo ? `\n（共 ${resultInfo.total_count} 条，本次返回 ${rows.length} 条）` : ''
      return textResult({ records: rows, note: meta.trim() || undefined })
    },
  },
  {
    name: 'cf_dns_write',
    description:
      '创建、修改或删除一条 DNS 记录。这是写操作：会真实改动线上解析。action=create 需要 zone/type/name/content；action=update 需要 record_id 以及要改的字段；action=delete 只需 record_id。斜杠开头的名称会被拒绝，请填写完整记录名（如 www.example.com 或 example.com）。',
    inputSchema: {
      type: 'object',
      properties: {
        account: ACCOUNT_PARAM,
        zone: ZONE_PARAM,
        action: { type: 'string', enum: ['create', 'update', 'delete'], description: '操作类型。' },
        record_id: { type: 'string', description: 'update / delete 时的记录 ID。' },
        type: { type: 'string', description: 'create 时的记录类型，如 A、AAAA、CNAME、TXT。' },
        name: { type: 'string', description: '完整记录名，如 www.example.com。' },
        content: { type: 'string', description: '记录值，如 IP 地址或目标主机名。' },
        proxied: { type: 'boolean', description: '是否走 Cloudflare 代理（橙云），仅 A/AAAA/CNAME 有效。' },
        ttl: { type: 'number', description: 'TTL 秒数，1 表示自动。' },
        priority: { type: 'number', description: 'MX / SRV 优先级。' },
      },
      required: ['zone', 'action'],
      additionalProperties: false,
    },
    handler: async (args) => {
      const account = requireAccount(args.account)
      const action = String(args.action)

      // 所有入参校验都在发起网络请求之前完成：
      // 既避免无谓的 API 调用，也保证只读模式和命名约束不依赖远端返回顺序。
      if (args.name && String(args.name).trim().startsWith('/')) {
        throw new CloudflareError(
          `记录名不能以斜杠开头（收到 "${args.name}"）。请填写完整记录名，如 www.example.com`,
        )
      }
      if (action === 'delete' && !args.record_id) {
        throw new CloudflareError('delete 操作需要 record_id')
      }
      if (action === 'update' && !args.record_id) {
        throw new CloudflareError('update 操作需要 record_id')
      }
      if (!['create', 'update', 'delete'].includes(action)) {
        throw new CloudflareError(`未知的 action：${action}`)
      }
      if (isReadOnly()) {
        throw new CloudflareError(`已启用只读模式（CF_READONLY），拒绝执行 ${action} 操作`, {})
      }

      const zoneId = await resolveZoneId(account, args.zone)

      if (action === 'delete') {
        const { result } = await cfRequest(account, {
          method: 'DELETE',
          path: `/zones/${zoneId}/dns_records/${args.record_id}`,
        })
        return textResult({ deleted: result ?? { id: args.record_id } })
      }

      const body = {}
      for (const key of ['type', 'name', 'content', 'proxied', 'ttl', 'priority']) {
        if (args[key] !== undefined && args[key] !== null) body[key] = args[key]
      }

      if (action === 'create') {
        for (const required of ['type', 'name', 'content']) {
          if (body[required] === undefined) {
            throw new CloudflareError(`create 操作需要 ${required} 字段`)
          }
        }
        const { result } = await cfRequest(account, {
          method: 'POST',
          path: `/zones/${zoneId}/dns_records`,
          body,
        })
        return textResult({ created: result })
      }

      // 只剩 update
      if (Object.keys(body).length === 0) {
        throw new CloudflareError('update 操作至少要提供一个要修改的字段')
      }
      const { result } = await cfRequest(account, {
        method: 'PATCH',
        path: `/zones/${zoneId}/dns_records/${args.record_id}`,
        body,
      })
      return textResult({ updated: result })
    },
  },
  {
    name: 'cf_abuse_reports',
    description:
      '查询 Cloudflare 滥用举报（abuse reports）。默认查"别人举报我"的记录，包含举报单号、域名、类型（PHISH/DMCA/THREAT/TM/EMER 等）、状态、处置摘要、举报人与被举报 URL。action=submitted 改为查"我提交的举报"及其结果。注意：reports 为 null 表示当前没有生效中的举报，不是查询失败。',
    inputSchema: {
      type: 'object',
      properties: {
        account: ACCOUNT_PARAM,
        action: {
          type: 'string',
          enum: ['received', 'submitted'],
          description: 'received（默认）查针对本账户的举报；submitted 查本账户提交的举报。',
        },
        status: {
          type: 'string',
          enum: ['accepted', 'in_review'],
          description: 'received 时可按状态过滤：accepted（已认定）或 in_review（审核中）。',
        },
        type: {
          type: 'string',
          enum: ['PHISH', 'GEN', 'THREAT', 'DMCA', 'EMER', 'TM', 'REG_WHO', 'NCSEI', 'NETWORK'],
          description: 'received 时可按举报类型过滤，可选。',
        },
        detail: {
          type: 'boolean',
          description: '是否展开每条举报的详细字段（含提交人信息、被举报 URL、处置明细）。默认只给摘要。',
        },
      },
      additionalProperties: false,
    },
    handler: async (args) => {
      const account = requireAccount(args.account)
      const accountId = await resolveAccountId(account)
      const action = String(args.action ?? 'received')

      if (action === 'submitted') {
        const { result } = await cfRequest(account, {
          method: 'GET',
          path: `/accounts/${accountId}/abuse-reports/submitted`,
        })
        const list = Array.isArray(result?.reports) ? result.reports : []
        if (list.length === 0) return textResult('本账户尚未提交过任何举报。')
        return textResult(
          list.map((r) => ({
            id: r.id,
            domain: r.domain,
            status: r.status,
            cdate: r.cdate,
            denial_reason: r.denial_reason ?? undefined,
          })),
        )
      }

      const query = {}
      if (args.status) query.status = args.status
      if (args.type) query.type = args.type

      const { result } = await cfRequest(account, {
        method: 'GET',
        path: `/accounts/${accountId}/abuse-reports`,
        query,
      })

      // 接口在没有举报时返回 reports: null，需要与「查询失败」区分开
      const list = Array.isArray(result?.reports) ? result.reports : null
      if (list === null) {
        const filterDesc = [args.status, args.type].filter(Boolean).join('/')
        return textResult(
          filterDesc
            ? `本账户没有符合条件（${filterDesc}）的生效举报。`
            : '本账户当前没有任何生效中的滥用举报。',
        )
      }
      if (list.length === 0) return textResult('（举报列表为空）')

      if (args.detail) return textResult(list)

      return textResult(
        list.map((r) => {
          const m = r.mitigation_summary ?? {}
          return {
            id: r.id,
            domain: r.domain,
            type: r.type,
            status: r.status,
            cdate: r.cdate,
            处置: {
              已确认URL: m.accepted_url_count,
              生效措施: m.active_count,
              审核中: m.in_review_count,
              待生效: m.pending_count,
              已转交主机商: m.external_host_notified,
            },
            等待期内: r.has_pending_notice ?? undefined,
            理由: r.justification ?? undefined,
            涉及作品或品牌: r.original_work ?? undefined,
            举报人: r.submitter?.company ?? r.submitter?.name ?? undefined,
            URL数: Array.isArray(r.urls) ? r.urls.length : undefined,
          }
        }),
      )
    },
  },
  {
    name: 'cf_search',
    description:
      '按关键词检索 Cloudflare API 端点，返回方法、路径、摘要与所需权限。用于在不确定该调哪个接口时定位端点，找到后用 cf_request 执行。支持中文关键词（如"缓存""证书""举报"）与英文（如 dns、tunnel、r2）。可按方法或作用域过滤。',
    inputSchema: {
      type: 'object',
      properties: {
        keyword: {
          type: 'string',
          description: '关键词，匹配路径与摘要。多词用空格分隔，全部命中才返回。留空则列出全部端点。',
        },
        method: {
          type: 'string',
          enum: ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'],
          description: '只返回指定 HTTP 方法的端点，可选。',
        },
        scope: {
          type: 'string',
          enum: ['accounts', 'zones', 'user', 'global'],
          description: '只看某一作用域的端点，可选。accounts=账户级，zones=域名级。',
        },
        limit: {
          type: 'number',
          description: '最多返回条数，默认 30，上限 200。',
        },
      },
      additionalProperties: false,
    },
    handler: async (args) => {
      const keywords = String(args.keyword ?? '')
        .toLowerCase()
        .split(/\s+/)
        .filter(Boolean)

      const limit = Math.min(Math.max(Number(args.limit) || 30, 1), 200)
      const method = args.method ? String(args.method).toUpperCase() : null
      const scopePrefix = {
        accounts: '/accounts/',
        zones: '/zones/',
        user: '/user/',
        global: null,
      }
      const wantScope = args.scope ? scopePrefix[args.scope] : undefined

      const matched = ENDPOINTS.filter(([m, path, summary]) => {
        if (method && m !== method) return false
        // global 表示不属于 accounts/zones/user 的路径
        if (args.scope === 'global') {
          if (path.startsWith('/accounts/') || path.startsWith('/zones/') || path.startsWith('/user/')) {
            return false
          }
        } else if (wantScope && !path.startsWith(wantScope)) {
          return false
        }
        if (keywords.length === 0) return true
        const haystack = `${m} ${path} ${summary}`.toLowerCase()
        return keywords.every((kw) => haystack.includes(kw))
      })

      if (matched.length === 0) {
        return textResult(
          `没有匹配「${args.keyword ?? ''}」的端点。\n` +
            '可尝试更短的关键词，或去掉 method/scope 过滤。也可用 cf_request 直接尝试已知路径。',
        )
      }

      const shown = matched.slice(0, limit)
      const lines = shown.map(([m, path, summary, perm]) => {
        const parts = [`${m.padEnd(6)} ${path}`, `       ${summary}`]
        parts.push(`       作用域：${scopeOf(path)}`)
        if (perm && perm !== '—') parts.push(`       权限：${perm}`)
        return parts.join('\n')
      })

      const footer =
        matched.length > shown.length
          ? `\n\n共 ${matched.length} 条匹配，已显示前 ${shown.length} 条。可缩小关键词或提高 limit。`
          : `\n\n共 ${matched.length} 条匹配。`

      return textResult(lines.join('\n\n') + footer)
    },
  },
]

// Tunnel 名称 -> UUID 的转换，便于直接用人类可读的名字调用
async function resolveTunnelId(account, accountId, tunnel) {
  const value = String(tunnel).trim()
  if (/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(value)) {
    return value
  }
  const { result } = await cfRequest(account, {
    method: 'GET',
    path: `/accounts/${accountId}/cfd_tunnel`,
    query: { name: value, is_deleted: false },
  })
  const list = Array.isArray(result) ? result : []
  const exact = list.filter((t) => t.name === value)
  if (exact.length === 1) return exact[0].id
  if (exact.length > 1) {
    throw new CloudflareError(
      `找到多个名为「${value}」的 Tunnel，请改用 UUID：${exact.map((t) => t.id).join('、')}`,
    )
  }
  throw new CloudflareError(`当前账户下找不到名为「${value}」的 Tunnel`)
}

export const TOOL_MAP = new Map(TOOLS.map((tool) => [tool.name, tool]))

// 调用工具：把异常转成工具级错误，保证 MCP 会话不中断
export async function callTool(name, args) {
  const tool = TOOL_MAP.get(name)
  if (!tool) {
    return { content: [{ type: 'text', text: `错误：未知工具 ${name}` }], isError: true }
  }
  try {
    return await tool.handler(args ?? {})
  } catch (err) {
    return errorResult(err)
  }
}
