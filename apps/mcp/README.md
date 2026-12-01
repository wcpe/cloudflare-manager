# cloudflare-manager-mcp

多 Cloudflare 账户的 MCP 服务与命令行工具。一次配置，按账户名切换身份，让 AI 直接操作 DNS、Tunnel 与滥用举报。

本包是一个 **npm 分发壳**：包里没有任何业务代码，只有一个几十行的 Node 启动器，
真正的实现是一个预编译的 Go 二进制（与配套的 Web 服务同一份代码、同一份数据库）。

![Node 版本](https://img.shields.io/badge/node-%3E%3D18-informational)
![许可证](https://img.shields.io/badge/license-MIT-blue)

## 为什么是「Go 二进制的 npm 壳」

早期版本是纯 Node 实现。问题在于同一套 Cloudflare 账户逻辑维护了两遍（Go 一份、Node 一份），
两边的缓存、错误处理、token 脱敏规则逐渐分叉，同一个 API 报错在两处给出不同的解释。

改成单份 Go 实现后：

- **只有一套行为**：CLI、MCP、Web 面板调的是同一份代码，不存在「MCP 里能做的事 Web 里不行」
- **零运行时依赖**：不需要 Node 侧的 `node:sqlite`、不需要 npm 装一堆包
- **启动快**：预编译二进制直接执行，没有解释器和模块加载开销

代价是要为每个平台发一个包 —— 这是下面那张矩阵存在的原因。

## 安装

```bash
npm install -g cloudflare-manager-mcp
```

装完即得两个入口：

```bash
cloudflare-manager-mcp mcp        # MCP stdio 服务
cloudflare-manager-mcp version    # 版本
```

也可以不装：

```bash
npx cloudflare-manager-mcp mcp
```

需要 **Node.js ≥ 18**（只用内置模块；真正的服务是 Go 二进制，不需要 Node 参与业务）。

### 平台支持

| 平台 | 包名 | 二进制 |
|---|---|---|
| Windows x64 | `cloudflare-manager-mcp-win32-x64` | `cloudflare-manager.exe` |
| Linux x64 | `cloudflare-manager-mcp-linux-x64` | `cloudflare-manager` |
| Linux arm64 | `cloudflare-manager-mcp-linux-arm64` | `cloudflare-manager` |
| macOS x64（Intel） | `cloudflare-manager-mcp-darwin-x64` | `cloudflare-manager` |
| macOS arm64（Apple Silicon） | `cloudflare-manager-mcp-darwin-arm64` | `cloudflare-manager` |

主包本身不限平台，靠 `optionalDependencies` 装当前平台对应的那一个。
npm 会自动跳过其余四个不匹配的包——这是正常行为，不是安装出错。
如果安装时用了 `--no-optional` 或 `--omit=optional`，平台包会被跳过，运行时报「找不到二进制」，
重新装一次即可。

## 接入 MCP 客户端

全局安装后：

```json
{
  "mcpServers": {
    "cloudflare": {
      "command": "cloudflare-manager-mcp",
      "args": ["mcp"]
    }
  }
}
```

不想全局装则用 npx：

```json
{
  "mcpServers": {
    "cloudflare": {
      "command": "npx",
      "args": ["-y", "cloudflare-manager-mcp", "mcp"]
    }
  }
}
```

### 数据从哪读

与配套的 Web 服务**共享同一份 SQLite 数据库**，在 Web 面板里加的账户，MCP 立即可见。

查找顺序：

1. 环境变量 `CF_DB_PATH` 指定的数据库文件
2. 环境变量 `CF_DATA_DIR` 指定的数据目录下的 `cloudflare.db`
3. 默认位置：
   - Windows：`%LOCALAPPDATA%\cloudflare-manager\data\cloudflare.db`
   - Linux / macOS：`~/.local/share/cloudflare-manager/data/cloudflare.db`

数据库不在默认位置时，在客户端配置里加环境变量：

```json
"env": {
  "CF_DB_PATH": "D:\\path\\to\\cloudflare.db"
}
```

找不到数据库会明确报错并打印实际查找路径，不会静默退回到某个陈旧的副本 ——
只看到部分账户的错误答案比直接失败更难排查。

### 录入账户

用配套的 Web 面板（本机访问 `http://127.0.0.1:8787`，服务默认监听 `0.0.0.0:8787`）：

```bash
cloudflare-manager-mcp serve
```

登录后在侧栏「+ 添加」录入账户。也可以纯命令行操作：

```bash
cloudflare-manager-mcp accounts          # 列出账户（token 脱敏）
cloudflare-manager-mcp tunnels           # 列出 Tunnel 与健康状态
cloudflare-manager-mcp abuse             # 查询滥用举报
```

### 创建 API Token

不要用账号密码换 token。请登录 Cloudflare 后台自行创建：

<https://dash.cloudflare.com/profile/api-tokens>

| 用途 | 所需权限 |
|---|---|
| DNS | `Zone.DNS` 读（写操作需 Edit） |
| Tunnel | `Account.Cloudflare Tunnel` 读 |
| 举报 | `Account.Access: Apps and Policies` 读 |

账户级 token 请一并填上 `account_id`；用户级 token 可留空，服务会自动解析。

## 命令行

```
cloudflare-manager-mcp [命令] [参数]

命令：
  serve          启动 HTTP 服务（Web 面板 + /mcp 端点），默认命令
  mcp            MCP stdio 服务，供本地 MCP 客户端当子进程使用
  accounts       列出账户
  tunnels        列出 Cloudflare Tunnel
  abuse          查询滥用举报
  version        打印版本
```

`serve` 是默认行为，不带参数直接运行等同于 `serve`。

### `cfm` 别名

包同时提供一个更短的命令名 `cfm`，与 `cloudflare-manager-mcp` 完全等价——同一个启动壳、同一套子命令，只是名字短，适合在终端里频繁手敲：

```
cfm accounts
cfm tunnels 示例账户 --save
cfm mcp          # 等价于 cloudflare-manager-mcp mcp
```

`tunnels` / `abuse` 支持 `--save` 选项：实时查询的同时把该账户的最新快照写入本地数据库，让 `cf_mgr_*` / `cf_find_account` 这些读快照的工具在不跑 `serve` 巡检时也有数据。

### 环境变量

| 变量 | 作用 |
|---|---|
| `CF_DB_PATH` | 数据库文件完整路径 |
| `CF_DATA_DIR` | 数据目录（数据库与用户文件默认放这里） |
| `CF_USERS_FILE` | Web 面板的登录用户文件路径，默认在数据目录下 |
| `CF_WEB_ADDR` | `serve` 模式的监听地址，默认 `0.0.0.0:8787`（对外暴露，请自行加 HTTPS 与强密码） |
| `CF_READONLY` | 设为 `1` 拒绝所有写操作 |
| `CF_MCP_TOKEN` | 给 `serve` 的 `/mcp` 端点加 Bearer token 认证 |
| `CF_TRUST_PROXY` | 反向代理后运行时设为 `1`，信任 `X-Forwarded-For` |
| `CF_SESSION_DAYS` | Web 登录会话有效期（天） |

## MCP 工具

共 12 个工具，分四组：

**账户与通用请求**

| 工具 | 作用 |
|---|---|
| `cf_accounts` | 列出账户（token 脱敏） |
| `cf_find_account` | 在本地快照里按域名 / 账户名 / `account_id` 前缀 / 备注关键词搜账户，秒回且不消耗 Cloudflare 配额 |
| `cf_request` | 对任意端点发请求，`{account_id}` 占位符自动替换 |
| `cf_search` | 按关键词检索 API 端点（支持中文） |

`cf_find_account` 回答的是「这个域名属于哪个账户」这类问题 —— 不必逐个账户去试探 API。
注意它读的是**本地快照**，可能比实时状态旧一些；要确认此刻的真实归属，用 `cf_dns_list` 或 `cf_tunnels` 复核。

`cf_search` 让 `cf_request` 的能力接近全量：不确定该调哪个接口时先搜，找到路径后用 `cf_request` 执行。

**Tunnel**

| 工具 | 作用 |
|---|---|
| `cf_tunnels` | 列出 Tunnel 与健康状态 |
| `cf_tunnel_config` | 读取 ingress 规则 |

**DNS 与举报**

| 工具 | 作用 |
|---|---|
| `cf_dns_list` | 查询 DNS 记录 |
| `cf_dns_write` | 创建 / 修改 / 删除 DNS 记录 |
| `cf_abuse_reports` | 查询滥用举报（含已结案） |

**本地快照（`cf_mgr_*`，不打 Cloudflare API）**

| 工具 | 作用 |
|---|---|
| `cf_mgr_snapshot_summary` | 各账户最近一次巡检摘要（域名数、Tunnel 健康数、举报数、是否可达、与上次相比的变化） |
| `cf_mgr_alerts` | 从本地快照推导的当前告警：账户失联、Tunnel 实例离线、举报被认定或新增 |
| `cf_mgr_abuse_timeline` | 按天还原举报历史时间线，并列出仍在生效的举报明细 |

这 3 个工具只读管理器自己的本地快照，毫秒级返回；数据可能不如实时 API 新鲜
（响应里带快照时间与距今分钟数）。需要「此刻真实状态」时改用
`cf_tunnels` / `cf_abuse_reports` 这类直连工具。

`cf_search` 让 `cf_request` 的能力接近全量：不确定该调哪个接口时先搜，找到路径后用 `cf_request` 执行。

### 切换账户

所有工具都接受 `account` 参数，无需重建连接：

```
cf_tunnels({ account: "备用账号" })
cf_dns_list({ account: "主力账号", zone: "example.com" })
```

只配置一个账户时可省略；配置多个时必须指定，否则会报错并列出候选。

## 本地开发

### 构建二进制

```bash
# 仓库根
pnpm install
pnpm build:ui                 # 前端产物会被 embed 进二进制，必须先构建

# 只编本机平台（开发时最常用）
node apps/mcp/scripts/build-binaries.mjs --platform win32-x64

# 全部 5 个平台（交叉编译，纯 Go 依赖链不需要目标平台的 C 工具链）
node apps/mcp/scripts/build-binaries.mjs
```

产物落在 `apps/mcp/platforms/<包名>/bin/` 下。版本号从 `apps/mcp/package.json` 读取，
通过 `-ldflags "-X main.version=<版本>"` 注入到 Go 二进制。

`apps/web` 的 `pnpm build` 会把二进制放在仓库根，launcher 在开发时会自动回退到它
（优先用平台包里的、其次用仓库根的），并在 stderr 打一行「开发模式：使用本地构建」。

### 冒烟验证

```bash
node apps/mcp/scripts/smoke.mjs
```

依次检查：二进制可执行 → 版本信息 → MCP stdio 握手（initialize + tools/list）→ launcher 转发链路
→ launcher 退出码透传。任何一项 FAIL 都会让脚本以非 0 退出。

判据是严格的，几条容易踩的线写在这里免得改脚本时手滑放宽：

- **零输出算失败**：`mcp` 子命令已实现，进程一句话不说就退出只能是缺陷
- **panic 算失败**：崩溃也会往 stderr 写东西，不能因为「有输出」就当作启动成功
- **stdout 污染算失败**：stdout 每一行都必须是合法 JSON-RPC 对象；混入日志或裸字面量直接 FAIL
- **版本号是 dev 算失败**：说明构建时漏了 `-ldflags` 注入，这种产物不该被当成可发布版本
- **脚本设计上不产生 SKIP**：只剩 PASS / FAIL 两态，门禁不会被静默绕过

### 发布前检查清单

平台包与主包的版本必须完全一致（`optionalDependencies` 按固定版本解析），
`build-binaries.mjs` 会读取主包版本统一注入，但 **platforms/\*/package.json 的 version 字段需要手动同步**。

#### ⚠️ 不要用 `npm publish` 发主包

主包的 `optionalDependencies` 用的是 pnpm 的 `workspace:*` 协议。这个协议只有 pnpm 认识，
`npm publish` 会**原样**把它发到 registry —— 用户安装时 npm 根本解析不了 `workspace:*`，
`npm i cloudflare-manager-mcp` 会直接失败。

CI 已经实测：`pnpm pack` 会把 `workspace:*` 改写成具体版本号（当前是 `0.1.0`），
而 `pnpm publish` 内部走的是同一条打包路径。

| 包 | 能否 `npm publish` | 用什么 |
|---|---|---|
| 主包 `cloudflare-manager-mcp` | **不行** | `pnpm publish`，或 `pnpm pack` + `npm publish <tgz>` |
| 5 个平台包 | 可以 | `npm publish`（无 workspace 协议依赖） |

#### 发布步骤

```bash
# 0. 版本一致性检查：主包与 5 个平台包必须是同一个版本号
node -e "
const fs=require('fs');
const main=require('./package.json').version;
const plats=fs.readdirSync('platforms').map(d=>({p:d,v:require('./platforms/'+d+'/package.json').version}));
const bad=plats.filter(x=>x.v!==main);
if(bad.length){console.error('版本不一致：',main,bad);process.exit(1)}
console.log('版本一致：'+main);
"

# 1. 先发 5 个平台包。它们没有 workspace 协议依赖，npm publish 是安全的
for p in platforms/*/; do (cd "$p" && npm publish); done

# 2. 再发主包。必须用 pnpm（workspace:* → 0.1.0），或走 tgz
pnpm publish --no-git-checks
#    等价替代：pnpm pack && npm publish cloudflare-manager-mcp-0.1.0.tgz
```

发布顺序不能颠倒：主包的 `optionalDependencies` 指向平台包的**具体版本号**，
如果平台包还没进 registry，用户装主包时会在解析可选依赖阶段报 404。

最后一次确认改写是否正确，可以在发布前自己解包看：

```bash
pnpm pack
tar -xzOf cloudflare-manager-mcp-*.tgz package/package.json | grep -A7 optionalDependencies
# 应该看到 "cloudflare-manager-mcp-win32-x64": "0.1.0" 而不是 "workspace:*"
rm cloudflare-manager-mcp-*.tgz
```

### 关于包名的选择

平台包用的是 `cloudflare-manager-mcp-<platform>-<arch>` 这种非 scope 形式，
而不是 `@cloudflare-manager-mcp/<platform>`。理由：scope 形式要求先注册一个 npm organization
（还要额外配置 scope 的 publishConfig），而平台包本来就是纯数据包、不需要品牌辨识度。
非 scope 命名省掉了组织注册这一步，代价是主包名与平台包名共享前缀，
挨在一起看略长——可以接受。

### 关掉 optional 安装会怎样

`npm i --omit=optional` 之后 launcher 会这样报错：

```
[cloudflare-manager-mcp] 找不到适用于当前平台的二进制。

  当前平台：win32-x64
  期望的平台包：cloudflare-manager-mcp-win32-x64
  原因：未安装 cloudflare-manager-mcp-win32-x64

可能的原因与处理方式：
  1. 当前平台不在支持列表内。
     已支持：win32-x64、linux-x64、linux-arm64、darwin-x64、darwin-arm64
  2. 安装时跳过了可选依赖（npm/pnpm 的 --no-optional、--omit=optional）。
     请重新安装：npm i -g cloudflare-manager-mcp
  3. 从源码开发但还没构建。
     请在仓库根执行：pnpm build  （或 pnpm --filter cloudflare-manager-mcp build:binaries）
```

## 安全说明

- token 只存在本地 SQLite，不经过任何第三方服务
- 所有工具输出都会对 token 脱敏
- 写操作会真实改动线上资源，请先在测试域名上验证
- `CF_READONLY=1` 可以在全局层面拒绝一切写操作

## 许可证

MIT
