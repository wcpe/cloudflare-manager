//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/config"
)

// isWindows 供跨平台逻辑判断当前平台。
func isWindows() bool { return true }

// installDataDir 返回安装用的基准目录。
//
// 用 %LOCALAPPDATA%\cloudflare-manager（数据目录的**上一级**），
// 而不是数据目录本身：data/ 存放数据库与本机令牌，
// 把可执行文件混进去会让「备份数据目录」时连带拷出二进制，
// 也不便于用户区分「可删的缓存」与「要保留的程序」。
func installDataDir() (string, error) {
	cfg := config.Load()
	if cfg.DataDir == "" {
		return "", fmt.Errorf("无法确定数据目录")
	}
	// cfg.DataDir 形如 ...\cloudflare-manager\data，取上一级
	parent := filepath.Dir(cfg.DataDir)
	// 若用户把 CF_DATA_DIR 指到别处，其父目录可能不适合装程序；
	// 此时退回 LOCALAPPDATA 下的固定位置，保证安装路径稳定可预期。
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		want := filepath.Join(base, "cloudflare-manager")
		if !strings.EqualFold(filepath.Clean(parent), filepath.Clean(want)) {
			return want, nil
		}
	}
	return parent, nil
}

// installStateDir 返回本程序专用的状态目录，用于存放安装归属记录。
//
// Windows 上 installDataDir() 已经是 %LOCALAPPDATA%\cloudflare-manager
// 这样带程序名的专用目录，直接用它即可。
func installStateDir() (string, error) {
	return installDataDir()
}

// ensureInPath 把 dir 加入当前用户的 PATH，返回是否发生了改变。
//
// 只改 HKCU 下的用户 PATH：
//   - 不需要管理员权限
//   - 不影响机器上的其他用户
//
// 注意不能用 setx：它会把超过 1024 字符的 PATH 截断，这在
// 装了很多工具的机器上会直接损坏 PATH。这里通过 .NET 的
// GetEnvironmentVariable/SetEnvironmentVariable 读写 User 作用域，
// 能正确处理长度，也避免了手工拼注册表字符串的转义问题。
//
// 另一个坑：用户 PATH 里经常有 %JAVA_HOME%\bin 这类引用，
// 注册表类型是 REG_EXPAND_SZ。[Environment]::GetEnvironmentVariable
// 返回的是**已展开**的值，若把它整体写回，那些引用就被固化成当时的
// 绝对路径，之后改 JAVA_HOME 再也不生效。所以这里直接读注册表原始
// 内容（DoNotExpandEnvironmentNames），并沿用原有的值类型写回。
func ensureInPath(dir string) (bool, error) {
	if inPath(dir) {
		return false, nil
	}

	// 用 -notlike 再判一次：inPath 判断的是本进程已加载的 PATH，
	// 而用户可能刚在别的窗口改过注册表，以注册表为准更准确。
	// 判重时同时比较原始条目与其展开结果，避免 %LOCALAPPDATA%\...\bin
	// 这种写法被当成「不在 PATH 里」而重复追加。
	script := fmt.Sprintf(`
$dir = %s
$item = Get-Item 'HKCU:\Environment'
$raw = $null
$kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
if ($item.GetValueNames() -contains 'Path') {
  $raw = $item.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
  $kind = $item.GetValueKind('Path')
}
if ($null -eq $raw) { $raw = '' }
$parts = @($raw -split ';' | Where-Object { $_ -ne '' })
foreach ($p in $parts) {
  if ($p -ieq $dir) { Write-Output 'already'; exit 0 }
  if ([Environment]::ExpandEnvironmentVariables($p) -ieq $dir) { Write-Output 'already'; exit 0 }
}
$new = if ($parts.Count -eq 0) { $dir } else { ($parts -join ';') + ';' + $dir }
[Microsoft.Win32.Registry]::SetValue('HKEY_CURRENT_USER\Environment', 'Path', $new, $kind)
%s
Write-Output 'added'
`, psQuote(dir), psBroadcastEnvChange())

	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("%v（%s）", err, strings.TrimSpace(string(out)))
	}
	return strings.Contains(string(out), "added"), nil
}

// removeFromPath 从当前用户的 PATH 移除 dir，返回是否发生了改变。
//
// 与 ensureInPath 同样的理由：读未展开的原始值、按原类型写回，
// 只摘掉目标条目，其它带环境变量引用的条目原样保留。
func removeFromPath(dir string) (bool, error) {
	script := fmt.Sprintf(`
$dir = %s
$item = Get-Item 'HKCU:\Environment'
if (-not ($item.GetValueNames() -contains 'Path')) { Write-Output 'absent'; exit 0 }
$raw = $item.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
$kind = $item.GetValueKind('Path')
if ($null -eq $raw) { Write-Output 'absent'; exit 0 }
$parts = @($raw -split ';' | Where-Object { $_ -ne '' })
$keep = @($parts | Where-Object {
  -not ($_ -ieq $dir) -and
  -not ([Environment]::ExpandEnvironmentVariables($_) -ieq $dir)
})
if ($keep.Count -eq $parts.Count) { Write-Output 'absent'; exit 0 }
$new = $keep -join ';'
[Microsoft.Win32.Registry]::SetValue('HKEY_CURRENT_USER\Environment', 'Path', $new, $kind)
%s
Write-Output 'removed'
`, psQuote(dir), psBroadcastEnvChange())

	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("%v（%s）", err, strings.TrimSpace(string(out)))
	}
	return strings.Contains(string(out), "removed"), nil
}

// psBroadcastEnvChange 返回一段 PowerShell：广播 WM_SETTINGCHANGE。
//
// 写完注册表并不会让已运行的程序（包括资源管理器）重新读取环境变量，
// 结果就是「明明改了 PATH，新开的终端里还是找不到命令」。
// 广播这条消息让系统通知各窗口环境变了，新启动的进程才能拿到新值。
//
// 广播失败不影响 PATH 本身已经写好，因此只静默忽略：
// 用户重开终端（甚至重新登录）后依然能用。
func psBroadcastEnvChange() string {
	return `
try {
  Add-Type -Namespace CfmInstall -Name Native -MemberDefinition @'
[DllImport("user32.dll", SetLastError = true, CharSet = CharSet.Auto)]
public static extern IntPtr SendMessageTimeout(IntPtr hWnd, uint Msg, UIntPtr wParam, string lParam, uint fuFlags, uint uTimeout, out UIntPtr lpdwResult);
'@
  $result = [UIntPtr]::Zero
  [void][CfmInstall.Native]::SendMessageTimeout([IntPtr]0xffff, 0x001A, [UIntPtr]::Zero, 'Environment', 2, 5000, [ref]$result)
} catch {
  # 广播失败忽略：PATH 已写入，重开终端即可生效
}`
}

// inPath 判断目录是否已在当前进程的 PATH 中。
//
// 只用于「是否需要改动」的快速判断：进程启动时的 PATH 可能与注册表
// 不同步，因此真正写入前仍以注册表内容为准（见 ensureInPath）。
func inPath(dir string) bool {
	want := filepath.Clean(dir)
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		if entry == "" {
			continue
		}
		if strings.EqualFold(filepath.Clean(entry), want) {
			return true
		}
	}
	return false
}

// psQuote 把字符串包成 PowerShell 单引号字面量。
//
// 单引号内是字面量，唯一的转义是把 ' 写成 '' ；
// 这比双引号安全——双引号里 $ 与反引号会被解释。
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
