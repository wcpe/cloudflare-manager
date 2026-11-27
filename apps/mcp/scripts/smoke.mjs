// 冒烟测试：用假账户与桩 fetch 验证协议层、账户解析和错误处理，不接触真实 Cloudflare。
// 运行：node scripts/smoke.mjs
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { spawn } from 'node:child_process'
import { fileURLToPath } from 'node:url'

const results = []
function check(name, ok, detail = '') {
  results.push({ name, ok, detail })
  const mark = ok ? 'PASS' : 'FAIL'
  process.stdout.write(`[${mark}] ${name}${detail ? ` — ${detail}` : ''}\n`)
}

// 起一个子进程跑真实的 MCP 服务，通过 stdio 对话
function startServer(env) {
  // Windows 下 URL.pathname 会得到 "/D:/..."，必须用 fileURLToPath 转成合法路径
  //
  // 入口可用 MCP_ENTRY 覆盖：打包产物（dist/index.js）与源码入口
  // 走的是同一套协议逻辑，用同一个脚本验证两者行为一致。
  const entry = process.env.MCP_ENTRY
    ? resolve(process.env.MCP_ENTRY)
    : fileURLToPath(new URL('../src/index.js', import.meta.url))

  // 每个测试都必须指定自己的 CF_DB_PATH：
  // 否则会读到用户本机真实数据库（账户数与内容都不可控），
  // 「列出两个账户」这类断言必然失败。
  // 传空字符串表示「故意指向不存在的库」，用于验证缺库时的引导提示。
  const child = spawn(process.execPath, [entry], {
    env: { ...process.env, ...env },
    stdio: ['pipe', 'pipe', 'pipe'],
  })
  const pending = new Map()
  let buffer = ''

  child.stdout.on('data', (chunk) => {
    buffer += chunk.toString('utf8')
    let index
    while ((index = buffer.indexOf('\n')) >= 0) {
      const line = buffer.slice(0, index).trim()
      buffer = buffer.slice(index + 1)
      if (line === '') continue
      let message
      try {
        message = JSON.parse(line)
      } catch {
        continue
      }
      if (message.id !== undefined && pending.has(message.id)) {
        pending.get(message.id)(message)
        pending.delete(message.id)
      }
    }
  })

  let nextId = 1
  function request(method, params) {
    const id = nextId++
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error(`${method} 超时`)), 15000)
      pending.set(id, (message) => {
        clearTimeout(timer)
        resolve(message)
      })
      child.stdin.write(`${JSON.stringify({ jsonrpc: '2.0', id, method, params })}\n`)
    })
  }

  return { child, request, close: () => child.kill() }
}

// 按 Go 侧 internal/accounts 的建表语句初始化一个测试库。
// 表结构与 schemaSQL 保持一致，用于验证 MCP 的读取行为。
//
// rows 为要插入的账户；remark 与 note 同时存在，用来确认 remark 优先级。
async function seedSqlite(dbPath, rows = []) {
  const { DatabaseSync } = await import('node:sqlite')
  const db = new DatabaseSync(dbPath)
  try {
    db.exec(`
      CREATE TABLE IF NOT EXISTS accounts (
        id         INTEGER PRIMARY KEY AUTOINCREMENT,
        name       TEXT    NOT NULL UNIQUE COLLATE NOCASE,
        token      TEXT    NOT NULL,
        account_id TEXT    NOT NULL DEFAULT '',
        note        TEXT    NOT NULL DEFAULT '',
        remark      TEXT    NOT NULL DEFAULT '',
        last_used_at TEXT   NOT NULL DEFAULT '',
        created_at  TEXT    NOT NULL,
        updated_at  TEXT    NOT NULL
      );
    `)
    const stmt = db.prepare(
      `INSERT INTO accounts (name, token, account_id, note, remark, created_at, updated_at)
       VALUES (?, ?, ?, ?, ?, ?, ?)`,
    )
    for (const r of rows) {
      stmt.run(
        r.name,
        r.token,
        r.account_id ?? '',
        r.note ?? '',
        r.remark ?? '',
        '2026-01-01T00:00:00Z',
        '2026-01-01T00:00:00Z',
      )
    }
  } finally {
    db.close()
  }
}

