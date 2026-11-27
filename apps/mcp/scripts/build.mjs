// 把 MCP 服务打包成单个可执行 JS 文件，便于 npm 分发与安装。
//
// 为什么要打包：
//   src/ 下有 5 个模块互相 import，npm 安装时必须把整个目录结构一起发出去，
//   任何一次路径改动都可能让装好的包失效。打成单文件后，发布物只有一个入口，
//   路径问题在构建期就暴露，而不是等到用户安装后才发现。
//
// 打包边界（重要）：
//   本服务刻意零第三方运行时依赖，只用 node: 内置模块。
//   因此 node:* 一律保持 external，绝不能被内联——它们由 Node 自身提供，
//   内联既做不到也没有意义。真正被合并的只有我们自己的源码。
import { build } from 'esbuild'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chmodSync, existsSync, mkdirSync, readFileSync, statSync } from 'node:fs'

const pkgRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const entry = join(pkgRoot, 'src', 'index.js')
const outDir = join(pkgRoot, 'dist')
const outFile = join(outDir, 'index.js')

if (!existsSync(entry)) {
  console.error(`未找到入口文件：${entry}`)
  process.exit(1)
}

mkdirSync(outDir, { recursive: true })

const pkg = JSON.parse(readFileSync(join(pkgRoot, 'package.json'), 'utf8'))

await build({
  entryPoints: [entry],
  outfile: outFile,
  bundle: true,
  // node: 内置模块必须保持外部引用：它们由 Node 运行时提供，不参与打包
  external: ['node:*'],
  platform: 'node',
  format: 'esm',
  target: 'node20',
  // 打包产物作为 CLI 直接执行，需要 shebang
  banner: { js: '#!/usr/bin/env node' },
  // 保留类名与函数名，便于用户报错时定位
  minify: false,
  // 版本号以 package.json 为唯一来源，避免源码里再硬编码一份
  define: {
    __VERSION__: JSON.stringify(pkg.version),
  },
  logLevel: 'info',
})

// 赋予可执行权限，使 `npx cloudflare-manager-mcp` 能直接运行
try {
  chmodSync(outFile, 0o755)
} catch {
  // Windows 上 chmod 无实际意义，失败不影响使用
}

const size = statSync(outFile).size

console.log('')
console.log(`打包完成：${outFile}`)
console.log(`包名：${pkg.name}`)
console.log(`版本：${pkg.version}`)
console.log(`大小：${(size / 1024).toFixed(1)} KB`)
console.log('')
console.log('下一步：')
console.log(`  pnpm --filter ${pkg.name} pack   # 生成可安装的 tgz`)
