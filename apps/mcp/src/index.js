// MCP stdio 传输层与协议实现（换行分隔的 JSON-RPC 2.0）。
// 刻意不引第三方 SDK：本服务持有多个账户的长期凭据，减少依赖面比复用现成库更重要。
import { createInterface } from 'node:readline'
import { callTool, TOOLS } from './tools.js'

// 版本号由构建脚本从 package.json 注入（见 scripts/build.mjs 的 define）。
// 这样发布版本的单一来源就是 package.json，不必手动同步两处。
const SERVER_INFO = {
  name: 'cloudflare-manager-mcp',
  version: typeof __VERSION__ !== 'undefined' ? __VERSION__ : '0.0.0-dev',
}

// 支持的协议版本，按新到旧排列；与客户端请求版本取交集
const SUPPORTED_PROTOCOLS = ['2025-06-18', '2025-03-26', '2024-11-05']

function send(message) {
  process.stdout.write(`${JSON.stringify(message)}\n`)
}

function reply(id, result) {
  send({ jsonrpc: '2.0', id, result })
}

function replyError(id, code, message) {
  send({ jsonrpc: '2.0', id, error: { code, message } })
}

// tools/list 只返回元数据；handler 不参与序列化
function serializeTools() {
  return TOOLS.map((tool) => ({
    name: tool.name,
    description: tool.description,
    inputSchema: tool.inputSchema,
  }))
}

async function handleRequest(message) {
  const { id, method, params } = message
  const isNotification = id === undefined || id === null

  switch (method) {
    case 'initialize': {
      const requested = params?.protocolVersion
      const protocolVersion = SUPPORTED_PROTOCOLS.includes(requested)
        ? requested
        : SUPPORTED_PROTOCOLS[0]
      reply(id, {
        protocolVersion,
        capabilities: { tools: { listChanged: false } },
        serverInfo: SERVER_INFO,
      })
      return
    }

    case 'notifications/initialized':
    case 'notifications/cancelled':
      // 通知无需响应
      return

    case 'ping':
      if (!isNotification) reply(id, {})
      return

    case 'tools/list':
      reply(id, { tools: serializeTools() })
      return

    case 'tools/call': {
      const name = params?.name
      const args = params?.arguments ?? {}
      const result = await callTool(name, args)
      reply(id, result)
      return
    }

    default:
      if (!isNotification) replyError(id, -32601, `未实现的方法：${method}`)
  }
}

function main() {
  const rl = createInterface({ input: process.stdin, crlfDelay: Infinity })

  // 在途请求集合；stdin 关闭后需要等它们全部应答才能退出
  const pending = new Set()
  pending.allSettled = () => Promise.allSettled([...pending])

  rl.on('line', (line) => {
    const trimmed = line.trim()
    if (trimmed === '') return
    let message
    try {
      message = JSON.parse(trimmed)
    } catch {
      // 无法解析时用 null id，符合 JSON-RPC 对解析错误的约定
      replyError(null, -32700, 'JSON 解析失败')
      return
    }
    // 逐条串行处理，避免并发写 stdout 造成帧交错
    const task = handleRequest(message).catch((err) => {
      const id = message?.id ?? null
      if (id !== null && id !== undefined) {
        replyError(id, -32603, `内部错误：${err?.message ?? err}`)
      }
    })
    // 记录在途请求，供 stdin 关闭时等待它们应答完毕
    pending.add(task)
    task.finally(() => pending.delete(task))
  })

  rl.on('close', () => {
    // 不能直接 process.exit：stdin 关闭时可能仍有调用在等待网络响应，
    // 提前退出会把「已读完输入但未应答」的请求整条丢掉。等这些调用落地后再退出。
    pending
      .allSettled()
      .then(() => process.exit(0))
      .catch(() => process.exit(0))
  })

  // stdout 是协议通道，任何意外输出都会破坏帧格式，因此日志一律走 stderr
  process.on('uncaughtException', (err) => {
    process.stderr.write(`[cloudflare-manager] 未捕获异常：${err?.stack ?? err}\n`)
  })
  process.on('unhandledRejection', (err) => {
    process.stderr.write(`[cloudflare-manager] 未处理的 Promise 拒绝：${err?.stack ?? err}\n`)
  })
}

main()