const dir = mkdtempSync(join(tmpdir(), 'cfmcp-smoke-'))
// 主测试库：两个假账户。MCP 现在只认 SQLite，不再有文件回退。
const mainDb = join(dir, 'main.db')
await seedSqlite(mainDb, [
  { name: '公司A', token: 'cfut_fake_token_aaaaaaaaaaaa', account_id: 'acc_aaa' },
  { name: '个人', token: 'cfut_fake_token_bbbbbbbbbbbb', account_id: 'acc_bbb' },
])

const server = startServer({ CF_DB_PATH: mainDb })

try {
  // 1. 握手
  const init = await server.request('initialize', {
    protocolVersion: '2025-06-18',
    capabilities: {},
    clientInfo: { name: 'smoke', version: '1.0' },
  })
  check('initialize 返回协议版本', init.result?.protocolVersion === '2025-06-18', init.result?.protocolVersion)
  check('initialize 声明 tools 能力', init.result?.capabilities?.tools !== undefined)
  check('serverInfo 名称正确', init.result?.serverInfo?.name === 'cloudflare-manager-mcp')
  // 版本号由构建脚本从 package.json 注入；源码模式下走 dev 兜底值
  check(
    'serverInfo 版本非空',
    typeof init.result?.serverInfo?.version === 'string' && init.result.serverInfo.version.length > 0,
    init.result?.serverInfo?.version,
  )

  // 2. 工具清单
  const list = await server.request('tools/list', {})
  const names = (list.result?.tools ?? []).map((t) => t.name)
  check('tools/list 返回 8 个工具', names.length === 8, names.join(','))
  check('包含 cf_accounts', names.includes('cf_accounts'))
  check('包含 cf_request', names.includes('cf_request'))
  check('包含 cf_abuse_reports', names.includes('cf_abuse_reports'))
  check('包含 cf_search', names.includes('cf_search'))
  check('每个工具都有 inputSchema', (list.result?.tools ?? []).every((t) => t.inputSchema?.type === 'object'))
  check(
    'tools/list 未泄漏 handler',
    (list.result?.tools ?? []).every((t) => t.handler === undefined),
  )

  // 3. cf_accounts 不泄漏完整 token
  const accounts = await server.request('tools/call', { name: 'cf_accounts', arguments: {} })
  const accountsText = accounts.result?.content?.[0]?.text ?? ''
  check('cf_accounts 列出两个账户', accountsText.includes('公司A') && accountsText.includes('个人'))
  check(
    'cf_accounts 脱敏 token',
    !accountsText.includes('cfut_fake_token_aaaaaaaaaaaa') && accountsText.includes('…'),
  )
  check('cf_accounts 显示 account_id', accountsText.includes('acc_aaa'))

  // 4. 多账户未指定时报错并给出候选
  const ambiguous = await server.request('tools/call', {
    name: 'cf_tunnels',
    arguments: {},
  })
  check('多账户未指定时返回错误', ambiguous.result?.isError === true)
  check(
    '错误信息列出可账户名',
    String(ambiguous.result?.content?.[0]?.text ?? '').includes('公司A'),
  )

  // 5. 未知账户名
  const unknown = await server.request('tools/call', {
    name: 'cf_tunnels',
    arguments: { account: '不存在的账户' },
  })
  check('未知账户名报错', unknown.result?.isError === true)

  // 6. 斜杠开头的 DNS 名被拒绝（在发请求前就拦截）
  const badName = await server.request('tools/call', {
    name: 'cf_dns_write',
    arguments: { account: '公司A', zone: 'example.com', action: 'create', type: 'A', name: '/foo', content: '1.2.3.4' },
  })
  check('DNS 名称以斜杠开头被拒绝', badName.result?.isError === true)
  check(
    '拒绝信息说明应填完整记录名',
    String(badName.result?.content?.[0]?.text ?? '').includes('完整记录名'),
  )

  // 7. delete 缺 record_id
  const noId = await server.request('tools/call', {
    name: 'cf_dns_write',
    arguments: { account: '公司A', zone: 'example.com', action: 'delete' },
  })
  check('delete 缺 record_id 报错', noId.result?.isError === true)

  // 8. 数据库不存在时的引导
  //
  // 移除了文件回退后，缺库必须明确报错并给出补救方式，
  // 而不是退回到某份可能陈旧的 JSON（那会让用户以为账户丢了）。
  const missingServer = startServer({ CF_DB_PATH: join(dir, 'no-such', 'absent.db') })
  try {
    await missingServer.request('initialize', { protocolVersion: '2025-06-18', capabilities: {} })
    const missing = await missingServer.request('tools/call', { name: 'cf_accounts', arguments: {} })
    const text = String(missing.result?.content?.[0]?.text ?? '')
    check('缺数据库时给出路径提示', text.includes('未找到账户数据库'), text.slice(0, 60))
    check('缺数据库时提示启动 Web 服务', text.includes('cloudflare-manager'))

    const callMissing = await missingServer.request('tools/call', {
      name: 'cf_tunnels',
      arguments: { account: '公司A' },
    })
    const callText = String(callMissing.result?.content?.[0]?.text ?? '')
    check('缺数据库时工具调用也报错', callMissing.result?.isError === true)
    check('错误里不再提及 CF_ACCOUNTS_FILE', !callText.includes('CF_ACCOUNTS_FILE'))
  } finally {
    missingServer.close()
  }

  // 9. 空数据库（有表无账户）给出「去界面录入」的引导
  const emptyDb = join(dir, 'empty.db')
  await seedSqlite(emptyDb, [])
  const emptyServer = startServer({ CF_DB_PATH: emptyDb })
  try {
    await emptyServer.request('initialize', { protocolVersion: '2025-06-18', capabilities: {} })
    const empty = await emptyServer.request('tools/call', { name: 'cf_accounts', arguments: {} })
    const text = String(empty.result?.content?.[0]?.text ?? '')
    check('空库时提示还没有账户', text.includes('还没有账户'), text.slice(0, 60))
    check('空库时提示去界面录入', text.includes('录入'))
  } finally {
    emptyServer.close()
  }

  // 10. remark 优先于 note，且 account_id 能被读出
  const remarkDb = join(dir, 'remark.db')
  await seedSqlite(remarkDb, [
    {
      name: '库账户甲',
      token: 'cfut_fake_sqlite_1111111111',
      account_id: 'acc_sql_1',
      note: '被覆盖的note',
      remark: '库备注',
    },
  ])
  const remarkServer = startServer({ CF_DB_PATH: remarkDb })
  try {
    await remarkServer.request('initialize', { protocolVersion: '2025-06-18', capabilities: {} })
    const fromDb = await remarkServer.request('tools/call', { name: 'cf_accounts', arguments: {} })
    const text = String(fromDb.result?.content?.[0]?.text ?? '')
    check('从数据库读取账户', text.includes('库账户甲'))
    check('remark 优先于 note', text.includes('库备注') && !text.includes('被覆盖的note'))
    check('读出 account_id', text.includes('acc_sql_1'))
  } finally {
    remarkServer.close()
  }

  // 11. 只读模式拦截写操作
  const roServer = startServer({ CF_DB_PATH: mainDb, CF_READONLY: '1' })
  try {
    await roServer.request('initialize', { protocolVersion: '2025-06-18', capabilities: {} })
    const denied = await roServer.request('tools/call', {
      name: 'cf_dns_write',
      arguments: { account: '公司A', zone: 'example.com', action: 'delete', record_id: 'x' },
    })
    check(
      '只读模式拒绝写操作',
      String(denied.result?.content?.[0]?.text ?? '').includes('只读模式'),
    )
  } finally {
    roServer.close()
  }

  // 11. 未知方法返回 -32601
  const unknownMethod = await server.request('resources/list', {})
  check('未知方法返回 -32601', unknownMethod.error?.code === -32601)
} finally {
  server.close()
  rmSync(dir, { recursive: true, force: true })
}

const failed = results.filter((r) => !r.ok)
process.stdout.write(`\n${results.length - failed.length}/${results.length} 项通过\n`)
process.exit(failed.length === 0 ? 0 : 1)
