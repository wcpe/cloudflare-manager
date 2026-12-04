// 冒烟验证：确认本机平台的二进制存在、能跑、launcher 能正确解析并转发、MCP stdio 链路通。
//
// 分四层，每层失败的含义不同：
//   1. 二进制可执行   → 排除产物损坏、架构不匹配、权限缺失
//   2. 版本信息       → 排除 -ldflags 注入没生效（Go 侧 version 子命令可能尚未实现，允许 SKIP）
//   3. MCP stdio      → 排除协议实现问题（Go 侧 mcp 子命令可能尚未接线，允许 SKIP）
//   4. launcher 链路  → 确认 npm 实际入口的解析与转发没有损耗（这是本包的核心职责）
//
// 第 4 层刻意不直接跑二进制：用户实际用的是 launcher，只测二进制会漏掉
// createRequire 解析失败、spawn 参数丢失、退出码没透传这类问题。
//
// 关于进程清理：每个探测都设了超时，且超时后连子进程树一起杀掉。
// 虽然无参数运行现在会打印帮助后立即退出（不再隐式起服务），
// 但 mcp 子命令是常驻 stdio 服务、会等 stdin 关闭，仍需这道保险。
// 少了它会留下一堆占端口的孤儿进程。
import { spawn, spawnSync } from 'node:child_process'
import { existsSync, statSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const scriptDir = dirname(fileURLToPath(import.meta.url))
const mcpRoot = resolve(scriptDir, '..')

const platform = process.platform
const arch = process.arch === 'ia32' ? 'x86' : process.arch
const platformPackage = `cloudflare-manager-mcp-${platform}-${arch}`
const binaryName = platform === 'win32' ? 'cloudflare-manager.exe' : 'cloudflare-manager'
const binaryPath = join(mcpRoot, 'platforms', platformPackage, 'bin', binaryName)
const launcherPath = join(mcpRoot, 'bin', 'cloudflare-manager-mcp.js')

// 单次探测的超时上限。Go 二进制若按默认模式起服务会一直不退出，
// 靠这个上限兜底；够短以免整套冒烟拖太久。
const PROBE_TIMEOUT_MS = 6000

const checks = []
function record(name, status, detail) {
  checks.push({ name, status, detail })
  const icon = status === 'PASS' ? '✓' : status === 'SKIP' ? '○' : '✗'
  console.log(`${icon} ${name}：${detail}`)
}

// killTree 连子孙进程一起杀。
// Windows 上 child.kill() 只杀直接子进程，launcher 派生的 Go 进程会留下来占住端口，
// 所以走 taskkill /T；其余平台用 detached + 进程组的行为差异较大，
// 直接对进程组发 SIGKILL 即可（spawn 时设了 detached）。
function killTree(child) {
  if (!child || child.exitCode !== null) return
  if (platform === 'win32') {
    spawnSync('taskkill', ['/PID', String(child.pid), '/T', '/F'], {
      stdio: 'ignore',
      shell: false,
    })
    return
  }
  try {
    process.kill(-child.pid, 'SIGKILL')
  } catch {
    try {
      child.kill('SIGKILL')
    } catch {
      // 进程已退出，忽略
    }
  }
}

// runProbe 跑一次「可能会挂住」的命令，返回输出与退出码。
// 与 spawnSync 的区别：支持 stdin 输入、支持超时后清进程树、统一收集 stdout/stderr。
function runProbe(cmd, args, { stdin = null, timeoutMs = PROBE_TIMEOUT_MS } = {}) {
  return new Promise((resolvePromise) => {
    let stdout = ''
    let stderr = ''
    let settled = false

    const child = spawn(cmd, args, {
      stdio: ['pipe', 'pipe', 'pipe'],
      shell: false,
      // 非 Windows 上另开进程组，便于整组清理
      detached: platform !== 'win32',
    })

    const finish = (payload) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      resolvePromise(payload)
    }

    const timer = setTimeout(() => {
      killTree(child)
      finish({ ok: true, timedOut: true, code: null, stdout, stderr })
    }, timeoutMs)

    child.stdout.on('data', (d) => {
      stdout += d.toString()
    })
    child.stderr.on('data', (d) => {
      stderr += d.toString()
    })

    child.on('error', (err) => finish({ ok: false, error: err.message, stdout, stderr }))

    child.on('close', (code, signal) =>
      finish({ ok: true, timedOut: false, code, signal, stdout, stderr }),
    )

    // 子进程在我们写完之前就退出时，stdin 会 EPIPE。
    // 这是「子进程没读完输入就死了」的证据，不该让脚本自己崩掉，
    // 记到 stderr 里由判定逻辑给出结论（通常表现为零协议输出）。
    child.stdin.on('error', (err) => {
      stderr += `\n[smoke] 写入 stdin 失败（子进程可能提前退出）：${err.code ?? err.message}`
    })

    if (stdin !== null) child.stdin.write(stdin)
    child.stdin.end()
  })
}

