// 统一设置所有包的版本号。
//
// 为什么需要它：npm 的 optionalDependencies 按**精确版本**解析平台包，
// 主包与 5 个平台包的版本必须完全一致，否则安装时报「找不到匹配版本」。
// 手工改 6 个 package.json 极易漏改或写错，CI 里更需要脚本化。
//
// 用法：
//   node scripts/set-version.mjs 0.2.0
//   node scripts/set-version.mjs 0.1.0-snapshot.20261203.abc1234
import { readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const scriptDir = dirname(fileURLToPath(import.meta.url))
const repoRoot = resolve(scriptDir, '..')

// 需要参与发布的包。root/web/ui 是私有包，不发布，
// 但保持版本一致便于排查（否则会疑惑「为什么版本对不上」）。
const PACKAGE_PATHS = [
  'package.json',
  'apps/mcp/package.json',
  'apps/web/package.json',
  'packages/ui/package.json',
  'apps/mcp/platforms/cloudflare-manager-mcp-win32-x64/package.json',
  'apps/mcp/platforms/cloudflare-manager-mcp-linux-x64/package.json',
  'apps/mcp/platforms/cloudflare-manager-mcp-linux-arm64/package.json',
  'apps/mcp/platforms/cloudflare-manager-mcp-darwin-x64/package.json',
  'apps/mcp/platforms/cloudflare-manager-mcp-darwin-arm64/package.json',
]

// 允许的版本格式：语义化版本，可选预发布后缀。
// 不接受任意字符串，避免把分支名之类的东西写进版本号导致 npm 拒绝发布。
const VERSION_RE = /^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$/

const version = process.argv[2]

if (!version) {
  console.error('用法：node scripts/set-version.mjs <版本号>')
  console.error('示例：node scripts/set-version.mjs 0.2.0')
  console.error('      node scripts/set-version.mjs 0.1.0-snapshot.20261203.abc1234')
  process.exit(1)
}

if (!VERSION_RE.test(version)) {
  console.error(`版本号格式不合法：${version}`)
  console.error('应为语义化版本，如 0.2.0 或 0.1.0-snapshot.20261203.abc1234')
  process.exit(1)
}

let changed = 0
for (const rel of PACKAGE_PATHS) {
  const path = join(repoRoot, rel)
  const raw = readFileSync(path, 'utf8')
  const before = JSON.parse(raw).version

  if (before === version) {
    console.log(`  跳过 ${rel}（已是 ${version}）`)
    continue
  }

  // 用正则只替换顶层的 version 值，而不是整体重新序列化。
  //
  // 重新序列化（JSON.stringify）会丢掉文件里人为插入的空行分组——
  // 那会让每次改版本都在 diff 里产生一堆无关的行增减，
  // 掩盖真正的改动。实现上要求该行形如 `  "version": "x.y.z",`，
  // 且只匹配第一处（package.json 的 version 必然在顶层靠前位置）。
  const replaced = raw.replace(/("version"\s*:\s*")[^"]*(")/, `$1${version}$2`)
  if (replaced === raw) {
    console.error(`!! ${rel} 未能定位 version 字段，已跳过`)
    process.exitCode = 1
    continue
  }

  writeFileSync(path, replaced)
  console.log(`  ${rel}: ${before} → ${version}`)
  changed += 1
}

console.log(`\n完成：${changed} 个包已更新为 ${version}`)
