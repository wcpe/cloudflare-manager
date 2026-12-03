package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 安装子命令的测试。
//
// 严格不写用户目录、不改 PATH、不复制二进制到真实安装位置：
// 这些是持久副作用，一旦在测试里发生，会污染开发机环境。
// 因此只覆盖纯逻辑：路径计算、同路径判断、参数校验、测试环境拒绝。

// 安装文件名应为 cfm（Windows 带 .exe），而不是长包名。
//
// 这是用户日常敲的命令，名字太长会失去「装到标准目录」的意义。
func TestInstalledBinaryName(t *testing.T) {
	got := installedBinaryName()
	if isWindows() {
		if got != "cfm.exe" {
			t.Errorf("Windows 上应为 cfm.exe，实际 %q", got)
		}
		return
	}
	if got != "cfm" {
		t.Errorf("Unix 上应为 cfm，实际 %q", got)
	}
}

// 安装路径必须落在数据目录下的 bin/ 子目录。
func TestInstallTargetPath(t *testing.T) {
	dir := t.TempDir()
	got := installTargetPath(dir)
	want := filepath.Join(dir, "bin", installedBinaryName())
	if got != want {
		t.Errorf("安装路径应为 %q，实际 %q", want, got)
	}
}

// samePath 要处理「同一路径的不同写法」。
//
// 用户在 Windows 上可能用不同大小写或带 ./ 的写法指向同一文件，
// 判断失误会导致「以为在装新版本，其实是从安装目录往自己身上复制」。
func TestSamePath(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "cfm")

	if !samePath(a, a) {
		t.Error("相同路径应判定为同一位置")
	}
	// 带 ./ 的等价写法
	if !samePath(a, filepath.Join(dir, ".", "cfm")) {
		t.Error("含 ./ 的等价路径应判定为同一位置")
	}
	if samePath(a, filepath.Join(dir, "other")) {
		t.Error("不同路径不应判定为同一位置")
	}

	if isWindows() {
		// Windows 路径大小写不敏感
		if !samePath(a, strings.ToUpper(a)) {
			t.Error("Windows 上大小写不同应视为同一路径")
		}
	}
}

// install / uninstall 不接受任何参数。
func TestInstallRejectsArgs(t *testing.T) {
	for _, cmd := range []string{"install", "uninstall"} {
		t.Run(cmd, func(t *testing.T) {
			testEnv(t)
			code, stdout, stderr := runCLI(t, cmd, "extra")
			if code != 2 {
				t.Fatalf("%s 带参数应返回用法错误码 2，实际 %d", cmd, code)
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

// 测试环境必须拒绝安装：它会写用户目录并改 PATH。
func TestRunInstallRefusesInTestEnvironment(t *testing.T) {
	testEnv(t)
	code, _, stderr := runCLI(t, "install")
	if code == 0 {
		t.Fatal("测试环境中 install 不应成功")
	}
	if !strings.Contains(stderr, "测试环境") {
		t.Errorf("应说明拒绝了安装：%s", stderr)
	}
}

// uninstall 在未安装时应如实说明并以 0 退出，而不是报错。
//
// 用 CF_DATA_DIR 指向临时目录，确保检查的是该目录下的 bin/，
// 不会碰到真实的安装位置。
func TestRunUninstallWhenNotInstalled(t *testing.T) {
	testEnv(t)
	code, stdout, _ := runCLI(t, "uninstall")
	if code != 0 {
		t.Fatalf("未安装时 uninstall 应返回 0，实际 %d", code)
	}
	if !strings.Contains(stdout, "未安装") && !strings.Contains(stdout, "无法删除自身") {
		t.Errorf("应说明未安装：%s", stdout)
	}
}

// copyExecutable 会先写 .tmp 再改名，中断时不留半成品覆盖旧版本。
func TestCopyExecutableLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst")
	if err := os.WriteFile(src, []byte("binary-content"), 0o755); err != nil {
		t.Fatalf("预置源文件失败：%v", err)
	}

	if err := copyExecutable(src, dst); err != nil {
		t.Fatalf("复制失败：%v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("读取目标文件失败：%v", err)
	}
	if string(got) != "binary-content" {
		t.Errorf("内容不符：%q", got)
	}
	// 临时文件必须清理干净，否则目录里会残留垃圾
	if _, err := os.Stat(dst + ".tmp"); !os.IsNotExist(err) {
		t.Error("复制后不应残留 .tmp 文件")
	}
}

// 重复安装（升级场景）应能覆盖已存在的目标文件。
func TestCopyExecutableOverwrites(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst")
	if err := os.WriteFile(src, []byte("new-version"), 0o755); err != nil {
		t.Fatalf("预置源文件失败：%v", err)
	}
	// 预置旧版本，模拟升级
	if err := os.WriteFile(dst, []byte("old-version"), 0o755); err != nil {
		t.Fatalf("预置旧目标失败：%v", err)
	}

	if err := copyExecutable(src, dst); err != nil {
		t.Fatalf("覆盖安装失败：%v", err)
	}
	got, _ := os.ReadFile(dst)
	if string(got) != "new-version" {
		t.Errorf("应覆盖为新内容，实际 %q", got)
	}
}
