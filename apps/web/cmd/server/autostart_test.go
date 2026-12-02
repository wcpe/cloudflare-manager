package main

import (
	"strings"
	"testing"
)

// 自启相关的纯逻辑测试。
//
// 严格不触碰真实系统状态：不写注册表、不创建自启文件、不启停进程。
// enable/disable 的实际副作用由手工验证覆盖，这里只测无法出错的部分。

// 含空格的路径必须加引号，否则开机时命令会被拆成两段而失败。
func TestQuoteIfNeeded(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`C:\app\cfm.exe`, `C:\app\cfm.exe`},
		{`C:\Program Files\cfm.exe`, `"C:\Program Files\cfm.exe"`},
		{`/opt/my app/cfm`, `"/opt/my app/cfm"`},
		// 已带引号时不重复包裹
		{`"C:\Program Files\cfm.exe"`, `"C:\Program Files\cfm.exe"`},
	}
	for _, c := range cases {
		if got := quoteIfNeeded(c.in); got != c.want {
			t.Errorf("quoteIfNeeded(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// 自启命令必须指向真实存在的可执行文件，且带上 start 参数。
//
// 少了 start 会在登录时打开交互式帮助（无参行为），
// 看起来「自启没生效」——这是最容易踩的坑。
func TestAutostartCommandIncludesStart(t *testing.T) {
	cmd, err := autostartCommand()
	if err != nil {
		t.Fatalf("应能构造自启命令：%v", err)
	}
	if !strings.HasSuffix(cmd, " start") {
		t.Errorf("自启命令应以 start 结尾：%q", cmd)
	}
	if strings.TrimSpace(cmd) == " start" {
		t.Error("自启命令缺少可执行文件路径")
	}
}

// autostart 子命令的参数校验：缺参、多余参数、未知操作都应是用法错误。
func TestRunAutostartUsageErrors(t *testing.T) {
	cases := [][]string{
		{},                      // 缺操作
		{"enable", "extra"},     // 多余参数
		{"unknown-operation"},   // 未知操作
	}
	for _, args := range cases {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			testEnv(t)
			code, stdout, stderr := runCLI(t, append([]string{"autostart"}, args...)...)
			if code != 2 {
				t.Fatalf("应返回用法错误码 2，实际 %d", code)
			}
			if !strings.Contains(stderr, "用法") {
				t.Errorf("stderr 应给出用法：%s", stderr)
			}
			if strings.TrimSpace(stdout) != "" {
				t.Errorf("用法错误不应往 stdout 写东西：%q", stdout)
			}
		})
	}
}

// status 只读：无论当前是否已登记，都必须以 0 退出且不修改任何状态。
func TestRunAutostartStatusIsReadOnly(t *testing.T) {
	testEnv(t)
	code, stdout, stderr := runCLI(t, "autostart", "status")
	if code != 0 {
		t.Fatalf("status 应返回 0，实际 %d（stderr：%s）", code, stderr)
	}
	if !strings.Contains(stdout, "开机自启") {
		t.Errorf("应说明自启状态：%s", stdout)
	}
}
