#!/usr/bin/env node
// cloudflare-manager-mcp 的 npm 启动壳。
//
// 本包不含任何业务逻辑：真正的实现是一个预编译的 Go 二进制，
// 按平台由 optionalDependencies 里对应的平台包提供（esbuild 模式）。
// 这里只做三件事：定位二进制、启动它、把参数与退出码原样转发。
//
// 之所以不在 Node 里做任何工作：Go 二进制与 Web 服务共用同一份 SQLite 与
// Cloudflare 客户端代码，两条实现路径迟早会分叉；让 Node 只当薄壳，
// 行为就只有唯一真源。
import { spawn } from 'node:child_process'
import { createRequire } from 'node:module'
import { existsSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

// 与 package.json 的 name 保持一致：平台包名由它加后缀拼出
const PACKAGE_NAME = 'cloudflare-manager-mcp'

// 本文件位于 <包根>/bin/，包根是上一级
const pkgRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..')

// normalizeArch：Node 与 Go 对 32 位 x86 的叫法不同，这里统一成 npm 惯用的名字。
// 目前只发布 64 位平台，保留映射是为了让错误提示能准确说出「你的平台是什么」。
function normalizeArch(arch) {
  if (arch === 'ia32') return 'x86'
  return arch
}

const platform = process.platform
const arch = normalizeArch(process.arch)
const platformPackage = `${PACKAGE_NAME}-${platform}-${arch}`

// 二进制文件名：Windows 带 .exe，其余平台无后缀。
// 用 Go 侧的单二进制名（cloudflare-manager）而不是包名，
// 这样进程列表、日志里的可执行文件名与 Web 服务版本一致。
const binaryName = platform === 'win32' ? 'cloudflare-manager.exe' : 'cloudflare-manager'

// resolveFromPlatformPackage 先尝试从已安装的平台包里定位二进制。
// 用 createRequire 而不是 import：平台包是纯数据包（没有入口 JS），
// 只有 require.resolve 才能解析它的任意子路径。
function resolveFromPlatformPackage() {
  const require = createRequire(import.meta.url)
  let pkgJsonPath
  try {
    pkgJsonPath = require.resolve(`${platformPackage}/package.json`)
  } catch {
    // 解析失败通常有两种原因，交给调用方统一报错：
    //   1) 当前平台没有对应发行包
    //   2) 安装时加了 --no-optional / --omit=optional，可选依赖被跳过
    return null
  }
  return join(dirname(pkgJsonPath), 'bin', binaryName)
}

// resolveFromLocalBuild 是开发环境回退。
// 顺序很关键：先看平台包 bin/（scripts/build-binaries.mjs 的产物，一定是最新的），
// 再看仓库根（apps/web 的 pnpm build 产物）。
// 反过来会踩坑：仓库根的二进制可能是很久以前的旧构建、还没有 mcp 子命令，
// 但它会抢先命中，让开发时看起来像是改的代码没生效。
function resolveFromLocalBuild() {
  // Windows 上只认 .exe，其余平台只认无后缀，避免拿错平台的产物
  const name = platform === 'win32' ? 'cloudflare-manager.exe' : 'cloudflare-manager'
  const candidates = [
    // 平台包里的产物：build-binaries 刚编译出来的，优先
    join(pkgRoot, 'platforms', platformPackage, 'bin', name),
    // 仓库根：apps/web 的 pnpm build 产物，作为兜底
    join(pkgRoot, '..', '..', name),
  ]
  for (const candidate of candidates) {
    if (existsSync(candidate)) return candidate
  }
  return null
}

const fromPackage = resolveFromPlatformPackage()

let binaryPath
let isDevFallback = false

if (fromPackage && existsSync(fromPackage)) {
  binaryPath = fromPackage
} else {
  // 平台包装上了但 bin/ 里没东西，也算缺失——继续往下走开发回退
  const fromLocal = resolveFromLocalBuild()
  if (fromLocal) {
    binaryPath = fromLocal
    isDevFallback = true
  }
}

if (!binaryPath) {
  const details = fromPackage
    ? `已安装 ${platformPackage}，但其中缺少二进制：${fromPackage}`
    : `未安装 ${platformPackage}`

  console.error(
    [
      `[cloudflare-manager-mcp] 找不到适用于当前平台的二进制。`,
      ``,
      `  当前平台：${platform}-${arch}`,
      `  期望的平台包：${platformPackage}`,
      `  原因：${details}`,
      ``,
      `可能的原因与处理方式：`,
      `  1. 当前平台不在支持列表内。`,
      `     已支持：win32-x64、linux-x64、linux-arm64、darwin-x64、darwin-arm64`,
      `  2. 安装时跳过了可选依赖（npm/pnpm 的 --no-optional、--omit=optional）。`,
      `     请重新安装：npm i -g ${PACKAGE_NAME}`,
      `  3. 从源码开发但还没构建。`,
      `     请在仓库根执行：pnpm build  （或 pnpm --filter ${PACKAGE_NAME} build:binaries）`,
    ].join('\n'),
  )
  process.exit(1)
}

if (isDevFallback) {
  // 只在开发回退时提示，正常安装路径保持安静，避免污染 MCP 的 stderr 日志
  console.error(`[cloudflare-manager-mcp] 开发模式：使用本地构建 ${binaryPath}`)
}

// stdio 三通道全部 inherit：
// MCP 用 stdin/stdout 传输 JSON-RPC，任何中间的管道或改写都会破坏协议；
// 日志走 stderr，也必须原样透传给用户。
const child = spawn(binaryPath, process.argv.slice(2), {
  stdio: 'inherit',
  // Windows 上不需要 shell，且用 shell 会引入引号转义问题
  shell: false,
})

// 把中断信号转发给子进程，让 Go 侧有机会优雅关闭。
// 不在这里直接退出：退出码由子进程的 exit 事件统一处理，避免出现两套退出路径。
for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP']) {
  process.on(signal, () => {
    if (!child.killed) child.kill(signal)
  })
}

child.on('error', (err) => {
  console.error(`[cloudflare-manager-mcp] 启动二进制失败：${err.message}`)
  console.error(`[cloudflare-manager-mcp] 路径：${binaryPath}`)
  process.exit(1)
})

child.on('exit', (code, signal) => {
  if (signal) {
    // 被信号终止时没有数字退出码，按 shell 惯例折算成 128+信号序号；
    // 拿不到序号（或序号为 0）就退 1，总之不能假装成功。
    const signals = { SIGHUP: 1, SIGINT: 2, SIGTERM: 15, SIGKILL: 9 }
    const signalNumber = signals[signal] ?? 0
    process.exit(signalNumber > 0 ? 128 + signalNumber : 1)
  }
  // 原样透传退出码，MCP 客户端据此判断服务是否正常退出
  process.exit(code ?? 0)
})
