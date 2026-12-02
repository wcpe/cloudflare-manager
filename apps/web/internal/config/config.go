// Package config 负责解析运行期配置，全部来自环境变量，便于部署时覆盖。
package config

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config 汇总服务运行所需的全部配置项。
type Config struct {
	// Addr 是 HTTP 监听地址。默认对所有网卡开放，便于部署到服务器；
	// 仅本机使用时请设为 127.0.0.1:8787。
	Addr string

	// DataDir 是数据目录，存放数据库与用户文件。
	// 默认取用户级应用数据目录（与 MCP 服务共享同一份账户数据），
	// 便携部署时用 CF_DATA_DIR 指定。
	DataDir string

	// DBPath 是 SQLite 数据库文件路径。
	DBPath string
	// UsersFile 是登录用户文件路径。
	UsersFile string

	// LegacyAccountsFile 是旧版账户文件路径。
	// 若该文件存在且数据库为空，启动时会自动导入一次。
	LegacyAccountsFile string

	// SessionDays 是会话有效期（天）。
	SessionDays int
	// TrustProxy 为真时信任 X-Forwarded-For，用于反向代理后获取真实客户端 IP。
	TrustProxy bool
	// ReadOnly 为真时拒绝一切写操作。
	ReadOnly bool
	// MCPToken 是 /mcp 端点的 Bearer 访问令牌。
	// 为空时 MCP 端点只接受 Web 会话认证。
	MCPToken string

	// LocalAddr 是「本机 CLI 复用常驻服务」所用的探测地址。
	//
	// 与 Addr 分开而不是复用，是因为二者语义不同：
	// Addr 是实际的监听地址（可能绑 0.0.0.0 对外提供服务），
	// LocalAddr 是同一台机器上的 CLI 去连它时该用的地址——
	// 服务绑 0.0.0.0 时 CLI 应当连 127.0.0.1，而不是连 0.0.0.0。
	// 由 BindHost 与 Port 推导，不再单独配置，避免两者不一致。
	LocalAddr string

	// Port 是监听端口。
	Port int

	// BindHost 是监听绑定的主机地址。
	//
	// 取值决定谁能访问：
	//   - 127.0.0.1 / ::1        仅本机（默认，最安全）
	//   - 0.0.0.0 / ::           所有网卡（含局域网；这里的服务代管多个
	//                            Cloudflare token，暴露到局域网需谨慎）
	//   - 具体 IP（如 192.168.1.10）只监听该网卡
	BindHost string

	// LocalToken 是本机 CLI 访问 /mcp 的专用令牌。
	//
	// 与 MCPToken 分离：MCPToken 是给外部自动化客户端用的、需要用户手工配置；
	// LocalToken 由程序自动生成并落在数据目录，仅本机可达，用完即走。
	// 为空表示本机令牌功能未启用（例如显式关闭了自动复用）。
	LocalToken string

	// NoAutoSpawn 为真时，CLI 不复用本机常驻服务，一律直连 Cloudflare。
	// 注意：CLI 从不启动进程，本开关只控制「是否尝试复用已在跑的 serve」。
	NoAutoSpawn bool
}

// 默认值集中在此，便于阅读与测试覆盖。
const (
	defaultSessionDays = 7
	dbFileName         = "cloudflare.db"
	usersFileName      = "users.json"
	dataDirName        = "data"

	// DefaultPort 是默认监听端口。
	DefaultPort = 8787

	// DefaultBindHost 默认为回环地址。
	//
	// 不默认 0.0.0.0：本服务代管多个账户的 Cloudflare token，
	// 且默认没有配置 HTTPS，绑到所有网卡等于把它们暴露给整个局域网。
	// 需要局域网访问时由用户显式指定 --bind lan。
	DefaultBindHost = "127.0.0.1"
)

