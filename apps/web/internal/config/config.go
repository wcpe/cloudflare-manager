// Package config 负责解析运行期配置，全部来自环境变量，便于部署时覆盖。
package config

import (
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

	// LocalAddr 是「本机 CLI 复用常驻服务」所用的监听地址。
	//
	// 与 Addr 分开而不是复用，是因为二者语义不同：
	// Addr 是面向浏览器的对外监听（可能是 0.0.0.0 或反代后的地址），
	// LocalAddr 必须是回环地址——它服务于同一台机器上的 CLI，
	// 不该因为对外监听改了端口/网卡就让 CLI 找不到服务。
	LocalAddr string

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
	defaultAddr        = "0.0.0.0:8787"
	defaultSessionDays = 7
	dbFileName         = "cloudflare.db"
	usersFileName      = "users.json"
	dataDirName        = "data"

	// defaultLocalAddr 固定为回环地址：本机服务的唯一用途是给本机 CLI 复用，
	// 绑到 0.0.0.0 会把一个「免认证即可用」的通道暴露到局域网。
	defaultLocalAddr = "127.0.0.1:8787"
)

// Load 从环境变量组装配置。缺失项使用默认值。
func Load() Config {
	cfg := Config{
		Addr:        envOr("CF_WEB_ADDR", defaultAddr),
		DataDir:     os.Getenv("CF_DATA_DIR"),
		DBPath:      os.Getenv("CF_DB_PATH"),
		UsersFile:   os.Getenv("CF_USERS_FILE"),
		SessionDays: defaultSessionDays,
		TrustProxy:  envBool("CF_TRUST_PROXY"),
		ReadOnly:    envBool("CF_READONLY"),
		MCPToken:    strings.TrimSpace(os.Getenv("CF_MCP_TOKEN")),
		LocalAddr:   envOr("CF_LOCAL_ADDR", defaultLocalAddr),
		LocalToken:  strings.TrimSpace(os.Getenv("CF_LOCAL_TOKEN")),
		NoAutoSpawn: envBool("CF_NO_AUTOSPAWN"),
	}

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
func DefaultAddr() string { return defaultAddr }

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
