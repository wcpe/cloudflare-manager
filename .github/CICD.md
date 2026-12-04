# CI 与发布

## 工作流一览

| 文件 | 触发 | 作用 | 会发布吗 |
|---|---|---|---|
| `ci.yml` | PR / push master | 测试、lint、多平台编译检查 | **否** |
| `snapshot.yml` | 手动 | 构建预发布版本，发到 npm 的 `snapshot` 标签 | 是（可选择 dry-run） |
| `release.yml` | push `v*` 标签 | 正式发布，发 `latest` + 创建 GitHub Release | 是 |

## 分支保护

master 受保护，所有改动必须经 PR 且 CI 通过才能合并：

- 必须通过 `CI 全部通过` 检查
- 要求分支与 master 同步（`strict`），过期需先 rebase
- 禁止直接 push 到 master
- 禁止强推与删除分支
- PR 需要 1 个批准（自己开的 PR 可以自己批）
- **对管理员同样生效**（`enforce_admins`）——否则管理员仍可绕过规则直接 push

这条规则是**平台级强制**，无法用 `git push --force` 绕过。

复现该配置：

```bash
gh api -X PUT repos/<owner>/<repo>/branches/master/protection --input - <<'JSON'
{
  "required_status_checks": { "strict": true, "contexts": ["CI 全部通过"] },
  "enforce_admins": true,
  "required_pull_request_reviews": { "required_approving_review_count": 1 },
  "restrictions": null,
  "allow_force_pushes": false,
  "allow_deletions": false
}
JSON
```

验证：

```bash
gh api repos/<owner>/<repo>/branches/master/protection \
  --jq '.required_status_checks.contexts, .enforce_admins.enabled'
```

## 快照发布

用于「想装到真机上验证，但还不想占用正式版本号」的场景。

```bash
gh workflow run snapshot.yml                          # 用当前分支
gh workflow run snapshot.yml -f ref=my-branch          # 指定分支
gh workflow run snapshot.yml -f dry_run=true           # 只构建不发布
```

产物：

- npm：`cloudflare-manager-mcp@<base>-snapshot.<时间戳>.<短哈希>`，不带 `latest` 标签
- 安装：`npm i -g cloudflare-manager-mcp@snapshot`
- 各平台二进制作为 workflow artifact 保留 14 天

版本号里的时间戳用 UTC，避免跨时区导致同一提交产生两个不同版本。

## 正式发布

```bash
# 1. 改版本号（9 个包会同时更新，保证 npm 精确版本依赖成立）
node scripts/set-version.mjs 0.2.0

# 2. 提交并推送
git add -A && git commit -m "chore(release): 发布 v0.2.0"
git push origin master

# 3. 打标签触发发布（建议带注解，会成为 Release 说明）
git tag -a v0.2.0 -m "首个正式版本

- 无参显示帮助
- 支持 HTTP 代理
- 后台服务与开机自启"
git push origin v0.2.0
```

`release.yml` 会先校验「标签版本 == package.json 版本 == 5 个平台包版本」，
不一致直接中止。这样能避免「v0.2.0 的标签里装着 0.1.0 的包」这类极难排查的问题。

## 必需的仓库配置

### Secret: `NPM_TOKEN`

```bash
gh secret set NPM_TOKEN --repo <owner>/<repo>
```

Token 需要 **Read and write** 权限，且必须能发布 scope 内的包。

生成方式：npmjs.com → Access Tokens → Generate New Token → Granular Access Token，
勾选目标包所在 scope 的 Read and write。

> 若 token 只有 Read 权限，发布步骤会以 401/403 失败。
> 可用 `curl -H "Authorization: Bearer <token>" https://registry.npmjs.org/-/whoami`
> 快速验证 token 是否有效。

### 发布认证的两种模式（工作流自动选择）

`release.yml` 与 `snapshot.yml` 会按**是否配置了 `NPM_TOKEN`** 自动切换，无需改代码：

| 条件 | 模式 | 说明 |
|---|---|---|
| 有 `NPM_TOKEN` | Token | 引导阶段使用 |
| 没有 `NPM_TOKEN` | OIDC 可信发布 | 首选，无长期凭据 |

判断逻辑在「判断发布认证方式」这一步，用 `secrets.NPM_TOKEN != ''` 落到 env 再判断
（`secrets` 不能在 `if` 表达式里直接引用）。

OIDC 模式下会先删掉 `~/.npmrc` 与仓库内的 `.npmrc`——否则 npm 会优先使用其中
残留的失效 token，而不是 OIDC 身份，表现为 `ENEEDAUTH`。

### 切换到 OIDC 可信发布（推荐，需先发布一次）

**为什么首次必须用 token**：可信发布只能在 npmjs.com 的**包设置页**配置，
而包不存在就没有设置页。6 个包当前都还是 404，所以流程必须是：

