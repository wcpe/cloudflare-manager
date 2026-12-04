# Cloudflare 多账户管理系统

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)](apps/web/go.mod)
[![Node](https://img.shields.io/badge/Node-%E2%89%A520-339933?logo=node.js&logoColor=white)](package.json)
[![MCP](https://img.shields.io/badge/MCP-streamable--http-6E56CF)](https://modelcontextprotocol.io)

管多个 Cloudflare 账户最麻烦的地方不是 API，而是**每次都要想清楚「这次用的是哪个 token」**。
本项目把身份切换收敛成一次配置：账户存在本地库里，之后无论走 AI 对话、浏览器还是命令行，
都只需指定账户名，不用再碰 token。

pnpm monorepo，**一套账户数据，三种使用方式**：

| 包            | 形态                       | 技术栈                       | 适用场景                            |
| ------------- | -------------------------- | ---------------------------- | ----------------------------------- |
| `apps/mcp`    | **本地 MCP**（stdio）      | Node.js（零依赖）            | 日常在 AI 对话里直接管理            |
| `apps/web`    | **线上服务**（含内建 MCP） | Go + Gin + React（单二进制） | 部署到服务器，浏览器访问 + 远程 MCP |
| `packages/ui` | 前端界面                   | React + Tailwind v4          | 被 `apps/web` 内嵌                  |

`apps/web` 与 `apps/mcp` **共用同一份 SQLite 数据库**（`data/cloudflare.db`），
支持上百个账户、并发访问与事务回滚。在 Web 界面里录入的账户，本地 MCP 立即可见，
不存在两份配置需要同步的问题。

## 快速安装

```bash
# 方式一：npm（含 MCP 与 CLI，命令名 cfm）
npm i -g cloudflare-manager-mcp

# 方式二：单文件二进制（免 Node，启动更快）
# 从 Releases 下载对应平台，放入 PATH 即可
```

```bash
cfm start                       # 后台启动 Web 面板 + /mcp 端点
cfm status                      # 查看状态
cfm tunnels 我的账户            # 命令行查询
cfm stop
```

浏览器打开 `http://127.0.0.1:8787` 即可在界面里录入账户。
详见 [快速开始](#一快速开始)。

## 两种 MCP 的区别

这是本项目的核心设计，值得先看清：

|          | `apps/mcp`（本地 Node） | `apps/web` 的 `/mcp`（线上 Go） |
| -------- | ----------------------- | ------------------------------- |
| 传输方式 | stdio（本地进程）       | Streamable HTTP                 |
| 部署     | 需要在本地跑 Node       | 已在服务器上，无额外依赖        |
| 认证     | 靠 MCP 客户端的进程信任 | Bearer token 或 Web 会话        |
| 多账户   | `account` 参数切换      | `account` 参数切换（同样支持）  |
| 存储     | SQLite（与 Web 共用）   | SQLite                          |
| 工具     | 7 个，含 `cf_search`    | 7 个，含 `cf_search`            |
| 用途     | **日常使用**            | **部署后远程/团队使用**         |

两者能力对等，区别只在部署形态、认证方式与存储后端。

## 目录结构

```
cloudflare-manager/
├── apps/
│   ├── mcp/                    Node MCP 服务（stdio，日常用）
│   │   ├── src/                协议层、工具、OpenAPI 索引、API 客户端
│   │   ├── scripts/            冒烟测试与账户校验
│   └── web/                    Go 后端（Gin，线上用）
│       ├── cmd/server/         入口
│       ├── internal/
│       │   ├── config/         环境变量、data 目录解析
│       │   ├── accounts/       SQLite 存储与旧文件迁移
│       │   ├── cfapi/          Cloudflare 客户端
│       │   ├── auth/           Argon2id、会话、限流
│       │   ├── httpapi/        Gin 路由、中间件、REST 端点
│       │   ├── mcp/            内建 MCP 服务（多账户切换）
│       │   └── webui/          内嵌前端产物
│       └── scripts/            交叉编译、端到端测试
├── packages/
│   └── ui/                     React 前端
└── package.json                workspace 根
```

### 运行时数据目录

数据默认放在**用户级应用数据目录**，让 Web 服务与 MCP 服务读同一份账户数据：

```
Windows:  %LOCALAPPDATA%\cloudflare-manager\data\
Linux:    ~/.local/share/cloudflare-manager/data/

├── cloudflare.db       SQLite 主库（WAL 模式）
├── cloudflare.db-wal   预写日志
├── cloudflare.db-shm   共享内存索引
└── users.json          登录密码哈希
```

之所以不放在二进制旁边：MCP 是独立安装的 npm 包，它不知道 Web 二进制在哪，
只有固定到用户级路径，两端才能默认指向同一个数据库。

便携部署（整个目录拷到服务器）时用 `CF_DATA_DIR` 覆盖：

```bash
CF_DATA_DIR=/opt/cloudflare-manager/data ./cloudflare-manager serve
```

整个 `data/` 目录可整体备份或迁移。`cloudflare.db*` 三个文件必须一起拷走，
单独复制 `.db` 可能丢最近的写入（WAL 里的数据尚未合并回主库）。

## 环境要求

| 工具    | 版本   | 用途                |
| ------- | ------ | ------------------- |
| Node.js | ≥ 20   | 本地 MCP 服务、pnpm |
| pnpm    | 10.x   | workspace 依赖管理  |
| Go      | ≥ 1.21 | 线上 Web 服务       |

Go 的依赖不使用 pnpm，由 `go.mod` 管理。

---

## 一、快速开始

### 1. 准备账户文件

**两种方式任选**：

**方式 A：在 Web 界面里配置（推荐，写入 SQLite）**

启动服务后用浏览器登录，侧栏顶部点「+ 添加」：

1. 填写账户名
2. 粘贴 API Token
3. 点「校验 Token」——会真实调用 Cloudflare 验证，通过后才允许保存
4. 保存

已添加的账户悬停时显示「编辑 / 删除」。**修改 token 必须完整输入新值**——前端从不知道旧 token，因此也无法被窃取。

数据写入 `data/cloudflare.db`，支持上百个账户。删除操作要求输入账户名确认，且至少保留一个账户。

**方式 B：直接操作数据库（高级）**

账户只存在 SQLite 里，本地 MCP 与 Web 服务读的是同一份数据，因此
**在界面录入一次就够了，无需为 MCP 单独维护配置**。

数据库位置：

1. 环境变量 `CF_DB_PATH` 指定的文件
2. `%LOCALAPPDATA%\cloudflare-manager\data\cloudflare.db`（Windows 默认）
3. `~/.local/share/cloudflare-manager/data/cloudflare.db`（Linux / macOS）

找不到数据库时 MCP 会明确报错并给出路径，不会退回到任何文件副本——
陈旧副本会给出「只看到部分账户」的错误答案，比直接失败更难排查。

### 从文本文件迁移到 SQLite

首次启动 `apps/web` 时，若数据库为空且找到旧的 `accounts.json`，会**自动导入一次**：

```
level=INFO msg=已从旧账户文件导入 成功=2 跳过重名=0 源文件=/opt/cloudflare-manager/accounts.json
```

源文件**不会被删除**，保留作为回滚依据。确认新系统运行正常后可自行删除。

导入只发生一次：数据库非空时直接跳过，不会覆盖已有数据。

> **Web 配置的安全前提**：写操作会把明文 token 经网络传输，因此**必须配 HTTPS**。
> 写入是事务性的，中断不会留下半条记录。

**token 类型**：

| 类型              | 前缀    | 多账户支持                                        |
| ----------------- | ------- | ------------------------------------------------- |
| Account API Token | `cfat_` | 每账户各需一个，**必须显式填 `account_id`**       |
| User API Token    | `cfut_` | 同身份下多账户可共用一个，`account_id` 可自动探测 |

**所需权限**：Account 级 `Cloudflare Tunnel: Edit` + `Account Settings: Read`；Zone 级 `DNS: Edit` + `Zone: Read`。

### 2. 安装与验证

```bash
pnpm install          # 安装前端依赖
pnpm verify           # 逐账户检查 token、权限、可访问域名
```

### 3. 启动 Web 界面

```bash
pnpm install          # 首次需要，安装前端依赖
pnpm build            # 构建前端 + 编译 Go

./cloudflare-manager start     # 后台启动，不占用终端
./cloudflare-manager status    # 查看状态
./cloudflare-manager stop      # 停止
```

> 不带任何子命令运行会打印帮助，**不会**启动服务。
> 需要看实时日志、或交给 systemd 托管时用前台模式：`./cloudflare-manager serve`。

`start` 会把日志写到数据目录下的 `serve.log`，PID 记录在同目录的 `serve.pid`；
`stop` 依据该 PID 文件定位进程，不会按端口误杀其它程序。

打开 `http://127.0.0.1:8787`。**首次启动会在日志打印一次初始密码**：

```
level=INFO  msg=账户数据库已就绪 路径=/opt/cloudflare-manager/data/cloudflare.db
level=WARN  msg=已生成初始登录密码，请立即保存并妥善保管 用户名=admin 密码=xxxxxx
level=INFO  msg=服务已启动 地址=0.0.0.0:8787
```

用户名固定 `admin`，密码哈希存于 `data/users.json`。忘记密码时删除该文件重启即可重新生成。

登录后侧栏顶部「+ 添加」即可录入账户，数据存入 `data/cloudflare.db`。

### 免 Node 安装（可选）

`npm i -g cloudflare-manager-mcp` 是最省事的安装方式，但它的 `cfm` 入口是一个
Node 薄壳：每次调用都要先启动 Node 再转发生 Go 进程，多出约 0.5 秒启动开销。
如果不需要这个壳，可以直接用单文件二进制：

```bash
# 从 Releases 下载对应平台的文件后，执行一次 install：
cloudflare-manager-win32-x64-v0.1.0.exe install
# 之后在任意目录都能直接用
cfm help
```

`install` 会把自己复制到固定的用户级目录并接入 PATH：

| 平台    | 安装位置                                        |
| ------- | ----------------------------------------------- |
| Windows | `%LOCALAPPDATA%\cloudflare-manager\bin\cfm.exe` |
| Unix    | `~/.local/bin/cfm`                              |

Windows 上自动写入**用户级** PATH（无需管理员，不影响其他用户）；
Unix 上只做检查并提示需要添加的那一行，不擅自改写 shell 配置文件。

不再需要时执行 `cfm uninstall`，会删除文件并移除 PATH 条目。

`install` 会在安装时记录一份归属信息（文件路径 + 内容摘要），因此
**不会误伤别人的同名文件**：如果目标位置已经有一个无法确认归属的 `cfm`，
安装会中止并说明原因，而不是直接覆盖；`uninstall` 同样会先确认那个文件
确实是自己装的才删除。确认要覆盖或删除时加 `--force`：

```bash
cfm install --force     # 覆盖无法确认归属的已存在文件
cfm uninstall --force   # 删除无法确认归属的文件
```

> Unix 上 `~/.local/bin` 是众多工具共享的目录，`cfm` 这个名字完全可能已被
> 别的工具占用，所以这道校验不是多余的保护。

> **为什么建议 install 而不是直接双击或放桌面**
>
> 直接双击 exe 只会弹出一个控制台窗口，打印帮助后立刻关闭——来得及看清内容的时间都没有。
> 它是命令行工具，需要有终端才能用。
>
> 另外，`cfm autostart` 登记的是**当前可执行文件的绝对路径**。如果直接运行「下载」目录里的文件，
> 一旦清理下载目录，已登记的自启就会失效。`install` 之后路径固定在用户目录，
> 不会再因为挪动文件而坏掉。

两者是**同一个 Go 二进制**，行为完全一致，只是分发通道不同：

|          | npm 安装                         | 单文件二进制 + install |
| -------- | -------------------------------- | ---------------------- |
| 安装方式 | `npm i -g`                       | 下载后 `install`       |
| 启动开销 | 多一层 Node（约 0.5s）           | 无                     |
| 自动更新 | `npm update -g`                  | 重新下载并 install     |
| 命令名   | `cfm` / `cloudflare-manager-mcp` | `cfm`                  |
| 自启路径 | npm 全局目录（升级会变）         | 用户目录（稳定）       |

> 为什么 npm 包不能直接指向裸 exe：npm 为 `bin` 生成的启动脚本（`cfm`、
> `cfm.cmd`、`cfm.ps1`）会把入口硬编码成 `node <js>`，因此「省掉 Node」
> 只能走独立分发，无法通过改配置实现。

> **从 npm 版切换到独立版时，请先卸载 npm 版**
>
> 两个通道都提供 `cfm` 这个命令名，而终端按 PATH 顺序取第一个命中的。
> npm 全局目录往往排在用户目录之前，所以装好独立版后直接敲 `cfm`，
> 很可能仍在运行 npm 版（`cfm autostart enable` 也仍会登记 npm 那条路径）。
>
> ```bash
> npm uninstall -g cloudflare-manager-mcp   # 移除 npm 版
> cfm install                               # 再装独立版
> ```
>
> `cfm install` 检测到 PATH 里有一个更靠前的 `cfm` 时会给出警告，
> 并告诉你它指向哪个文件。

### 4. 接入 MCP

两种 MCP 任选其一，能力对等。

**方式 A：本地 MCP（日常使用，stdio）**

```bash
pnpm start:mcp
```

MCP 客户端配置：

```json
{
  "mcpServers": {
    "cloudflare": {
      "command": "node",
      "args": ["D:\\ProjectsTools\\cloudflare-manager\\apps\\mcp\\src\\index.js"],
      "env": {
        "CF_ACCOUNTS_FILE": "C:\\Users\\你\\AppData\\Local\\cloudflare-manager\\accounts.json"
      }
    }
  }
}
```

**方式 B：线上 MCP（部署后用，HTTP）**

先设置访问令牌，再启动服务：

```bash
export CF_MCP_TOKEN=你的随机令牌
./cloudflare-manager serve
```

客户端配置（支持 Streamable HTTP 的客户端）：

```json
{
  "mcpServers": {
    "cloudflare-online": {
      "type": "http",
      "url": "https://cf.example.com/mcp",
      "headers": {
        "Authorization": "Bearer 你的随机令牌"
      }
    }
  }
}
```

不设 `CF_MCP_TOKEN` 时，`/mcp` 只接受 Web 会话 Cookie，适合在浏览器里已登录时使用。

### 在 MCP 里切换账户

两个 MCP 都用同一个 `account` 参数切换，无需重建连接：

```
cf_tunnels({ account: "公司A" })
cf_dns_list({ account: "个人", zone: "example.com" })
```

只配置了一个账户时可省略 `account`；配置多个时必须指定，否则会报错并列出候选。

### MCP 工具清单

| 工具               | 作用                                            |
| ------------------ | ----------------------------------------------- |
| `cf_accounts`      | 列出账户（token 脱敏）                          |
| `cf_request`       | 对任意端点发请求，`{account_id}` 占位符自动替换 |
| `cf_tunnels`       | 列出 Tunnel 与健康状态                          |
| `cf_tunnel_config` | 读取 ingress 规则                               |
| `cf_dns_list`      | 查询 DNS 记录                                   |
| `cf_abuse_reports` | 查询滥用举报                                    |
| `cf_search`        | **按关键词检索 API 端点**（支持中文）           |

`cf_search` 让 `cf_request` 的能力接近全量：不确定该调哪个接口时先搜，
找到路径后用 `cf_request` 执行。例如查"缓存"会返回 `purge_cache` 等端点。

---

## 二、常用命令

CLI（`cfm` 是 `cloudflare-manager-mcp` 的短别名，两者等价）：

| 命令                           | 作用                                                  |
| ------------------------------ | ----------------------------------------------------- |
| `cfm`                          | 显示帮助（不带子命令时不会启动服务）                  |
| `cfm start`                    | **在后台启动**服务，不占用当前终端                    |
| `cfm stop`                     | 停止后台服务                                          |
| `cfm status`                   | 查看后台服务状态（监听地址、PID、启动时间、日志位置） |
| `cfm serve`                    | 在前台启动（日志直接打终端，适合调试或交给 systemd）  |
| `cfm autostart enable`         | 登记开机自启，登录时自动 `start`                      |
| `cfm autostart disable`        | 取消开机自启                                          |
| `cfm autostart status`         | 查看是否已登记                                        |
| `cfm install [--force]`        | 安装到标准目录并接入用户 PATH                         |
| `cfm uninstall [--force]`      | 从标准目录移除并清理 PATH                             |
| `cfm mcp`                      | MCP stdio 服务，供本地客户端当子进程启动              |
| `cfm accounts`                 | 列出本机账户（token 脱敏）                            |
| `cfm tunnels [account]`        | 实时查询 Tunnel                                       |
| `cfm abuse [account]`          | 实时查询滥用举报                                      |
| `cfm tunnels [account] --save` | 查询后把该账户快照写入数据库，供 `cf_mgr_*` 工具读取  |
| `cfm version`                  | 打印版本号                                            |

`start` / `stop` / `status` / `serve` 都接受两个监听选项：

| 选项                  | 说明                             |
| --------------------- | -------------------------------- |
| `--port N`            | 监听端口，默认 `8787`            |
| `--bind localhost`    | **仅本机**可访问（默认，最安全） |
| `--bind lan`          | 所有网卡，局域网内其它设备可访问 |
| `--bind 192.168.1.10` | 只监听指定网卡                   |

```bash
cfm start                              # 后台启动，仅本机
cfm start --port 9000                  # 换端口
cfm start --port 9000 --bind lan       # 换端口 + 开放局域网
cfm status --port 9000                 # 查该端口上的实例
cfm stop --port 9000                   # 停该端口上的实例
```

> **同一份数据目录同时只允许一个服务实例。** 重复 `start` 会被拒绝并给出
> 已在运行的 PID 与地址；要改端口请先 `stop`。
>
> 绑到非回环地址时，服务连同它代管的多个账户 token 会对整个网络可见。
> 该场景**必须**配置 HTTPS 与强密码，或只在可信内网使用。

### 开机自启

```bash
cfm autostart enable     # 登录时自动启动
cfm autostart status     # 查看当前登记的命令
cfm autostart disable    # 取消
```

各平台都写入**当前用户**范围，不需要管理员/root 权限：

| 平台    | 登记位置                                             |
| ------- | ---------------------------------------------------- |
| Windows | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` |
| Linux   | `~/.config/autostart/cloudflare-manager.desktop`     |
| macOS   | `~/Library/LaunchAgents/cloudflare-manager.plist`    |

登记的命令是 `<可执行文件绝对路径> start`。这里用绝对路径而非 `cfm`：
开机语境下 PATH 未必包含 npm 全局目录，写 `cfm` 会导致自启静默失效。

> ⚠️ **升级后需要重新登记。** 通过 `npm i -g` 安装时，登记的可执行文件位于
> npm 全局目录下的平台包里（如
> `%APPDATA%\npm\node_modules\cloudflare-manager-mcp-win32-x64\bin\`）。
> 一旦执行过 `npm update -g`、`npm uninstall -g`，或切换了 Node 版本
> （nvm/fnm 会改变全局目录位置），该路径就不再有效，开机自启会失效。
>
> 因此**每次升级或切换 Node 版本后，请重新执行一次**：
>
> ```bash
> cfm autostart enable     # 覆盖旧登记，指向当前路径
> cfm autostart status     # 应显示「路径检查：可执行文件存在」
> ```
>
> `autostart status` 会校验登记路径是否仍然存在。若失效，它会明确报出
> 「登记已失效」并以退出码 1 结束，不会让问题静默存在。

### 后台进程管理

进程控制按下列方式实现，与平台原生工具保持一致：

| 操作         | Windows                               | Unix                        |
| ------------ | ------------------------------------- | --------------------------- |
| 判断存活     | `tasklist /FI "PID eq N"`             | `kill -0`（EPERM 也算存活） |
| 停止         | `taskkill /PID N /T /F`（连子进程树） | 杀进程组（Setsid 后等价）   |
| 端口占用排查 | `netstat -ano`                        | `lsof`，缺失时退回 `ss`     |

不使用 `os.FindProcess` 判断存活：Windows 上进程已退出但句柄未释放时它仍返回成功，
会把「已死」误判成「还活着」，导致服务崩溃后再也起不来。

端口回收只清理**进程名与本程序匹配**的残留实例，绝不按端口盲杀——
同端口上可能是完全无关的服务。

开发与测试：

| 命令                 | 作用                                                          |
| -------------------- | ------------------------------------------------------------- |
| `pnpm build`         | 构建前端 + 编译 Windows 二进制                                |
| `pnpm build:ui`      | 只构建前端                                                    |
| `pnpm build:linux`   | 交叉编译 Linux 二进制                                         |
| `pnpm build:release` | 构建带版本号的独立发布产物（免 Node，输出到 `dist/release/`） |
| `pnpm dev`           | 前端热更新（自动代理 `/api`）                                 |
| `pnpm start:web`     | 运行 Go 服务（开发模式）                                      |
| `pnpm start:mcp`     | 运行 MCP 服务                                                 |
| `pnpm test:go`       | Go 单元测试                                                   |
| `pnpm test:web`      | Web 端到端测试                                                |
| `pnpm test:mcp`      | MCP 冒烟测试                                                  |
| `pnpm verify`        | 账户配置校验                                                  |
| `pnpm test`          | 运行所有测试                                                  |

也可用 `pnpm --filter @cloudflare-manager/web <script>` 直接调单个包。

---

## 三、部署到服务器

### 交叉编译

Windows / macOS 上直接产出 Linux 静态二进制，服务器无需任何运行时：

```bash
pnpm build:linux                    # amd64
node apps/web/scripts/build-linux.mjs arm64   # ARM
```

产物为仓库根下的 `cloudflare-manager-linux-amd64`，**约 19 MB**（含 SQLite 引擎），静态链接且已 strip。

### 上传与运行

```bash
scp cloudflare-manager-linux-amd64 user@server:/opt/cloudflare-manager/cloudflare-manager
ssh user@server
chmod +x /opt/cloudflare-manager/cloudflare-manager
# 首次启动会自动创建 data/ 目录与数据库
# 账户可在 Web 界面里添加，无需手工创建文件
```

### systemd 服务

```ini
# /etc/systemd/system/cloudflare-manager.service
[Unit]
Description=Cloudflare 多账户管理
After=network.target

[Service]
Type=simple
User=cfmcp
WorkingDirectory=/opt/cloudflare-manager
Environment=CF_WEB_ADDR=127.0.0.1:8787
# 反向代理后必须开启，否则失败限流会把所有请求当成同一来源
Environment=CF_TRUST_PROXY=1
ExecStart=/opt/cloudflare-manager/cloudflare-manager
Restart=on-failure
RestartSec=5s

# 该进程持有多个账户的 API Token，权限需收紧
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/opt/cloudflare-manager

[Install]
WantedBy=multi-user.target
```

### 必须配置 HTTPS

**不要把服务暴露在公网 HTTP 上**，登录密码与 Cookie 会明文传输。推荐 Caddy：

```caddyfile
cf.example.com {
    reverse_proxy 127.0.0.1:8787
}
```

服务监听 `127.0.0.1`，由 Caddy 对外提供 443，此时设 `CF_TRUST_PROXY=1`。

---

## 四、环境变量

| 变量               | 默认值                                   | 说明                                                      |
| ------------------ | ---------------------------------------- | --------------------------------------------------------- |
| `CF_PORT`          | `8787`                                   | 监听端口                                                  |
| `CF_BIND`          | `127.0.0.1`                              | 绑定地址；`localhost` 仅本机、`lan` 开放局域网、或具体 IP |
| `CF_WEB_ADDR`      | —                                        | 完整 `host:port`，单独使用时可覆盖上面两项                |
| `CF_DATA_DIR`      | `%LOCALAPPDATA%\cloudflare-manager\data` | 数据目录，存放数据库与用户文件                            |
| `CF_DB_PATH`       | `<数据目录>/cloudflare.db`               | SQLite 数据库路径                                         |
| `CF_USERS_FILE`    | `<数据目录>/users.json`                  | 登录密码哈希                                              |
| `CF_ACCOUNTS_FILE` | 见上                                     | **仅用于启动时导入旧文本账户文件**                        |
| `CF_SESSION_DAYS`  | `7`                                      | 会话有效期（天）                                          |
| `CF_TRUST_PROXY`   | 关闭                                     | 为 `1` 时信任 `X-Forwarded-For`                           |
| `CF_READONLY`      | 关闭                                     | 为 `1` 时拒绝一切写操作                                   |
| `CF_MCP_TOKEN`     | 空                                       | `/mcp` 端点的 Bearer 令牌；为空时只接受 Web 会话          |
| `CF_LOCAL_ADDR`    | `127.0.0.1:8787`                         | 本机 CLI 复用常驻服务所用的回环地址                       |
| `CF_LOCAL_TOKEN`   | 自动生成                                 | 本机专用令牌，落在 `<数据目录>/local-token`               |
| `CF_NO_AUTOSPAWN`  | 关闭                                     | 为 `1` 时 CLI 不复用常驻服务，一律直连 Cloudflare         |

**注意**：`CF_ACCOUNTS_FILE` 在 v2 起只用于**迁移**——把旧的文本账户文件导入 SQLite。
日常读取与写入都走数据库，改这个变量不会影响已导入的数据。

### CLI 复用常驻服务

如果本机已经有服务在跑（`cfm start` 或 `cfm serve`），`cfm tunnels` / `cfm abuse`
会直接复用它的连接与缓存，省掉重复加载数据库和重复建连的开销：

```bash
cfm start            # 后台启动
cfm tunnels 我的账户  # 自动复用上面那个服务
cfm stop             # 用完停掉
```

几点行为约定：

- **CLI 从不启动进程**。服务没在跑就安静直连 Cloudflare，行为与没有这功能时完全一致。
  后台进程只能由你显式执行 `cfm start` 创建。
- 复用失败（令牌失配、端口被别的程序占用等）一律回退直连，只在 stderr 提示一句，
  不影响命令退出码。
- `--save` 始终直连：它要写快照库，而写库没有对应的 MCP 工具，绕经服务反而更慢。
- 不希望复用时设 `CF_NO_AUTOSPAWN=1`。

安全边界：`local-token` 仅本机回环地址可用——除令牌匹配外还强制校验请求来源，
即使令牌文件被同机其他用户读到，也无法从外部网络利用。删除该文件即可吊销，
下次启动 `serve` 会重新生成。

---

## 五、功能与安全

### 当前支持

**Web 界面（只读）**：多账户切换 · 域名列表 · DNS 记录查看与客户端过滤 ·
Tunnel 列表/状态/ingress 配置 · 滥用举报查询

**MCP 工具（两个版本各 7 个）**：账户列表 · 通用请求通道 · Tunnel ·
ingress 配置 · DNS 查询 · 滥用举报 · **端点检索**

注意：`cf_request` 是通用通道，**理论上可以做写操作**（取决于 token 权限）。
Web 界面对 Cloudflare 资源严格只读，但支持增删改**账户配置本身**。

### 账户写操作

Web 界面可对账户做增删改（写入 SQLite），涉及的安全措施：

| 措施             | 说明                                                            |
| ---------------- | --------------------------------------------------------------- |
| 事务写入         | SQLite 事务保证要么全成功要么不留痕，中断不会产生半条记录       |
| 写入前校验       | 拒绝空名、重名、非法 UTF-8、控制字符、含斜杠的名称              |
| 名称唯一         | 表级 `UNIQUE COLLATE NOCASE`，大小写不同也算重名                |
| token 脱敏       | 任何响应只返回 `cfat_xxxx…yyyy`，完整 token 不离开服务端        |
| token 必须先验证 | 添加时需通过「校验 Token」，避免存入失效凭证                    |
| 修改需重输       | 前端拿不到旧 token，改 token 必须完整输入新值                   |
| 删除双重确认     | 需输入账户名确认，且至少保留一个账户                            |
| 文件权限         | `data/` 目录 `0700`；数据库文件 Linux `0600` / Windows `icacls` |
| WAL 模式         | 读写不互相阻塞，支持界面与 MCP 客户端同时访问                   |

### 安全设计

- 密码用 Argon2id 哈希（`m=64MiB, t=3, p=2`）
- 会话 Cookie `HttpOnly` + `SameSite=Lax`，HTTPS 下自动加 `Secure`
- 同源连续失败 5 次锁定 15 分钟
- 前端只拿到脱敏 token，完整 token 不离开服务端
- Web API 不提供任意路径透传，所有 Cloudflare 端点白名单化
- MCP 端点需 Bearer token 或 Web 会话，两者都缺失时返回 401
- 响应带 `CSP`、`X-Frame-Options: DENY`、`Cache-Control: no-store`
- Windows 下用 `icacls` 收紧 `data/users.json` 与数据库文件的 ACL

### 暂不支持

Web 界面对 Cloudflare 资源的写操作（DNS 记录增删改、Tunnel 创建、ingress 编辑）· 多用户与权限隔离

---

## 六、开发

```bash
pnpm dev            # 前端热更新
pnpm start:web      # 另一个终端跑后端

pnpm test:go        # Go 单测
pnpm test:web       # 端到端
```

前端产物通过 `embed.FS` 编入 Go 二进制，因此 **`pnpm build` 的顺序不能颠倒**：先构建前端，再编译 Go。

---

## 七、故障排查

**页面显示 503「前端资源未构建」**
先 `pnpm build:ui`，再重新编译 Go。

**登录一直失败**
密码只在首次启动打印一次。检查 `data/users.json`；若存在但忘记密码，删除该文件后重启会重新生成。

**启动日志没有打印初始密码**
说明 `data/users.json` 已存在。想重置就删掉它再启动。

**账户全都消失了**
先看启动日志里的「账户数据库已就绪 路径=…」，确认服务读的是不是你预期的那个 `data/cloudflare.db`。
用 `CF_DATA_DIR` 指定数据目录后，路径若与之前不同，看到的自然就是一份空库。

**旧 accounts.json 没有自动导入**
导入只在「数据库为空」时发生。若库里已有账户，需先清空或换个新的 `CF_DB_PATH`。
也可查看启动日志是否有「旧账户文件导入失败」的警告。

**账户级 token 报「必须显式填写 account_id」**
`cfat_` 无法通过 `/accounts` 探测所属账户，须手动填 32 位 ID（Cloudflare 控制台账户首页或域名页 URL）。

**API 报「找不到域名」**
确认域名属于该账户，且 token 有 `Zone: Read`。

**失败限流误伤（反向代理后）**
请求来源都变成代理地址，设置 `CF_TRUST_PROXY=1`。

**`pnpm test:web` 报端口被占用**
脚本默认用 8799，该端口可能被系统保留。用 `CF_WEB_PORT=18899 pnpm test:web` 换端口。

**备份数据库时要注意什么**
`cloudflare.db`、`cloudflare.db-wal`、`cloudflare.db-shm` 三个文件必须一起复制。
WAL 模式下最近的写入可能还在 `-wal` 文件里，只拷 `.db` 会丢数据。
最稳妥是停服务后再拷整个 `data/` 目录。

---

## 许可证

[MIT](LICENSE) © wcpe

## 安全提示

本工具在本地保存多个 Cloudflare API Token，请务必：

- 不要提交 `data/` 目录（含数据库与本机令牌），已在 `.gitignore` 中排除
- 部署到公网前配置 HTTPS 与强密码；仅本机使用请保持默认的 `--bind localhost`
- Token 权限按最小必要授予，只读场景无需 Zone:Edit
