// 发布 dist/ 下已打包好的 tgz 到 npm，支持重跑。
//
// 为什么不用 `pnpm publish` 逐个目录发：
//   1. 发布中途失败后重跑时，npm 会因「同版本已存在」拒绝已成功的包，
//      整个循环在第一个包就停住，补不发剩下的包。
//   2. 预发布版本（如 1.2.3-rc.1）必须显式指定 dist-tag，否则 npm 拒绝。
//
// 这里的策略：
//   - 先发平台包，最后发主包（主包按精确版本引用平台包）。
//   - 每个包发布前查注册表：已有同版本就比对内容摘要（integrity），
//     一致则跳过（说明上次已经发成功），不一致则报错中止
//     （说明注册表上的内容与本次产物不同，绝不能覆盖）。
//   - 其余任何 npm 错误都如实抛出，不吞掉。
//
// 需要环境变量：
//   VERSION       要发布的版本号
//   DIST_TAG      dist-tag（stable → latest，预发布 → next）
//   MAIN_PACKAGE  主包名，最后发布
//   GITHUB_REPO   owner/repo，用于校验包内 repository 字段
//   DRY_RUN       设为 1 时只打印将要执行的动作

import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'

const version = process.env.VERSION
const distTag = process.env.DIST_TAG || 'latest'
const mainPackage = process.env.MAIN_PACKAGE || 'cloudflare-manager-mcp'
const githubRepo = process.env.GITHUB_REPO || ''
const dryRun = process.env.DRY_RUN === '1'

if (!version) {
  console.error('缺少 VERSION 环境变量')
  process.exit(1)
}

const distDir = join(process.cwd(), 'dist')

// Windows 上 npm 是 npm.cmd，execFile 直接 spawn "npm" 会 ENOENT。
// CI 跑在 Linux 上，这里只为让本脚本在本地也能复现同样的行为。
// 用 cmd.exe 执行并把参数整体作为命令行时，参数里不能出现空格；
// 本脚本传的都是包名、版本号与 ./dist/ 下的文件名，均不含空格。
const isWindows = process.platform === 'win32'

function runNpm(args, { capture = false } = {}) {
  if (isWindows) {
    return execFileSync(
      process.env.ComSpec || 'cmd.exe',
      ['/d', '/s', '/c', `npm.cmd ${args.join(' ')}`],
      capture ? { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] } : { stdio: 'inherit' },
    )
  }
  return execFileSync(
    'npm',
    args,
    capture ? { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] } : { stdio: 'inherit' },
  )
}

// 计算 tgz 的 sha512 摘要，格式与注册表返回的 dist.integrity 一致
function integrityOf(file) {
  const hash = createHash('sha512').update(readFileSync(file)).digest('base64')
  return `sha512-${hash}`
}

// 查询注册表上是否已有该版本；返回其 integrity，不存在时返回 null
//
// 注意 npm view 在「无权限访问」时也返回 404，无法与「版本不存在」区分。
// 这对本脚本无碍：无权限时后续 publish 同样会失败并如实报出，
// 不会造成「静默跳过、以为发成功了」。
function publishedIntegrity(name, ver) {
  try {
    const out = runNpm(['view', `${name}@${ver}`, 'dist.integrity', '--json'], {
      capture: true,
    })
    // npm view --json 对单个字段返回数组（如 ["sha512-..."]），
    // 字段不存在时可能是空数组或 null。两种形态都要处理，
    // 否则「已发布」会被误判成「未发布」，重跑时又去发同一版本。
    const parsed = JSON.parse(String(out).trim() || 'null')
    const first = Array.isArray(parsed) ? parsed[0] : parsed
    return typeof first === 'string' && first !== '' ? first : null
  } catch (err) {
    // 只有 E404 才能当成「还没发布过」，其它错误必须向上暴露，
    // 否则会把网络故障、认证失败当成「新包」继续往下发。
    const stderr = String(err.stderr ?? '')
    if (stderr.includes('E404') || stderr.includes('404 Not Found')) {
      return null
    }
    throw err
  }
}

// 收集要发布的包：平台包在前，主包最后
const platforms = readdirSync(join('apps/mcp/platforms')).map((d) => {
  const pkg = JSON.parse(readFileSync(join('apps/mcp/platforms', d, 'package.json'), 'utf8'))
  return { name: pkg.name, version: pkg.version }
})
const mainPkg = JSON.parse(readFileSync(join('apps/mcp/package.json'), 'utf8'))
const ordered = [...platforms, { name: mainPkg.name, version: mainPkg.version }]

if (ordered[ordered.length - 1].name !== mainPackage) {
  console.error(`主包 ${mainPackage} 不在最后，请检查 apps/mcp/package.json`)
  process.exit(1)
}

for (const pkg of ordered) {
  if (pkg.version !== version) {
    console.error(`${pkg.name} 版本为 ${pkg.version}，期望 ${version}`)
    process.exit(1)
  }
}

// npm 可信发布要求包内 repository.url 与触发仓库一致。
// 平台包各有独立清单、不继承主包字段，漏写会让第一个包就被拒绝，
// 因此在这里统一核对（release.yml 的 validate 任务已提前挡过一次，
// 这里再挡一次是因为本脚本也可能被单独调用）。
if (githubRepo) {
  const want = `git+https://github.com/${githubRepo}.git`
  const dirs = ['apps/mcp'].concat(
    readdirSync('apps/mcp/platforms').map((d) => join('apps/mcp/platforms', d)),
  )
  for (const dir of dirs) {
    const pkg = JSON.parse(readFileSync(join(dir, 'package.json'), 'utf8'))
    const url = pkg.repository && pkg.repository.url
    if (url !== want) {
      console.error(`${pkg.name} 的 repository.url 为 ${url || '(缺失)'}，应为 ${want}`)
      process.exit(1)
    }
  }
}

let published = 0
let skipped = 0

for (const pkg of ordered) {
  const file = join(distDir, `${pkg.name}-${pkg.version}.tgz`)
  const local = integrityOf(file)

  const existing = publishedIntegrity(pkg.name, pkg.version)
  if (existing !== null) {
    if (existing === local) {
      console.log(`跳过 ${pkg.name}@${pkg.version}：注册表已有同内容版本`)
      skipped++
      continue
    }
    console.error(
      `${pkg.name}@${pkg.version} 已存在于注册表，但内容与本次产物不同。\n` +
        `  注册表：${existing}\n  本次：  ${local}\n` +
        '不能覆盖已发布版本，请提升版本号后重试。',
    )
    process.exit(1)
  }

  console.log(`发布 ${pkg.name}@${pkg.version}（tag: ${distTag}）`)
  if (dryRun) {
    published++
    continue
  }
  // 必须带 ./ 前缀：npm 会把 "dist/x.tgz" 这种裸相对路径当成
  // github:dist/x.tgz 去解析（报 EALLOWGIT），加 ./ 才按本地文件处理。
  runNpm([
    'publish',
    `./dist/${pkg.name}-${pkg.version}.tgz`,
    '--access',
    'public',
    '--tag',
    distTag,
    '--ignore-scripts',
  ])
  published++
}

console.log(`完成：新发布 ${published} 个，跳过 ${skipped} 个`)
