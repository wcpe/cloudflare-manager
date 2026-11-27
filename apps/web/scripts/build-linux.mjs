// 交叉编译 Linux 二进制。在 Windows 上直接产出可上传服务器的 ELF 文件。
// 用法：node scripts/build-linux.mjs [amd64|arm64]
import { spawnSync } from 'node:child_process'
import { existsSync, statSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join, resolve } from 'node:path'

// 本脚本位于 apps/web/scripts，包根是上一级，仓库根是再上一级
const pkgRoot = join(dirname(fileURLToPath(import.meta.url)), '..')
const repoRoot = resolve(pkgRoot, '..', '..')
const arch = process.argv[2] ?? 'amd64'

if (!['amd64', 'arm64'].includes(arch)) {
  console.error(`不支持的架构：${arch}（可选 amd64 或 arm64）`)
  process.exit(1)
}

// 前端必须先构建，否则 embed 进去的是占位文件
if (!existsSync(join(pkgRoot, 'internal/webui/dist/index.html'))) {
  console.error('未找到前端产物，请先在仓库根执行 pnpm build:ui')
  process.exit(1)
}

// 产物放在仓库根，便于直接 scp 取用
const output = join(repoRoot, `cloudflare-manager-linux-${arch}`)
console.log(`正在编译 linux/${arch} …`)

const result = spawnSync(
  'go',
  ['build', '-trimpath', '-ldflags', '-s -w', '-o', output, './cmd/server'],
  {
    cwd: pkgRoot,
    stdio: 'inherit',
    env: {
      ...process.env,
      GOOS: 'linux',
      GOARCH: arch,
      // 关闭 CGO 才能得到真正静态链接的二进制，服务器无需任何运行库
      CGO_ENABLED: '0',
    },
  },
)

if (result.status !== 0) {
  console.error('编译失败')
  process.exit(result.status ?? 1)
}

const size = statSync(output).size
console.log(`\n编译完成：${output}`)
console.log(`大小：${(size / 1024 / 1024).toFixed(1)} MB`)
console.log('\n部署方式：')
console.log(`  scp ${output} user@server:/opt/cloudflare-manager/cloudflare-manager`)
console.log('  chmod +x /opt/cloudflare-manager/cloudflare-manager')
console.log('  配置 systemd 或直接运行（详见 README.md）')
