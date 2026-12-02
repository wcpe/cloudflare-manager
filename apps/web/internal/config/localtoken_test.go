package config

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// 本机令牌读写的测试。
//
// 全部只在临时目录里做文件读写，不启动进程、不监听端口。

// 首次调用应生成令牌并落盘。
func TestLoadOrCreateLocalTokenGenerates(t *testing.T) {
	dir := t.TempDir()

	token, err := LoadOrCreateLocalToken(dir)
	if err != nil {
		t.Fatalf("生成令牌失败：%v", err)
	}
	if token == "" {
		t.Fatal("生成的令牌不应为空")
	}
	// 32 字节 hex = 64 字符。太短意味着随机性不足。
	if len(token) != 64 {
		t.Errorf("令牌长度应为 64，实际 %d：%q", len(token), token)
	}

	// 必须真的落盘，否则每次 CLI 调用都会生成新令牌，与 serve 失配
	raw, err := os.ReadFile(LocalTokenPath(dir))
	if err != nil {
		t.Fatalf("令牌文件应存在：%v", err)
	}
	if strings.TrimSpace(string(raw)) != token {
		t.Errorf("文件内容与返回值不一致：%q vs %q", strings.TrimSpace(string(raw)), token)
	}
}

// 已有令牌必须被复用，不能每次重新生成。
//
// 反复生成会让正在运行的 serve 与 CLI 失配，
// 表现为「刚才还好好的，突然就 401 了」，很难排查。
func TestLoadOrCreateLocalTokenReuses(t *testing.T) {
	dir := t.TempDir()

	first, err := LoadOrCreateLocalToken(dir)
	if err != nil {
		t.Fatalf("首次生成失败：%v", err)
	}

	second, err := LoadOrCreateLocalToken(dir)
	if err != nil {
		t.Fatalf("二次读取失败：%v", err)
	}
	if first != second {
		t.Errorf("已有令牌应被复用：首次 %q，二次 %q", first, second)
	}
}

// 文件存在但内容为空（写入中断的残留）时应重新生成，而不是返回空令牌。
func TestLoadOrCreateLocalTokenRecoversFromEmptyFile(t *testing.T) {
	dir := t.TempDir()
	path := LocalTokenPath(dir)
	if err := os.WriteFile(path, []byte("\n  \n"), 0o600); err != nil {
		t.Fatalf("预置空文件失败：%v", err)
	}

	token, err := LoadOrCreateLocalToken(dir)
	if err != nil {
		t.Fatalf("应能从空文件恢复：%v", err)
	}
	if token == "" {
		t.Fatal("恢复后不应返回空令牌")
	}
}

// 数据目录不存在时应自动创建，而不是报错。
// CLI 首次运行时就处于这个状态。
func TestLoadOrCreateLocalTokenCreatesDataDir(t *testing.T) {
	base := t.TempDir()
	// 多套一层不存在的目录，验证 MkdirAll 而非 Mkdir
	dir := filepath.Join(base, "nested", "data")

	token, err := LoadOrCreateLocalToken(dir)
	if err != nil {
		t.Fatalf("应自动创建数据目录：%v", err)
	}
	if token == "" {
		t.Fatal("令牌不应为空")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("数据目录应已被创建：%v", err)
	}
}

// 两次生成的令牌必须不同（随机源有效）。
func TestLoadOrCreateLocalTokenIsRandom(t *testing.T) {
	a, err := LoadOrCreateLocalToken(t.TempDir())
	if err != nil {
		t.Fatalf("生成失败：%v", err)
	}
	b, err := LoadOrCreateLocalToken(t.TempDir())
	if err != nil {
		t.Fatalf("生成失败：%v", err)
	}
	if a == b {
		t.Fatal("不同数据目录的令牌不应相同，随机源可能失效")
	}
}

// 并发首次调用不应产生撕裂的令牌文件。
//
// 两个 CLI 同时启动时确实可能同时走到这里，必须保证
// 要么读到同一个令牌，要么各自拿到完整有效的值，而不是半截内容。
func TestLoadOrCreateLocalTokenConcurrent(t *testing.T) {
	dir := t.TempDir()

	const n = 8
	tokens := make([]string, n)
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(idx int) {
			defer wg.Done()
			tok, err := LoadOrCreateLocalToken(dir)
			if err != nil {
				return
			}
			tokens[idx] = tok
		}(i)
	}
	wg.Wait()

	// 最终文件内容必须是完整令牌，不能被写入交错破坏
	raw, err := os.ReadFile(LocalTokenPath(dir))
	if err != nil {
		t.Fatalf("令牌文件应存在：%v", err)
	}
	final := strings.TrimSpace(string(raw))
	if len(final) != 64 {
		t.Errorf("令牌文件被并发写坏，长度 %d：%q", len(final), final)
	}
}