// ---------------- 0. 前提检查 ----------------

console.log(`平台：${platform}-${arch}`)

if (!existsSync(binaryPath)) {
  console.error(`未找到当前平台的二进制：${binaryPath}`)
  console.error('')
  console.error('请先编译：')
  console.error(`  node scripts/build-binaries.mjs --platform ${platform}-${arch}`)
  process.exit(1)
}
const sizeMb = (statSync(binaryPath).size / 1024 / 1024).toFixed(1)
console.log(`二进制：${binaryPath}（${sizeMb} MB）`)
console.log('')

// ---------------- 1. 二进制可执行 ----------------

// 这一层只验证「能不能启动」。
//
// 无参数运行会打印帮助并以 0 退出（不再隐式启动服务），因此正常情况下
// 进程会很快结束、输出帮助文本。判据是「产生了预期的帮助输出」，
// 而不是「有任意输出」——Go 的 panic 也会往 stderr 写东西，
// 把 panic 当成「启动成功」是这一层最容易犯的错。
const startProbe = await runProbe(binaryPath, [], { timeoutMs: 4000 })
if (!startProbe.ok) {
  record('二进制可执行', 'FAIL', `无法启动：${startProbe.error}`)
} else {
  const combined = `${startProbe.stdout}${startProbe.stderr}`
  const noise = combined.trim()

  // panic / fatal error 是明确的进程级故障，必须先判
  const crashLine = noise
    .split('\n')
    .find((l) => /^panic:|^fatal error:|runtime error:/.test(l.trim()))

  if (crashLine) {
    record('二进制可执行', 'FAIL', `进程崩溃：${crashLine.trim().slice(0, 160)}`)
  } else if (noise.length === 0) {
    record(
      '二进制可执行',
      'FAIL',
      '启动后没有任何输出（既无帮助文本也无错误），无法确认二进制可用',
    )
  } else {
    // 无参必须打印用法说明：这是「无参显示 help」需求的回归防线。
    // 若哪天又变回隐式启动服务，这里会立刻失败。
    const header = startProbe.stdout.trim().split('\n')[0] ?? ''
    if (!/cloudflare-manager/.test(header) || !/用法/.test(startProbe.stdout)) {
      record('二进制可执行', 'FAIL', `无参数未打印帮助，首行：${header.slice(0, 160)}`)
    } else {
      record('二进制可执行', 'PASS', `无参数打印帮助并退出（退出码 ${startProbe.code}）`)
    }
  }
}

// ---------------- 2. 版本信息 ----------------

// Go 侧已实现 version 子命令，这里不再接受 SKIP：
// 三个写法里只要有一个返回版本号就算过，全部失败说明 CLI 分发或 ldflags 注入出了问题。
const VERSION_ARGS = [['version'], ['--version'], ['-v']]
let versionOk = null
const versionTried = []

for (const args of VERSION_ARGS) {
  const r = await runProbe(binaryPath, args)
  const out = `${r.stdout}${r.stderr}`.trim()
  versionTried.push(
    `[${args.join(' ')}] 退出码 ${r.code}${out ? `，输出 ${out.split('\n')[0].slice(0, 100)}` : '，无输出'}`,
  )
  // 退出码 0 且有输出，且输出里像版本号，才认作版本子命令
  if (r.ok && !r.timedOut && r.code === 0 && out && /\d+\.\d+|\bdev\b/i.test(out)) {
    versionOk = { args, out }
    break
  }
}

