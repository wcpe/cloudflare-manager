# cloudflare-manager-mcp

多 Cloudflare 账户的 stdio MCP 服务。一次配置，按账户名切换身份，让 AI 直接操作 DNS、Tunnel 与滥用举报。

**零运行时依赖** —— 只用 Node 内置模块，不引入任何第三方包。

## 安装

```bash
npm install -g cloudflare-manager-mcp
```

或直接运行，无需安装：

```bash
npx cloudflare-manager-mcp
```

需要 Node.js ≥ 20（用到了内置的 `node:sqlite`）。

## 配置账户

账户只从 **SQLite 数据库**读取，与配套的 Web 服务共用同一份数据。

查找顺序：

1. 环境变量 `CF_DB_PATH` 指定的数据库文件
2. `%LOCALAPPDATA%\cloudflare-manager\data\cloudflare.db`（Windows 默认）
3. `~/.local/share/cloudflare-manager/data/cloudflare.db`（Linux / macOS）

找不到数据库时会明确报错并给出路径，不会退回到任何文件副本——
早期版本支持 JSON/文本配置，但陈旧副本会给出「只看到部分账户」的错误答案，
比直接失败更难排查，因此已移除。

### 录入账户

用配套的 Web 界面管理账户（可以用 `npx` 直接跑那个 Go 服务，或从仓库构建）：

```
http://127.0.0.1:8787
```

登录后在侧栏「+ 添加」录入账户，数据写入共享的 SQLite，本 MCP 立即可见。

如果只想用命令行校验能否读到账户：

```bash
npx cloudflare-manager-mcp --verify   # 或 pnpm verify
```

### 创建 API Token

不要用账号密码换取 token。请自行登录 Cloudflare 创建：

<https://dash.cloudflare.com/profile/api-tokens>

需要的权限：

| 用途 | 权限 |
|---|---|
| DNS | `Zone.DNS` 读（写操作需 Edit） |
| Tunnel | `Account.Cloudflare Tunnel` 读 |
| 举报 | `Account.Access: Apps and Policies` 读 |

账户级 token 请一并填上 `account_id`；用户级 token 可留空，服务会自动解析。

## 接入 MCP 客户端

```json
{
  "mcpServers": {
    "cloudflare": {
      "command": "npx",
      "args": ["-y", "cloudflare-manager-mcp"]
    }
  }
}
```

默认会读取 `%LOCALAPPDATA%\cloudflare-manager\data\cloudflare.db`。
如果数据库在别处，加一个环境变量即可：

```json
"env": {
  "CF_DB_PATH": "D:\\path\\to\\cloudflare.db"
}
```

## 工具清单

| 工具 | 作用 |
|---|---|
| `cf_accounts` | 列出账户（token 脱敏） |
| `cf_request` | 对任意端点发请求，`{account_id}` 占位符自动替换 |
| `cf_tunnels` | 列出 Tunnel 与健康状态 |
| `cf_tunnel_config` | 读取 ingress 规则 |
| `cf_dns_list` | 查询 DNS 记录 |
| `cf_dns_write` | 创建 / 修改 / 删除 DNS 记录 |
| `cf_abuse_reports` | 查询滥用举报（含已结案） |
| `cf_search` | 按关键词检索 API 端点（支持中文） |

`cf_search` 让 `cf_request` 的能力接近全量：不确定该调哪个接口时先搜，找到路径后用 `cf_request` 执行。

## 切换账户

所有工具都接受 `account` 参数，无需重建连接：

```
cf_tunnels({ account: "备用账号" })
cf_dns_list({ account: "主力账号", zone: "example.com" })
```

只配置一个账户时可省略；配置多个时必须指定，否则会报错并列出候选。

## 只读模式

```bash
CF_READONLY=1 cloudflare-manager-mcp
```

开启后拒绝一切写操作（POST / PUT / PATCH / DELETE），适合「只想查不想改」的场景。

## 安全说明

- token 只存在本地配置文件，不经过任何第三方服务
- 所有工具输出都会对 token 脱敏
- 写操作会真实改动线上资源，请先在测试域名上验证

## 许可证

MIT
