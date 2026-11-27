// 账户凭据的读取。
//
// 唯一数据源是 SQLite 数据库——与 Web 服务共用的那一份。
// MCP 侧只读，写操作一律由 Go 服务负责，这里不持有任何写入路径。
//
// 这里刻意不保留「文件回退」：
// 早期版本支持 JSON/文本文件，但一旦数据库存在而文件是陈旧副本，
// 静默回退会给出错误答案（只看到部分账户）且不报错，
// 比直接失败更难排查。现在找不到库就明确报错。
import { existsSync, statSync } from 'node:fs'
import { createRequire } from 'node:module'
import { homedir } from 'node:os'
import { join, resolve } from 'node:path'

// ESM 下没有 require；node:sqlite 是内置模块，用 createRequire 同步加载最直接
const require = createRequire(import.meta.url)

// 用户本地应用数据目录。
// Windows 用 LOCALAPPDATA；其他平台按 XDG 惯例放在 ~/.local/share。
function localDataBase() {
  if (process.env.LOCALAPPDATA) return process.env.LOCALAPPDATA
  return join(homedir(), '.local', 'share')
}

// 数据库路径。CF_DB_PATH 优先，否则用与 Web 服务一致的默认位置。
//
// 两端必须指向同一个文件，否则会出现「在 Web 里加了账户，MCP 却看不到」。
export function databaseFilePath() {
  const custom = process.env.CF_DB_PATH
  if (custom) return resolve(custom)
  return join(localDataBase(), 'cloudflare-manager', 'data', 'cloudflare.db')
}

// 只暴露足以辨认账户的片段，任何时候都不返回完整 token
export function maskToken(token) {
  if (typeof token !== 'string' || token.length === 0) return '(空)'
  if (token.length <= 12) return '***'
  return `${token.slice(0, 8)}…${token.slice(-4)}`
}

// 规范化单条账户记录，顺带校验必需字段
function normalize(item) {
  if (!item || typeof item !== 'object') {
    throw new Error('账户记录不是对象')
  }
  const name = String(item.name ?? '').trim()
  const token = String(item.token ?? '').trim()
  if (!name) throw new Error('存在缺少 name 的账户记录')
  if (!token) throw new Error(`账户 ${name} 缺少 token`)
  return {
    name,
    token,
    account_id: item.account_id ? String(item.account_id).trim() : null,
    note: item.note ? String(item.note).trim() : null,
  }
}

// 读取并校验账户；返回 error 而不抛异常，便于在工具结果里友好提示。
//
// 数据库缺失或不可读时，error 会写明具体路径与补救方式——
// 用户看到的应该是「去启动 Web 服务录入账户」，而不是「没有账户」。
export function loadAccounts() {
  const dbFile = databaseFilePath()

  if (!existsSync(dbFile)) {
    return {
      source: 'sqlite',
      file: dbFile,
      accounts: [],
      error:
        `未找到账户数据库：${dbFile}\n` +
        '请先启动 Web 服务（cloudflare-manager）并在界面中录入账户，' +
        '或用环境变量 CF_DB_PATH 指定数据库位置。',
    }
  }

  try {
    // 空库是合法的中间状态（刚建库还没录入），但零字节文件通常是损坏，
    // 两种情况都往后走，由 SQL 查询给出结论。
    const accounts = loadFromSQLite(dbFile)
    if (accounts.length === 0) {
      return {
        source: 'sqlite',
        file: dbFile,
        accounts: [],
        error:
          `数据库中还没有账户：${dbFile}\n` +
          '请先启动 Web 服务（cloudflare-manager）并在界面中录入账户。',
      }
    }
    return { source: 'sqlite', file: dbFile, accounts, error: null }
  } catch (err) {
    return {
      source: 'sqlite',
      file: dbFile,
      accounts: [],
      error:
        `读取数据库失败：${dbFile}\n${err.message}\n` +
        '若数据库由更新版本的服务创建，请升级本包；' +
        '也可用环境变量 CF_DB_PATH 指向正确的文件。',
    }
  }
}

// 从 SQLite 读取账户。只读打开，不建表、不写、不加锁。
function loadFromSQLite(dbFile) {
  // 0 字节文件说明不是有效的 SQLite 库（可能是复制中断），
  // 提前给出可读的错误而不是让驱动抛 "file is not a database"。
  if (statSync(dbFile).size === 0) {
    throw new Error('数据库文件为空（0 字节），可能未正确创建')
  }

  const { DatabaseSync } = require('node:sqlite')
  const db = new DatabaseSync(dbFile, { readOnly: true })
  try {
    // 列名与 Go 侧 schemaSQL 保持一致；remark 优先于 note 展示
    const rows = db
      .prepare('SELECT name, token, account_id, note, remark FROM accounts ORDER BY id')
      .all()
    return rows.map((row) =>
      normalize({
        name: row.name,
        token: row.token,
        account_id: row.account_id,
        note: row.remark || row.note || '',
      }),
    )
  } finally {
    db.close()
  }
}

// 按名称或 account_id 查找账户。找不到返回 undefined。
export function findAccount(accounts, selector) {
  const key = String(selector ?? '')
    .trim()
    .toLowerCase()
  if (!key) return undefined

  return accounts.find(
    (a) => a.name.toLowerCase() === key || (a.account_id ?? '').toLowerCase() === key,
  )
}