// Load 从环境变量组装配置。缺失项使用默认值。
func Load() Config {
	cfg := Config{
		DataDir:     os.Getenv("CF_DATA_DIR"),
		DBPath:      os.Getenv("CF_DB_PATH"),
		UsersFile:   os.Getenv("CF_USERS_FILE"),
		SessionDays: defaultSessionDays,
		TrustProxy:  envBool("CF_TRUST_PROXY"),
		ReadOnly:    envBool("CF_READONLY"),
		MCPToken:    strings.TrimSpace(os.Getenv("CF_MCP_TOKEN")),
		LocalToken:  strings.TrimSpace(os.Getenv("CF_LOCAL_TOKEN")),
		NoAutoSpawn: envBool("CF_NO_AUTOSPAWN"),
	}

	// 监听地址的三种来源，优先级从高到低：
	//   CF_WEB_ADDR（完整 host:port，兼容旧配置）
	//   CF_PORT + CF_BIND（分开配置，更直观；单独设其中一项时只覆盖那一项）
	//   内置默认值
	// 统一解析成 BindHost + Port，再据此推导实际监听地址与 CLI 探测地址，
	// 避免这三者各算一次而不一致。
	bindHost, port := DefaultBindHost, DefaultPort

	webAddr := strings.TrimSpace(os.Getenv("CF_WEB_ADDR"))
	webHost, webPort, webOK := "", 0, false
	if webAddr != "" {
		if h, p, err := net.SplitHostPort(webAddr); err == nil {
			webHost = h
			webOK = true
			// 端口解析失败就保留默认值：地址里带非数字端口属于配置错误，
			// 但没必要在这里中断启动，后续监听会给出更明确的报错。
			if n, convErr := strconv.Atoi(p); convErr == nil && n > 0 && n <= 65535 {
				webPort = n
			}
		}
	}
	if webOK {
		bindHost, port = webHost, webPort
	}

	// CF_BIND / CF_PORT 作为更细粒度的覆盖：显式设置时才生效。
	// 这样既保留 CF_WEB_ADDR 的兼容性，又允许「只改端口、地址沿用」。
	if raw := strings.TrimSpace(os.Getenv("CF_BIND")); raw != "" {
		bindHost = NormalizeBindHost(raw)
	}
	if raw := strings.TrimSpace(os.Getenv("CF_PORT")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 65535 {
			port = n
		}
	}

	cfg.BindHost = bindHost
	cfg.Port = port
	cfg.Addr = net.JoinHostPort(bindHost, strconv.Itoa(port))
	// CLI 探测地址：绑 0.0.0.0/:: 时用回环地址去连，
	// 否则直接用绑定的那个地址。
	cfg.LocalAddr = net.JoinHostPort(ProbeHost(bindHost), strconv.Itoa(port))

	// 数据目录：显式指定优先，否则取二进制旁的 data/
	if cfg.DataDir == "" {
		cfg.DataDir = defaultDataDir()
	}
	if cfg.DBPath == "" {
		cfg.DBPath = filepath.Join(cfg.DataDir, dbFileName)
	}
	if cfg.UsersFile == "" {
		cfg.UsersFile = filepath.Join(cfg.DataDir, usersFileName)
	}

	// 旧的 accounts.json 位置，用于一次性迁移
	cfg.LegacyAccountsFile = os.Getenv("CF_ACCOUNTS_FILE")
	if cfg.LegacyAccountsFile == "" {
		cfg.LegacyAccountsFile = defaultLegacyAccountsPath()
	}

	if raw := os.Getenv("CF_SESSION_DAYS"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 365 {
			cfg.SessionDays = n
		}
	}

	return cfg
}

// DefaultAddr 返回 HTTP 监听地址的默认值。
//
// 导出是为了让帮助文本与真实默认值同源：曾经 help 里硬编码过这个字符串，
// 改默认值后帮助就骗人了。
func DefaultAddr() string {
	return net.JoinHostPort(DefaultBindHost, strconv.Itoa(DefaultPort))
}