// 环境变量应覆盖端口与绑定地址，并正确派生出监听地址与探测地址。
func TestLoadLocalSettingsFromEnv(t *testing.T) {
	t.Setenv("CF_WEB_ADDR", "")
	t.Setenv("CF_PORT", "9999")
	t.Setenv("CF_BIND", "lan")
	t.Setenv("CF_LOCAL_TOKEN", "env-token")
	t.Setenv("CF_NO_AUTOSPAWN", "1")

	cfg := Load()
	if cfg.Port != 9999 {
		t.Errorf("Port 未从环境变量读取：%d", cfg.Port)
	}
	if cfg.BindHost != "0.0.0.0" {
		t.Errorf("BindHost 应把 lan 归一化成 0.0.0.0，实际 %q", cfg.BindHost)
	}
	// 绑 0.0.0.0 时实际监听地址是 0.0.0.0:9999，
	// 但 CLI 必须用回环地址去连（0.0.0.0 不是有效目标）。
	if cfg.Addr != "0.0.0.0:9999" {
		t.Errorf("Addr 不符：%q", cfg.Addr)
	}
	if cfg.LocalAddr != "127.0.0.1:9999" {
		t.Errorf("LocalAddr 应回落到回环地址：%q", cfg.LocalAddr)
	}
	if cfg.LocalToken != "env-token" {
		t.Errorf("LocalToken 未从环境变量读取：%q", cfg.LocalToken)
	}
	if !cfg.NoAutoSpawn {
		t.Error("NoAutoSpawn 未从环境变量读取")
	}
}

// 默认必须只绑定回环地址：本服务代管多个账户的 token，
// 默认开放到局域网属于严重的安全默认值错误。
func TestLoadDefaultsToLoopback(t *testing.T) {
	for _, k := range []string{"CF_WEB_ADDR", "CF_PORT", "CF_BIND"} {
		t.Setenv(k, "")
	}

	cfg := Load()
	if cfg.BindHost != "127.0.0.1" {
		t.Errorf("默认绑定应为 127.0.0.1，实际 %q", cfg.BindHost)
	}
	if cfg.Port != DefaultPort {
		t.Errorf("默认端口应为 %d，实际 %d", DefaultPort, cfg.Port)
	}
	if !IsLoopbackBind(cfg.BindHost) {
		t.Error("默认绑定必须被判定为回环")
	}
}

// CF_WEB_ADDR 在未单独指定 CF_PORT/CF_BIND 时生效，保证既有配置不被破坏。
func TestLoadWebAddrWorksAlone(t *testing.T) {
	t.Setenv("CF_WEB_ADDR", "10.0.0.5:7000")
	t.Setenv("CF_PORT", "")
	t.Setenv("CF_BIND", "")

	cfg := Load()
	if cfg.Addr != "10.0.0.5:7000" {
		t.Errorf("CF_WEB_ADDR 应生效，实际 %q", cfg.Addr)
	}
}

// 显式设置 CF_PORT/CF_BIND 时覆盖 CF_WEB_ADDR：它们更具体，
// 让用户能「沿用地址、只改端口」而不必重写完整地址。
func TestExplicitPortAndBindOverrideWebAddr(t *testing.T) {
	t.Setenv("CF_WEB_ADDR", "10.0.0.5:7000")
	t.Setenv("CF_PORT", "9999")
	t.Setenv("CF_BIND", "lan")

	cfg := Load()
	if cfg.Addr != "0.0.0.0:9999" {
		t.Errorf("显式的 CF_PORT/CF_BIND 应覆盖 CF_WEB_ADDR，实际 %q", cfg.Addr)
	}
}

// 只改端口时，绑定地址应沿用 CF_WEB_ADDR 里的主机。
func TestOnlyPortOverridesKeepsHost(t *testing.T) {
	t.Setenv("CF_WEB_ADDR", "10.0.0.5:7000")
	t.Setenv("CF_PORT", "9999")
	t.Setenv("CF_BIND", "")

	cfg := Load()
	if cfg.Addr != "10.0.0.5:9999" {
		t.Errorf("应沿用主机只改端口，实际 %q", cfg.Addr)
	}
}

// 绑定值归一化与探测地址推导。
func TestBindHostHelpers(t *testing.T) {
	binds := map[string]string{
		"":          "127.0.0.1",
		"localhost": "127.0.0.1",
		"local":     "127.0.0.1",
		"LAN":       "0.0.0.0",
		"all":       "0.0.0.0",
		"192.168.1.10": "192.168.1.10",
	}
	for in, want := range binds {
		if got := NormalizeBindHost(in); got != want {
			t.Errorf("NormalizeBindHost(%q) = %q，期望 %q", in, got, want)
		}
	}

	probes := map[string]string{
		"0.0.0.0":      "127.0.0.1",
		"":             "127.0.0.1",
		"::":           "::1",
		"192.168.1.10": "192.168.1.10",
		"127.0.0.1":    "127.0.0.1",
	}
	for in, want := range probes {
		if got := ProbeHost(in); got != want {
			t.Errorf("ProbeHost(%q) = %q，期望 %q", in, got, want)
		}
	}

	loopbacks := map[string]bool{
		"127.0.0.1": true,
		"::1":       true,
		"127.0.0.5": true,
		"0.0.0.0":   false,
		"192.168.1.10": false,
	}
	for in, want := range loopbacks {
		if got := IsLoopbackBind(in); got != want {
			t.Errorf("IsLoopbackBind(%q) = %v，期望 %v", in, got, want)
		}
	}
}