if (versionOk) {
  const printed = versionOk.out.split('\n')[0]
  // dev 说明构建时漏了 -ldflags 注入，这种二进制不该被当成可发布产物
  if (/\bdev\b/i.test(printed) && !/\d+\.\d+/.test(printed)) {
    record('版本信息', 'FAIL', `版本号仍是 dev，-ldflags 注入未生效：${printed}`)
  } else {
    record('版本信息', 'PASS', `${versionOk.args.join(' ')} → ${printed}`)
  }
} else {
  record('版本信息', 'FAIL', `version/--version/-v 均未返回版本号：${versionTried.join(' | ')}`)
}

// ---------------- 3. MCP stdio 协议 ----------------

const MCP_PAYLOAD = [
  {
    jsonrpc: '2.0',
    id: 1,
    method: 'initialize',
    params: {
      protocolVersion: '2025-06-18',
      capabilities: {},
      clientInfo: { name: 'smoke', version: '0' },
    },
  },
  { jsonrpc: '2.0', id: 2, method: 'tools/list' },
]
  .map((r) => JSON.stringify(r))
  .join('\n')
  .concat('\n')

// 严格解析 stdout：MCP 的 stdio 传输规定 stdout 只承载 JSON-RPC 帧，
// 任何非协议字节（日志、进度提示、BOM、空行以外的杂讯）都会让客户端解析失败。
// 所以这里不再「跳过不像 JSON 的行」——那等于替服务端掩盖了污染 stdout 的 bug。
// 返回的 invalid 列表就是违规行，可直接作为失败证据。
function parseJsonRpcLines(text) {
  const frames = []
  const invalid = []
  // 末尾的换行会产生一个空串，那不算违规行
  const lines = text.split(/\r?\n/)
  for (let i = 0; i < lines.length; i += 1) {
    const line = lines[i]
    if (line.trim() === '') continue
    try {
      const parsed = JSON.parse(line)
      // 只接受对象形态的 JSON-RPC 帧；裸数组/裸字面量都算污染
      if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
        invalid.push({ line: i + 1, text: line.slice(0, 120), reason: '不是 JSON-RPC 对象' })
        continue
      }
      frames.push(parsed)
    } catch {
      invalid.push({ line: i + 1, text: line.slice(0, 120), reason: '不是合法 JSON' })
    }
  }
  return { frames, invalid }
}

function judgeHandshake(result, label) {
  if (!result.ok) return { status: 'FAIL', detail: `启动失败：${result.error}` }

  // 超时意味着进程挂住、一句话没说。mcp 子命令已经实现，这只能是缺陷，不是「尚未接线」。
  if (result.timedOut) {
    const tail = `${result.stderr}`.trim().split('\n').pop() ?? ''
    return {
      status: 'FAIL',
      detail: `mcp 子命令在超时内没有任何协议应答${tail ? `（stderr 末行：${tail.slice(0, 160)}）` : '（stderr 也为空）'}`,
    }
  }

  const { frames, invalid } = parseJsonRpcLines(result.stdout)

  // stdout 污染优先于其它判断：这是协议硬约束，必须先修
  if (invalid.length > 0) {
    const sample = invalid
      .slice(0, 3)
      .map((v) => `第 ${v.line} 行「${v.text}」（${v.reason}）`)
      .join('；')
    return {
      status: 'FAIL',
      detail: `${label}的 stdout 混入了非 JSON-RPC 字节，共 ${invalid.length} 行：${sample}`,
    }
  }

  const init = frames.find((f) => f.id === 1)
  const tools = frames.find((f) => f.id === 2)

  // 零输出不再降级为 SKIP：mcp 子命令已实现，进程一句话没说就退出只能是缺陷。
  if (!init) {
    const hint = `${result.stdout}${result.stderr}`.trim()
    return {
      status: 'FAIL',
      detail: `未收到 initialize 响应（退出码 ${result.code}，stdout ${frames.length} 帧${hint ? `，输出：${hint.split('\n')[0].slice(0, 160)}` : '，无任何输出'}）`,
    }
  }

  if (init.error)
    return { status: 'FAIL', detail: `initialize 返回错误：${JSON.stringify(init.error)}` }
  if (!init.result) return { status: 'FAIL', detail: 'initialize 响应缺少 result' }
  if (!tools) return { status: 'FAIL', detail: '未收到 tools/list 响应' }
  if (tools.error)
    return { status: 'FAIL', detail: `tools/list 返回错误：${JSON.stringify(tools.error)}` }

  const list = tools.result?.tools
  if (!Array.isArray(list) || list.length === 0) {
    return { status: 'FAIL', detail: 'tools/list 返回的 tools 为空' }
  }

  const names = list
    .slice(0, 3)
    .map((t) => t.name)
    .join(', ')
  return {
    status: 'PASS',
    detail: `protocolVersion=${init.result.protocolVersion ?? '未声明'}，tools=${list.length}（${names}${list.length > 3 ? ', …' : ''}）`,
  }
}

