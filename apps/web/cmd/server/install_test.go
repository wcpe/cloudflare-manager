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

// uninstall 在测试环境必须拒绝执行。
//
// 这条不是形式主义：Windows 上安装目录由 LOCALAPPDATA 推导，与测试用的
// CF_DATA_DIR 无关。若放行，测试会去操作开发机上**真实安装**的 cfm，
// 在装过本程序的机器上直接把它删掉——属于测试产生持久副作用。
func TestRunUninstallRefusesInTestEnvironment(t *testing.T) {
	testEnv(t)
	code, stdout, stderr := runCLI(t, "uninstall")
	if code == 0 {
		t.Fatal("测试环境中 uninstall 不应成功")
	}
	if !strings.Contains(stderr, "测试环境") {
		t.Errorf("应说明拒绝了卸载：%s", stderr)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Errorf("拒绝时不应往 stdout 写成功信息：%q", stdout)
	}
}

// install / uninstall 的 --force 之外不接受其它参数。
func TestUninstallRejectsUnknownArgs(t *testing.T) {
	testEnv(t)
	code, _, stderr := runCLI(t, "uninstall", "--nope")
	if code != 2 {
		t.Fatalf("未知参数应返回用法错误码 2，实际 %d", code)
	}
	if !strings.Contains(stderr, "用法") {
		t.Errorf("stderr 应给出用法：%s", stderr)
	}
}

// 归属记录：没有记录时必须判定为「不是我们装的」。
//
// 这是防止覆盖/删除其它工具同名文件的核心判据，缺失记录只能保守处理。
func TestOwnedByUsWithoutRecord(t *testing.T) {
	stateDir := t.TempDir()
	target := installTargetPath(stateDir)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("创建目录失败：%v", err)
	}
	if err := os.WriteFile(target, []byte("someone-else"), 0o755); err != nil {
		t.Fatalf("预置目标失败：%v", err)
	}

	owned, why := ownedByUs(stateDir, target)
	if owned {
		t.Error("没有安装记录时不应认定归属")
	}
	if why == "" {
		t.Error("应给出无法确认归属的原因")
	}
}

// 归属记录：记录与文件摘要一致才算我们装的。
func TestOwnedByUsMatchesDigest(t *testing.T) {
	stateDir := t.TempDir()
	target := installTargetPath(stateDir)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("创建目录失败：%v", err)
	}
	if err := os.WriteFile(target, []byte("our-binary"), 0o755); err != nil {
		t.Fatalf("预置目标失败：%v", err)
	}
	if err := rememberInstall(stateDir, target); err != nil {
		t.Fatalf("写入安装记录失败：%v", err)
	}

	if owned, why := ownedByUs(stateDir, target); !owned {
		t.Errorf("刚登记归属的文件应被认定为我们装的：%s", why)
	}

	// 文件被别的程序替换后，摘要对不上，归属判定必须转为否
	if err := os.WriteFile(target, []byte("replaced-by-other"), 0o755); err != nil {
		t.Fatalf("改写目标失败：%v", err)
	}
	if owned, _ := ownedByUs(stateDir, target); owned {
		t.Error("文件被替换后不应继续认定归属")
	}
}

// 归属记录损坏时不能误判为「属于我们」。
func TestOwnedByUsIgnoresBrokenRecord(t *testing.T) {
	stateDir := t.TempDir()
	target := installTargetPath(stateDir)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("创建目录失败：%v", err)
	}
	if err := os.WriteFile(target, []byte("whatever"), 0o755); err != nil {
		t.Fatalf("预置目标失败：%v", err)
	}
	if err := os.WriteFile(installRecordPath(stateDir), []byte("{ not json"), 0o644); err != nil {
		t.Fatalf("写入损坏记录失败：%v", err)
	}

	if owned, _ := ownedByUs(stateDir, target); owned {
		t.Error("记录损坏时不应认定归属")
	}
}

// 软链接一律不认为是我们装的。
//
// 本程序只安装普通文件，从不创建软链接。若目标位置是一个别人放的软链接
// （尤其是失效链接），Stat 会说「不存在」，很容易被误判成可以放心覆盖，
// 结果把别人的链接顶掉。因此归属判定必须先看 Lstat 拿到的文件类型。
func TestOwnedByUsRejectsSymlink(t *testing.T) {
	stateDir := t.TempDir()
	target := installTargetPath(stateDir)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("创建目录失败：%v", err)
	}

	// 指向一个并不存在的路径：模拟常见的失效软链接
	if err := os.Symlink(filepath.Join(stateDir, "no-such-file"), target); err != nil {
		t.Skipf("当前环境不支持创建软链接：%v", err)
	}

	// 即便补上一份「看起来合法」的记录，也不应把软链接认成自己的
	if err := writeInstallRecord(stateDir, installRecord{
		Path:    target,
		SHA256:  "whatever",
		Version: "0.0.0",
	}); err != nil {
		t.Fatalf("写入记录失败：%v", err)
	}

	owned, why := ownedByUs(stateDir, target)
	if owned {
		t.Error("软链接不应被认定为本程序安装的文件")
	}
	if !strings.Contains(why, "软链接") {
		t.Errorf("应说明目标是软链接，实际原因：%s", why)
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
