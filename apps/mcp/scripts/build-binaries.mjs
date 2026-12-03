// 交叉编译 5 个平台的 Go 二进制，放进对应平台包的 bin/ 目录。
//
// 设计要点：
//   1. CGO_ENABLED=0：SQLite 驱动用的是 modernc.org/sqlite（纯 Go 实现），
//      关掉 CGO 才能得到真正静态链接的产物，交叉编译也不需要目标平台的 C 工具链。
//   2. 版本号从主包 package.json 读，只保留一个真源；
//      用 -X main.version=<ver> 注入——Go 链接器对 main 包的变量用「main.包内变量名」形式。
//      （已实测：不加该参数时二进制报 dev，加了之后报注入值。）
//   3. 前端产物必须已存在，否则 embed 进去的是占位页；这一步在编译前检查，
//      失败信息比 Go 的 embed 报错清楚。
//
// 用法：
//   node scripts/build-binaries.mjs                     # 全部 5 个平台
//   node scripts/build-binaries.mjs --platform win32-x64 # 只编一个（本地开发常用）
//   node scripts/build-binaries.mjs --list               # 列出支持的平台
import { spawnSync } from 'node:child_process'
import { existsSync, readFileSync, statSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

// 脚本位于 <仓库>/apps/mcp/scripts，据此推导各层级目录
const scriptDir = dirname(fileURLToPath(import.meta.url))
const mcpRoot = resolve(scriptDir, '..')
const repoRoot = resolve(mcpRoot, '..', '..')
// Go 源码根目录；构建入口固定为 ./cmd/server
const goRoot = join(repoRoot, 'apps', 'web')

// 平台矩阵：npm 的 os/cpu 命名与 GOOS/GOARCH 的对应关系
const PLATFORMS = [
  { id: 'win32-x64', goos: 'windows', goarch: 'amd64', ext: '.exe' },
  { id: 'linux-x64', goos: 'linux', goarch: 'amd64', ext: '' },
  { id: 'linux-arm64', goos: 'linux', goarch: 'arm64', ext: '' },
  { id: 'darwin-x64', goos: 'darwin', goarch: 'amd64', ext: '' },
  { id: 'darwin-arm64', goos: 'darwin', goarch: 'arm64', ext: '' },
]

// ---------------- 参数解析 ----------------

const args = process.argv.slice(2)
const onlyIndex = args.indexOf('--platform')
// --platform 作为最后一个 token 时取值会是 undefined。
// 这种情况必须显式报错：否则会静默回落到「全量编译 5 个平台」，
// 本机只想编一个平台的人会莫名其妙等上几分钟。
const onlyPlatform = onlyIndex >= 0 ? args[onlyIndex + 1] : null

// --platform 后面没跟值：报用法错误而不是全量编译。
// 这段必须在 --help / --list 之前判断：否则 `--platform --list` 会先被
// --list 分支吃掉、静默列个表就退出，缺参的事实被掩盖。
if (onlyIndex >= 0 && (!onlyPlatform || onlyPlatform.startsWith('--'))) {
  console.error('--platform 需要一个平台标识作为参数。')
  console.error('')
  console.error('用法：node scripts/build-binaries.mjs --platform <id>')
  console.error(`可选：${PLATFORMS.map((p) => p.id).join('、')}`)
  process.exit(1)
}

if (args.includes('--help') || args.includes('-h')) {
  console.log('用法：node scripts/build-binaries.mjs [--platform <id>] [--list]')
  console.log('')
  console.log('支持的平台：')
  for (const p of PLATFORMS) console.log(`  ${p.id}  (GOOS=${p.goos} GOARCH=${p.goarch})`)
  process.exit(0)
}

if (args.includes('--list')) {
  for (const p of PLATFORMS) console.log(p.id)
  process.exit(0)
}

// 目标平台集合：全量，或由 --platform 收窄为一个
let targets = PLATFORMS
if (onlyPlatform) {
  const found = PLATFORMS.find((p) => p.id === onlyPlatform)
  if (!found) {
    console.error(`不支持的平台：${onlyPlatform}`)
    console.error(`可选：${PLATFORMS.map((p) => p.id).join('、')}`)
    process.exit(1)
  }
  targets = [found]
}

// ---------------- 前置检查 ----------------

// Go 工具链：缺了就明确说清楚，而不是让 spawn 抛一个 ENOENT
const goCheck = spawnSync('go', ['version'], { encoding: 'utf8', shell: false })
if (goCheck.error || goCheck.status !== 0) {
  console.error('未找到 Go 工具链。')
  console.error('请先安装 Go（>= 1.26）并确保 go 在 PATH 中，然后重试。')
  process.exit(1)
}
console.log(`Go 工具链：${goCheck.stdout.trim()}`)

// 前端产物：embed 目录若为空，编出来的二进制打开页面会 503
const webuiIndex = join(goRoot, 'internal', 'webui', 'dist', 'index.html')
if (!existsSync(webuiIndex)) {
  console.error('未找到前端产物，无法编译。')
  console.error(`缺失文件：${webuiIndex}`)
  console.error('请先在仓库根执行：pnpm build:ui')
  process.exit(1)
}

const pkg = JSON.parse(readFileSync(join(mcpRoot, 'package.json'), 'utf8'))
const version = pkg.version

// 主包与平台包的版本必须一致：npm 的 optionalDependencies 用固定版本解析，
// 不一致会导致安装时报「找不到匹配版本」。
console.log(`版本：${version}`)
console.log(`目标平台：${targets.map((t) => t.id).join('、')}`)
console.log('')

// ---------------- 逐平台编译 ----------------

const ldflags = `-s -w -X main.version=${version}`
const results = []

for (const target of targets) {
  const outDir = join(mcpRoot, 'platforms', `cloudflare-manager-mcp-${target.id}`, 'bin')
  // 平台包内固定用 cloudflare-manager[.exe]：这是 Go 侧的单二进制名，
  // 与包名区分开，用户在进程列表里看到的也是这个。
  const outFile = join(outDir, `cloudflare-manager${target.ext}`)

  // 平台包 bin/ 的核对：目录不存在说明脚手架缺了，报错比自动 mkdir 好——
  // 自动建目录会掩盖「平台包漏建」这种结构性错误。
  if (!existsSync(outDir)) {
    results.push({ target: target.id, ok: false, error: `平台包目录不存在：${outDir}` })
    console.error(`✗ ${target.id}：平台包目录不存在，请先创建 ${outDir}`)
    continue
  }

  console.log(`正在编译 ${target.id}（GOOS=${target.goos} GOARCH=${target.goarch}）…`)
  const startedAt = Date.now()

  const result = spawnSync(
    'go',
    ['build', '-trimpath', '-ldflags', ldflags, '-o', outFile, './cmd/server'],
    {
      cwd: goRoot,
      stdio: 'inherit',
      shell: false,
      env: {
        ...process.env,
        GOOS: target.goos,
        GOARCH: target.goarch,
        // 纯 Go 依赖链不需要 C 编译器；显式关掉可避免误用宿主机的 CGO
        CGO_ENABLED: '0',
      },
    },
  )

  if (result.status !== 0) {
    results.push({
      target: target.id,
      ok: false,
      error: `go build 退出码 ${result.status ?? 'null'}${result.signal ? `（信号 ${result.signal}）` : ''}`,
    })
    console.error(`✗ ${target.id} 编译失败\n`)
    continue
  }

  const size = statSync(outFile).size
  const seconds = ((Date.now() - startedAt) / 1000).toFixed(1)
  results.push({ target: target.id, ok: true, outFile, size, seconds })
  console.log(
    `✓ ${target.id}：${outFile}（${(size / 1024 / 1024).toFixed(1)} MB，${seconds}s）\n`,
  )
}

// ---------------- 汇总 ----------------

const failed = results.filter((r) => !r.ok)
console.log('—— 编译结果 ——')
for (const r of results) {
  if (r.ok) console.log(`✓ ${r.target}  ${(r.size / 1024 / 1024).toFixed(1)} MB`)
  else console.log(`✗ ${r.target}  ${r.error}`)
}

if (failed.length > 0) {
  console.error('')
  console.error(`有 ${failed.length} 个平台编译失败。`)
  process.exit(1)
}

console.log('')
console.log(`全部完成：${results.length} 个平台`)
console.log(`下一步：node scripts/smoke.mjs  # 验证本机平台的二进制可用`)