```bash
# ── 第一步：用 token 完成首次发布 ──
gh secret set NPM_TOKEN --repo wcpe/cloudflare-manager
git tag -a v0.1.0 -m "首个版本" && git push origin v0.1.0

# ── 第二步：到 npmjs.com 逐个配置可信发布 ──
# 打开 https://www.npmjs.com/package/<包名>/access
# 对以下 6 个包各配置一次 Trusted Publisher：
#   cloudflare-manager-mcp
#   cloudflare-manager-mcp-win32-x64
#   cloudflare-manager-mcp-linux-x64
#   cloudflare-manager-mcp-linux-arm64
#   cloudflare-manager-mcp-darwin-x64
#   cloudflare-manager-mcp-darwin-arm64
#
# 三个字段必须精确（大小写敏感）：
#   Organization or user : wcpe
#   Repository           : cloudflare-manager
#   Workflow filename    : release.yml        ← 只写文件名，不写路径
#
# 若快照也要走 OIDC，需要再为 snapshot.yml 各配一次
# （每个包最多 10 个可信发布配置）

# ── 第三步：删掉 token，工作流自动切到 OIDC ──
gh secret delete NPM_TOKEN --repo wcpe/cloudflare-manager

# ── 可选：彻底禁掉长期 token ──
# 每个包 Settings → Publishing access →
# "Require two-factor authentication and disallow tokens"
```

**两个硬性约束**：

- 配置后**必须在 2 天内完成首次成功发布**，否则配置作废，只能删掉重建
- 配置一旦创建**无法修改**，字段填错只能删除重建

**前置条件**（本项目均已满足）：

| 要求 | 状态 |
|---|---|
| npm CLI ≥ 11.5.1 | 工作流会 `npm install -g npm@latest` 并校验版本 ✓ |
| Node ≥ 22.14 | CI 用 22 ✓ |
| GitHub 托管 runner | ✓（自托管不支持） |
| 公开仓库 | ✓ PUBLIC |
| `repository.url` 与仓库精确匹配 | ✓ 六个包全有，发布前会校验 |

OIDC 模式下 npm 会自动生成 **provenance 证明**（公开仓库 + 公开包 + OIDC 三个条件
同时满足时默认启用），用户可验证包确实由本仓库的该工作流构建。这是 token 方案
没有的收益。

## 发布时的两个易错点

**一、主包必须用 `pnpm publish`，不能用 `npm publish`。**

主包的 `optionalDependencies` 写的是 pnpm 的 `workspace:*` 协议，只有 pnpm
会在打包时把它替换成实际版本号。实测：

| 命令 | 打包结果 |
|---|---|
| `pnpm pack` | `"0.1.0"`（正确） |
| `npm pack` | `"workspace:*"`（无法解析） |

用 npm 发布出去的包会带着无效的 `workspace:*`，用户安装时找不到平台包，
CLI 与 MCP 都跑不起来。两个工作流的主包发布步骤都因此改用
`pnpm publish --no-git-checks`。

**二、六个包都要有 `repository.url`，平台包也不例外。**

npm 的可信发布会校验 `repository.url` 与触发仓库是否一致。平台包各有独立
清单、不继承主包字段，漏写会让**第一个平台包就被注册表拒绝**。
`release.yml` 的 `validate` 任务在发布前会校验六个包的该字段。

## 构建与发布权限分离（仅快照工作流）

快照可以被指定成任意 ref（包括 PR 分支），被构建的代码是不可信的。因此
`snapshot.yml` 拆成三个任务：

| 任务 | 权限 | 执行什么 |
|---|---|---|
| `verify` | `contents: read` | 跑 lint、Go 测试 |
| `build` | `contents: read` | 编译、冒烟测试、打包载荷 |
| `publish` | `contents: read` + `id-token: write` | 解包载荷、装依赖、`pnpm publish` |

`publish` 任务装依赖时带 `--frozen-lockfile --ignore-scripts`，发布时带
`--ignore-scripts`：只按 lockfile 建立 workspace 链接，**不执行**被构建 ref
里的任何包脚本。所以即便那个 ref 藏着恶意 postinstall，也不会在持有发布
身份的情况下执行。`dry_run` 时该任务整个不启用——权限随之不存在，而不是
「先授予、再跳过发布步骤」。

> **为什么 publish 任务还是必须 `pnpm install`**
>
> pnpm 解析 `workspace:*` 依赖的是 `node_modules` 里的 workspace 链接，
> 不是同级目录的 `package.json`。不装依赖直接发布，会得到
> `ERR_PNPM_CANNOT_RESOLVE_WORKSPACE_PROTOCOL`；即便绕过，依赖也不会
> 被替换成实际版本号，发出去的包一样装不上。



## 发布包顺序

npm 的 `optionalDependencies` 按精确版本解析，因此必须**先发平台包、后发主包**。
顺序反了会报 `No matching version found for cloudflare-manager-mcp-<platform>@<version>`。

两个发布工作流都按此顺序执行。若某次发布中途失败，重跑即可——
npm 不允许重复发布同一版本，已成功的包会因为 `EPUBLISHCONFLICT` 失败，
这是预期的，不影响后续包。
