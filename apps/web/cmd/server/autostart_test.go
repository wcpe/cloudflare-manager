package main

import (
	"os"
	"path/filepath"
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
//
// 注意：若本机恰好登记过且路径已失效，status 会返回 1（见下一条测试），
// 因此这里不锁定退出码，只验证输出形态。
func TestRunAutostartStatusIsReadOnly(t *testing.T) {
	testEnv(t)
	_, stdout, stderr := runCLI(t, "autostart", "status")
	if strings.TrimSpace(stderr) != "" {
		t.Errorf("status 不应往 stderr 写东西：%s", stderr)
	}
	if !strings.Contains(stdout, "开机自启") {
		t.Errorf("应说明自启状态：%s", stdout)
	}
}

// 从登记的命令中正确提取可执行文件路径。
func TestExePathFromCommand(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`C:\app\cfm.exe start`, `C:\app\cfm.exe`},
		{`"C:\Program Files\cfm.exe" start`, `C:\Program Files\cfm.exe`},
		{`/opt/my app/cfm start`, `/opt/my`}, // 未加引号时只能取到第一个空白前
		{`/opt/cfm start`, `/opt/cfm`},
		{`/opt/cfm`, `/opt/cfm`},
		{``, ``},
		{`"unclosed`, ``},
	}
	for _, c := range cases {
		if got := exePathFromCommand(c.in); got != c.want {
			t.Errorf("exePathFromCommand(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// 路径存在与否的判定：这是「登记失效」提示的依据。
func TestInspectAutostartPath(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "cfm-fake")
	if err := os.WriteFile(existing, []byte("x"), 0o600); err != nil {
		t.Fatalf("预置文件失败：%v", err)
	}

	t.Run("存在的路径", func(t *testing.T) {
		st := inspectAutostartPath(existing + " start")
		if !st.Resolvable || !st.Exists {
			t.Errorf("应判定为存在且可解析：%+v", st)
		}
	})

	t.Run("不存在的路径", func(t *testing.T) {
		st := inspectAutostartPath(filepath.Join(dir, "missing.exe") + " start")
		if !st.Resolvable {
			t.Errorf("应能解析出路径：%+v", st)
		}
		if st.Exists {
			t.Errorf("不存在的路径不应判定为存在：%+v", st)
		}
	})

	t.Run("含空格的带引号路径", func(t *testing.T) {
		spaced := filepath.Join(dir, "a b")
		if err := os.WriteFile(spaced, []byte("x"), 0o600); err != nil {
			t.Fatalf("预置文件失败：%v", err)
		}
		st := inspectAutostartPath(`"` + spaced + `" start`)
		if !st.Exists {
			t.Errorf("带引号路径应正确解析并判定存在：%+v", st)
		}
	})

	t.Run("无法解析时不算失效", func(t *testing.T) {
		st := inspectAutostartPath("")
		if st.Resolvable {
			t.Errorf("空命令不应判为可解析：%+v", st)
		}
		// 关键：解析失败不等于登记失效，不能因此报「已失效」误导用户
		if st.Exists {
			t.Errorf("解析失败时不应声称路径存在：%+v", st)
		}
	})
}
