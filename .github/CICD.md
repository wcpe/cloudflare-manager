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

## 发布包顺序

npm 的 `optionalDependencies` 按精确版本解析，因此必须**先发平台包、后发主包**。
顺序反了会报 `No matching version found for cloudflare-manager-mcp-<platform>@<version>`。

两个发布工作流都按此顺序执行。若某次发布中途失败，重跑即可——
npm 不允许重复发布同一版本，已成功的包会因为 `EPUBLISHCONFLICT` 失败，
这是预期的，不影响后续包。
