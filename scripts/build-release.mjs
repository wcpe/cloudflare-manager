// 构建「免 Node」独立发布产物：按平台交叉编译带版本号的单二进制。
//
// 与 build-binaries.mjs 的区别（两者是互补的，不是重复）：
//   - build-binaries.mjs 把产物放进各平台包的 bin/，供 npm 的 optionalDependencies
//     按平台自动分发；文件名固定为 cloudflare-manager[.exe]，用户看到的是 npm 安装结果。
//   - 本脚本产出可直接下载的 Release 资产，文件名带平台与版本（如
//     cloudflare-manager-win32-x64-v0.1.0.exe），用户放到 PATH 即可使用，
//     完全不需要 Node。
//
// 两者的二进制来自同一份 Go 源码、同一套 ldflags，因此行为一致——
// 这是刻意的：两条分发通道若行为分叉，排查问题时将无从判断用户装的是哪一个。
//
// 为什么需要这条通道：npm 的 bin 机制会把入口硬编码成 `node <js>`，
// 无法让 `cfm` 直接指向裸 exe。想省掉 Node 启动开销，就只能绕开 npm 分发。
//
// 用法：
//   node scripts/build-release.mjs                    # 全部平台
//   node scripts/build-release.mjs --platform win32-x64
//   node scripts/build-release.mjs --list
import { spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync, rmSync, statSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const scriptDir = dirname(fileURLToPath(import.meta.url))
// 本脚本位于 <仓库根>/scripts，上一级就是仓库根
const repoRoot = resolve(scriptDir, '..')
const goRoot = join(repoRoot, 'apps', 'web')
const mcpRoot = join(repoRoot, 'apps', 'mcp')
// 产物集中放这里，便于整体上传为 Release 资产
const outRoot = join(repoRoot, 'dist', 'release')

// 平台矩阵与 apps/mcp/scripts/build-binaries.mjs 保持一致。
// 若那边新增平台，这里必须同步——两条通道的平台覆盖范围不同会让人困惑。
const PLATFORMS = [
  { id: 'win32-x64', goos: 'windows', goarch: 'amd64', ext: '.exe' },
  { id: 'linux-x64', goos: 'linux', goarch: 'amd64', ext: '' },
  { id: 'linux-arm64', goos: 'linux', goarch: 'arm64', ext: '' },
  { id: 'darwin-x64', goos: 'darwin', goarch: 'amd64', ext: '' },
  { id: 'darwin-arm64', goos: 'darwin', goarch: 'arm64', ext: '' },
]

const args = process.argv.slice(2)
const onlyIndex = args.indexOf('--platform')
const onlyPlatform = onlyIndex >= 0 ? args[onlyIndex + 1] : null

// --platform 后缺值时必须报错：静默回落到全量编译会让人白等几分钟。
if (onlyIndex >= 0 && (!onlyPlatform || onlyPlatform.startsWith('--'))) {
  console.error('--platform 需要一个平台标识作为参数。')
  console.error('')
  console.error('用法：node scripts/build-release.mjs --platform <id>')
  console.error(`可选：${PLATFORMS.map((p) => p.id).join('、')}`)
  process.exit(1)
}

if (args.includes('--help') || args.includes('-h')) {
  console.log('用法：node scripts/build-release.mjs [--platform <id>] [--list]')
  console.log('')
  console.log('产出带版本号的单二进制，作为免 Node 的独立发布资产。')
  console.log(`输出目录：${outRoot}`)
  process.exit(0)
}

if (args.includes('--list')) {
  for (const p of PLATFORMS) console.log(p.id)
  process.exit(0)
}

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

// Go 工具链缺失时给明确指引，而不是让 spawn 抛 ENOENT
const goCheck = spawnSync('go', ['version'], { encoding: 'utf8', shell: false })
if (goCheck.error || goCheck.status !== 0) {
  console.error('未找到 Go 工具链。')
  console.error('请先安装 Go（>= 1.26）并确保 go 在 PATH 中，然后重试。')
  process.exit(1)
}

// 前端产物必须已存在，否则 embed 进去的是占位页
const webuiIndex = join(goRoot, 'internal', 'webui', 'dist', 'index.html')
if (!existsSync(webuiIndex)) {
  console.error('未找到前端产物，无法编译。')
  console.error(`缺失文件：${webuiIndex}`)
  console.error('请先在仓库根执行：pnpm build:ui')
  process.exit(1)
}

// 版本号只从 apps/mcp/package.json 读，保持单一真源
const pkg = JSON.parse(readFileSync(join(mcpRoot, 'package.json'), 'utf8'))
const version = pkg.version

console.log(`版本：${version}`)
console.log(`目标平台：${targets.map((t) => t.id).join('、')}`)
console.log('')

mkdirSync(outRoot, { recursive: true })

const ldflags = `-s -w -X main.version=${version}`
const results = []

for (const target of targets) {
  // 文件名带平台与版本：下载后能一眼看出这是哪个平台、哪个版本，
  // 避免用户把 darwin 包当 linux 用这种低级但常见的错误。
  const fileName = `cloudflare-manager-${target.id}-v${version}${target.ext}`
  const outFile = join(outRoot, fileName)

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
        // 纯 Go 依赖链（modernc.org/sqlite）不需要 C 工具链，关掉 CGO 才能静态链接
        CGO_ENABLED: '0',
      },
    },
  )

  if (result.status !== 0) {
    // 编译失败时删掉可能的半成品，避免它被误当可用产物上传
    if (existsSync(outFile)) rmSync(outFile, { force: true })
    results.push({ target: target.id, ok: false, error: `go build 退出码 ${result.status ?? 'null'}` })
    console.error(`✗ ${target.id} 编译失败\n`)
    continue
  }

  const size = statSync(outFile).size
  const seconds = ((Date.now() - startedAt) / 1000).toFixed(1)
  results.push({ target: target.id, ok: true, outFile, size, seconds })
  console.log(`✓ ${target.id}：${fileName}（${(size / 1024 / 1024).toFixed(1)} MB，${seconds}s）\n`)
}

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
console.log(`全部完成：${results.length} 个平台，产物在 ${outRoot}`)
console.log('这些文件可直接作为 GitHub Release 资产上传，用户下载后放入 PATH 即可使用（无需 Node）')
