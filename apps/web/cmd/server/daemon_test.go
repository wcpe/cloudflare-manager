package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcpe/cloudflare-manager/internal/config"
)

// 后台服务管理的测试。
//
// 严格要求（出过事故，见 daemon.go 顶部说明）：
//   - 绝不调用真实 startDaemon 去创建进程；
//   - 绝不启动 serve、占端口、写用户目录。
//
// 因此这里只覆盖三块纯逻辑：测试二进制识别、PID 文件读写、
// 以及 start 在测试环境被拒绝这一道安全闸门。

// 测试二进制必须被识别出来——这是防止递归自我复制的唯一保证。
func TestIsTestBinary(t *testing.T) {
	cases := []struct {
		exe  string
		want bool
	}{
		{`C:\tmp\go-build123\b001\server.test.exe`, true},
		{`/tmp/go-build456/b001/server.test`, true},
		{`server.test.exe`, true},
		{`server.test`, true},
		{`/tmp/go-build789/b001/cloudflare-manager`, true},
		{`C:\app\cloudflare-manager.exe`, false},
		{`/usr/local/bin/cloudflare-manager`, false},
		{`cfm`, false},
	}
	for _, c := range cases {
		if got := isTestBinary(c.exe); got != c.want {
			t.Errorf("isTestBinary(%q) = %v，期望 %v", c.exe, got, c.want)
		}
	}
}

// 测试二进制下 start 必须直接拒绝，且不创建任何进程。
//
// 这条断言的价值在于：即使将来有人在测试里误调 runStart，
// 也不会引发递归拉起，而是得到一个明确的错误退出。
func TestRunStartRefusesInTestEnvironment(t *testing.T) {
	testEnv(t)

	code, stdout, stderr := runCLI(t, "start")
	if code == 0 {
		t.Fatalf("测试环境中 start 不应成功，stdout：%s", stdout)
	}
	if !strings.Contains(stderr, "测试环境") {
		t.Errorf("应说明拒绝了启动：%s", stderr)
	}
}

// PID 文件写出后应能原样读回。
func TestPIDFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig(dir)

	if err := writePIDFile(cfg, 4242, `C:\app\cloudflare-manager.exe`); err != nil {
		t.Fatalf("写入 PID 文件失败：%v", err)
	}

	state, ok := readPIDFile(dir)
	if !ok {
		t.Fatal("应能读回 PID 文件")
	}
	if state.PID != 4242 {
		t.Errorf("PID 不符：%d", state.PID)
	}
	if state.Addr != cfg.LocalAddr {
		t.Errorf("地址不符：%q", state.Addr)
	}
	if state.StartedAt == "" {
		t.Error("应记录启动时间")
	}
}

// PID 文件不存在时应返回 ok=false，而不是报错或 panic。
func TestReadPIDFileMissing(t *testing.T) {
	dir := t.TempDir()
	if _, ok := readPIDFile(dir); ok {
		t.Fatal("文件不存在时应返回 false")
	}
}

// 内容损坏的 PID 文件应被当作不存在：宁可不停止，也不要按垃圾数据去杀进程。
func TestReadPIDFileCorrupted(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(pidFilePath(dir), []byte("not json{"), 0o600); err != nil {
		t.Fatalf("预置损坏文件失败：%v", err)
	}
	if _, ok := readPIDFile(dir); ok {
		t.Fatal("损坏内容不应被解析成功")
	}
}

// PID 为非正数时同样视为无效，避免出现 kill(0) 这种危险行为。
func TestReadPIDFileRejectsNonPositivePID(t *testing.T) {
	dir := t.TempDir()
	for _, pid := range []int{0, -1} {
		raw, _ := json.Marshal(daemonState{PID: pid})
		if err := os.WriteFile(pidFilePath(dir), raw, 0o600); err != nil {
			t.Fatalf("预置文件失败：%v", err)
		}
		if _, ok := readPIDFile(dir); ok {
			t.Errorf("PID=%d 应被视为无效", pid)
		}
	}
}

// status 在服务未运行时应如实汇报，并清理陈旧 PID 记录。
//
// 用 127.0.0.1:1 指向一个几乎不可能被监听的端口，
// 因此这里的判定必然走「未运行」分支，不会触碰真实服务。
func TestRunStatusReportsNotRunning(t *testing.T) {
	dbPath := testEnv(t)
	dir := filepath.Dir(dbPath)
	t.Setenv("CF_LOCAL_ADDR", "127.0.0.1:1")

	// 预置一个陈旧 PID 记录，status 应顺手清掉
	if err := writePIDFile(testConfig(dir), 999999, "cloudflare-manager"); err != nil {
		t.Fatalf("预置 PID 文件失败：%v", err)
	}

	code, stdout, _ := runCLI(t, "status")
	if code != 0 {
		t.Fatalf("status 应返回 0，实际 %d", code)
	}
	if !strings.Contains(stdout, "未运行") {
		t.Errorf("应报告未运行：%s", stdout)
	}
	if _, err := os.Stat(pidFilePath(dir)); !os.IsNotExist(err) {
		t.Error("陈旧 PID 文件应已被清理")
	}
}

// stop 在服务未运行时不应尝试结束任何进程，且返回 0。
func TestRunStopWhenNotRunning(t *testing.T) {
	dbPath := testEnv(t)
	dir := filepath.Dir(dbPath)
	t.Setenv("CF_LOCAL_ADDR", "127.0.0.1:1")

	// 预置一个指向不存在进程的 PID，确保 stop 不会真的去 kill 它
	if err := writePIDFile(testConfig(dir), 999999, "cloudflare-manager"); err != nil {
		t.Fatalf("预置 PID 文件失败：%v", err)
	}

	code, stdout, _ := runCLI(t, "stop")
	if code != 0 {
		t.Fatalf("未运行时 stop 应返回 0，实际 %d", code)
	}
	if !strings.Contains(stdout, "未在运行") {
		t.Errorf("应说明未在运行：%s", stdout)
	}
	if _, err := os.Stat(pidFilePath(dir)); !os.IsNotExist(err) {
		t.Error("陈旧 PID 文件应已被清理")
	}
}

// testConfig 构造一个指向临时目录的最小配置，避免触碰真实数据目录。
func testConfig(dir string) config.Config {
	return config.Config{
		DataDir:   dir,
		LocalAddr: "127.0.0.1:1",
	}
}