// NormalizeBindHost 把用户写的绑定值归一化成可用的主机地址。
//
// 直接让人写 IP 不友好，因此支持几个语义化预设：
//
//	localhost / local / 空 → 127.0.0.1（仅本机）
//	lan / all              → 0.0.0.0（所有网卡，含局域网）
//	其它值                 → 视为具体 IP 或主机名，原样返回
//
// 这个函数只做归一化，不做校验——非法值最终会由监听时自然报错，
// 那时候的错误信息（如 cannot assign requested address）已经足够定位。
func NormalizeBindHost(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "localhost", "local", "loopback":
		return "127.0.0.1"
	case "lan", "all", "any", "public":
		return "0.0.0.0"
	default:
		return strings.TrimSpace(raw)
	}
}

// ProbeHost 返回「本机进程连这个监听地址时应该用哪个主机」。
//
// 绑 0.0.0.0 或 :: 时不能拿它本身去连（0.0.0.0 不是有效目标地址），
// 必须换成回环地址。绑具体网卡 IP 时就照该 IP 连。
func ProbeHost(bindHost string) string {
	switch bindHost {
	case "", "0.0.0.0":
		return "127.0.0.1"
	case "::", "[::]":
		return "::1"
	default:
		return bindHost
	}
}

// IsLoopbackBind 判断该绑定是否只对本机开放。
//
// 用于启动时给出恰当的安全提示：绑到非回环地址意味着
// 服务（连同它代管的账户 token）对整个网络可见。
func IsLoopbackBind(bindHost string) bool {
	switch bindHost {
	case "127.0.0.1", "::1", "localhost", "":
		return true
	default:
		// 其余 127.0.0.0/8 地址同样属于回环
		if ip := net.ParseIP(bindHost); ip != nil && ip.IsLoopback() {
			return true
		}
		return false
	}
}

// DefaultDataDirForOS 返回指定平台的数据目录默认值，仅用于帮助文本展示。
//
// 为什么要传平台名而不是用 runtime.GOOS：帮助文本要同时告诉用户
// 「Windows 上是哪个、Linux/macOS 上是哪个」，好让他们在跨平台部署时
// 心里有数；用 runtime.GOOS 只能显示当前平台那一个。
//
// 不能用 filepath.Join 拼这些路径：它按**当前**平台选分隔符，
// 于是在 Windows 上生成帮助文本时，Unix 路径会被拼成
// `~\.local\share\...` 这种既不像 Windows 也不像 Unix 的东西。
// 帮助文本描述的是别的平台，必须硬编码该平台的写法。
//
// 取值必须与 defaultDataDir 的实际逻辑保持一致——改那边时同步改这里。
func DefaultDataDirForOS(osName string) string {
	if osName == "windows" {
		return `%LOCALAPPDATA%\cloudflare-manager\` + dataDirName
	}
	return "~/.local/share/cloudflare-manager/" + dataDirName
}

// defaultDataDir 决定数据目录默认位置。
//
// 默认放在用户级应用数据目录（%LOCALAPPDATA%\cloudflare-manager\data），
// 而不是二进制同级：MCP 服务是独立安装的 npm 包，找不到本二进制的所在目录，
// 只有固定在用户级路径，两端才能默认读到同一份账户数据。
//
// 需要便携部署（整个目录拷到服务器）时用 CF_DATA_DIR 显式指定即可。
func defaultDataDir() string {
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		return filepath.Join(base, "cloudflare-manager", dataDirName)
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "share", "cloudflare-manager", dataDirName)
	}
	// 最后兜底：当前工作目录下的 data/
	return dataDirName
}

// defaultLegacyAccountsPath 返回旧版账户文件位置，仅用于一次性导入。
// Windows 本地开发时曾放在 %LOCALAPPDATA%，其余情况在二进制旁。
func defaultLegacyAccountsPath() string {
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		return filepath.Join(base, "cloudflare-manager", "accounts.json")
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), "accounts.json")
	}
	return "accounts.json"
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	return v == "1" || v == "true" || v == "yes"
}