const directHandshake = await runProbe(binaryPath, ['mcp'], { stdin: MCP_PAYLOAD })
const directJudge = judgeHandshake(directHandshake, '二进制')
record('二进制 MCP stdio', directJudge.status, directJudge.detail)

// ---------------- 4. launcher 链路 ----------------

// 4a. launcher 能把二进制拉起来：有启动日志即证明 createRequire 解析与 spawn 都成立。
// 与第 1 层同理，panic 也会往 stderr 写东西，必须单独排除。
const launcherStart = await runProbe(process.execPath, [launcherPath], { timeoutMs: 4000 })
if (!launcherStart.ok) {
  record('launcher 转发', 'FAIL', `无法启动：${launcherStart.error}`)
} else {
  const noise = `${launcherStart.stdout}${launcherStart.stderr}`.trim()
  const crashLine = noise
    .split('\n')
    .find((l) => /^panic:|^fatal error:|runtime error:/.test(l.trim()))

  if (crashLine) {
    record(
      'launcher 转发',
      'FAIL',
      `子进程崩溃（转发生效但目标进程自身有问题）：${crashLine.trim().slice(0, 140)}`,
    )
  } else if (noise.length === 0) {
    record('launcher 转发', 'FAIL', 'launcher 运行了但子进程没有任何输出，可能未真正启动')
  } else {
    record('launcher 转发', 'PASS', `子进程已运行并输出：${noise.split('\n')[0].slice(0, 120)}`)
  }
}

// 4b. launcher 的 MCP 链路与二进制一致：转发 stdout/stdin 无损
const launcherHandshake = await runProbe(process.execPath, [launcherPath, 'mcp'], {
  stdin: MCP_PAYLOAD,
})
const launcherJudge = judgeHandshake(launcherHandshake, 'launcher')
record('launcher MCP stdio', launcherJudge.status, launcherJudge.detail)

// 4c. 退出码透传：给一个不存在的子命令，launcher 的退出码必须等于二进制的退出码。
// 这是判断转发是否无损最直接的一条证据。
// Go 侧对未知命令用退出码 2，两边都必须得到同一个数字，任何一边挂住都算失败。
const directBogus = await runProbe(binaryPath, ['__smoke_unknown__'])
const launcherBogus = await runProbe(process.execPath, [launcherPath, '__smoke_unknown__'])
if (!directBogus.ok || !launcherBogus.ok) {
  record('launcher 退出码透传', 'FAIL', '无法比较：其中一方启动失败')
} else if (directBogus.timedOut || launcherBogus.timedOut) {
  record('launcher 退出码透传', 'FAIL', '未知子命令未按预期立即退出（进程挂住）')
} else if (directBogus.code === launcherBogus.code) {
  record('launcher 退出码透传', 'PASS', `两侧均为 ${directBogus.code}`)
} else {
  record(
    'launcher 退出码透传',
    'FAIL',
    `二进制 ${directBogus.code} ≠ launcher ${launcherBogus.code}`,
  )
}

// ---------------- 汇总 ----------------

console.log('')
console.log('—— 冒烟结果 ——')
for (const c of checks) {
  const icon = c.status === 'PASS' ? '✓' : c.status === 'SKIP' ? '○' : '✗'
  console.log(`${icon} [${c.status}] ${c.name}`)
}

const failed = checks.filter((c) => c.status === 'FAIL')
const skipped = checks.filter((c) => c.status === 'SKIP')

if (skipped.length > 0) {
  // 判定逻辑里已不再产生 SKIP；真出现说明有人新加了降级分支，提示一句免得它悄悄溜过去
  console.log('')
  console.log(`注意：${skipped.length} 项 SKIP。当前脚本设计上不应产生 SKIP，请检查判定逻辑。`)
}

if (failed.length > 0) {
  console.error('')
  console.error(`失败 ${failed.length} 项。`)
  process.exit(1)
}

console.log('')
console.log('冒烟通过。')
