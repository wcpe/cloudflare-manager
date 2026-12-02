// 后台服务管理：start / stop / status 三个子命令。
//
// 解决的问题：直接跑 `serve` 会占住当前终端，关掉终端服务就没了。
// 这里提供三个显式命令，让服务在后台常驻，并由用户自行控制生命周期。
//
// 安全铁律（务必遵守，出过事故）：
//   - 只有用户显式执行 `start` 才会创建进程。任何自动、隐式、隐式兜底的
//     进程拉起都是禁止的——曾经在 CLI 查询路径上做过「探测失败就拉起自身」，
//     结果在测试宿主里 os.Executable() 指向测试二进制，而测试进程会忽略
//     未知参数继续跑全部用例，于是无限自我复制、每次弹一个控制台窗口。
//   - 因此 startDaemon 里有一道 isTestBinary 硬检查：只要当前可执行文件像是
//     测试二进制，直接拒绝，绝不启动任何东西。这道检查不是可选的防御，
//     它是防止上述事故复发的唯一保证。
//   - 测试不得调用 startDaemon 的真实实现（见 daemon_test.go 的说明）。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/config"
)

// pidFileName 是后台服务的 PID 文件，落在数据目录下。
const pidFileName = "serve.pid"

// daemonState 是 PID 文件的内容。
//
// 不只存 PID：还要能看出「这是谁、什么时候起的、监听在哪」。
// 只存一个数字时，排查「PID 被系统复用给了别的程序」会非常困难。
type daemonState struct {
	PID       int    `json:"pid"`
	StartedAt string `json:"startedAt"`
	Addr      string `json:"addr"`
	Exe       string `json:"exe"`
}

// pidFilePath 返回 PID 文件路径。
func pidFilePath(dataDir string) string {
	return filepath.Join(dataDir, pidFileName)
}

// serveLogPath 返回后台服务的日志路径。
//
// 后台进程的 stdout/stderr 必须落到文件：不接的话日志会丢失，
// 而这里正是排查「为什么没起来 / 为什么挂了」的唯一线索。
func serveLogPath(dataDir string) string {
	return filepath.Join(dataDir, "serve.log")
}

// isTestBinary 判断当前可执行文件是否为 Go 测试二进制。
//
// 这是防止递归自我复制的关键闸门。Go 测试进程的特性让它特别危险：
//   - os.Executable() 返回的是 xxx.test / xxx.test.exe；
//   - 测试二进制忽略未知的位置参数，会照常跑完全部用例。
//
// 两者叠加，任何「启动自身」的代码在测试里都会变成无限自我繁殖。
// 因此只要有这个迹象就一律拒绝，宁可让功能在某些非常规环境下不可用，
// 也不能冒这个风险。
func isTestBinary(exe string) bool {
	lower := strings.ToLower(exe)
	base := strings.ToLower(filepath.Base(exe))
	if strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe") {
		return true
	}
	// go test 把二进制放在临时构建目录里，路径含 go-build
	if strings.Contains(lower, "go-build") {
		return true
	}
	return false
}

// runStart 实现 `cfm start`：在后台启动服务。
//
// 与其他子命令一样返回退出码而不是直接退出，便于测试分发逻辑。
func runStart(args []string, stdout, stderr io.Writer) int {
	opts, err := parseServiceOptions(args)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n用法：cloudflare-manager start %s\n", err, serviceOptsUsage)
		return 2
	}
	cfg := applyServiceOptions(config.Load(), opts)

	// 已在运行就不重复启动：重复启动会因端口占用而失败，
	// 但错误信息远不如直接说「已经在跑」清楚。
	if probeLocal(context.Background(), cfg.LocalAddr) {
		fmt.Fprintf(stdout, "服务已在运行：http://%s\n", cfg.Addr)
		return 0
	}

	// 端口不通但锁被活着的实例持有 → 已有实例跑在别的端口/网卡上。
	//
	// 必须在起进程之前拦下来：否则会白起一个注定失败的子进程，
	// 而它的失败信息只能笼统地说「启动后立即退出」。
	if holder, alive := lockIsHeldByLiveInstance(cfg.DataDir); alive {
		fmt.Fprintf(stderr, "已有实例在运行：PID %d，监听 %s\n", holder.PID, holder.Addr)
		if holder.Addr != cfg.Addr {
			fmt.Fprintf(stderr, "本次要求的是 %s。同一份数据目录只允许一个实例，\n", cfg.Addr)
			fmt.Fprintf(stderr, "如需改端口请先执行：cloudflare-manager stop\n")
		}
		return 1
	}

	if err := startDaemon(cfg, stderr); err != nil {
		fmt.Fprintf(stderr, "启动失败：%v\n日志：%s\n", err, serveLogPath(cfg.DataDir))
		return 1
	}

	// 启动成功后再探测一次，把地址打给用户——省一次手动确认
	fmt.Fprintf(stdout, "服务已在后台启动：http://%s\n", displayAddr(cfg))
	fmt.Fprintf(stdout, "日志：%s\n", serveLogPath(cfg.DataDir))
	fmt.Fprintf(stdout, "停止：cloudflare-manager stop\n")
	return 0
}

// displayAddr 返回适合展示给用户的访问地址。
//
// 绑 0.0.0.0 时不能显示 http://0.0.0.0:8787 —— 那个地址浏览器连不上。
// 这种情况提示用回环地址访问，并说明它还同时接受来自其他网卡的连接。
func displayAddr(cfg config.Config) string {
	if config.IsLoopbackBind(cfg.BindHost) {
		return cfg.Addr
	}
	return cfg.LocalAddr + "（同时监听 " + cfg.BindHost + "，局域网可访问）"
}

// startDaemon 拉起一个后台 serve 进程并等待它就绪。
//
// 唯一允许创建进程的地方，且只由 runStart（用户显式执行 start）调用。
func startDaemon(cfg config.Config, stderr io.Writer) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("无法定位自身可执行文件：%w", err)
	}

	// 硬闸门：测试环境绝不启动进程（详见 isTestBinary 的说明）。
	if isTestBinary(exe) {
		return errors.New("当前运行在测试环境中，拒绝启动后台进程")
	}

	if mkErr := os.MkdirAll(cfg.DataDir, 0o700); mkErr != nil {
		return fmt.Errorf("创建数据目录失败：%w", mkErr)
	}

	logPath := serveLogPath(cfg.DataDir)
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("打开日志文件失败：%w", err)
	}

	cmd := exec.Command(exe, "serve")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	// 把本次解析出的监听地址传给子进程。
	//
	// 必须显式传：子进程会重新 Load 配置，若不传它就只看到环境变量里的值，
	// 用户在命令行上写的 --port / --bind 会丢失——表现为「明明指定了端口，
	// 起来的还是 8787」。
	cmd.Env = append(os.Environ(),
		"CF_WEB_ADDR="+cfg.Addr,
		"CF_PORT="+strconv.Itoa(cfg.Port),
		"CF_BIND="+cfg.BindHost,
	)
	// 脱离当前终端会话，父进程退出后继续存活。
	detachProcess(cmd)

	if err := cmd.Start(); err != nil {
		// 子进程没起来就不会写日志，父进程必须自己关掉句柄，
		// 否则 Windows 上文件会被锁住，用户删不掉也改不了。
		_ = logFile.Close()
		return fmt.Errorf("启动进程失败：%w", err)
	}
	// 子进程已继承句柄，父进程立刻关掉自己这份，避免句柄泄漏。
	_ = logFile.Close()

	waitDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waitDone)
	}()

	// 轮询等待就绪：serve 要打开数据库、初始化认证，不能立刻假定成功。
	deadline := time.Now().Add(startWait)
	for time.Now().Before(deadline) {
		select {
		case <-waitDone:
			// 子进程自己先退了。最常见的原因是已有实例持锁或端口被占，
			// 直接读锁文件把真实原因说清楚——只报「启动后立即退出」
			// 会让用户去查端口，而实际问题可能是另一个端口上的实例。
			if desc := describeLockHolder(cfg.DataDir, cfg.Addr); desc != "" {
				return fmt.Errorf("%w：%s", errAlreadyRunning, desc)
			}
			return errors.New("服务启动后立即退出（端口被占用或数据库不可用），详见日志")
		default:
		}
		if probeLocal(context.Background(), cfg.LocalAddr) {
			// PID 文件写失败不影响服务本身，但必须提示：
			// 没有它 `stop` 就找不到这个实例，用户只能手动结束进程。
			if err := writePIDFile(cfg, cmd.Process.Pid, exe); err != nil {
				fmt.Fprintf(stderr, "警告：写入 PID 文件失败（%v），stop 将无法停止该实例\n", err)
			}
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}

	// 超时：把半启动的进程收掉，不留一个「占着端口但不可用」的僵尸。
	// 用 killProcessTree 连子进程一起清理，否则残留的子进程会继续占端口。
	_ = killProcessTree(cmd.Process.Pid)
	return fmt.Errorf("等待服务就绪超时（%s）", startWait)
}

// startWait 是等待后台服务就绪的上限。
const startWait = 15 * time.Second

// writePIDFile 写入 PID 文件，供 stop / status 使用。
func writePIDFile(cfg config.Config, pid int, exe string) error {
	state := daemonState{
		PID:       pid,
		StartedAt: time.Now().Format(time.RFC3339),
		Addr:      cfg.LocalAddr,
		Exe:       exe,
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return os.WriteFile(pidFilePath(cfg.DataDir), append(raw, '\n'), 0o600)
}

// readPIDFile 读取 PID 文件。文件不存在或内容损坏时返回 ok=false。
func readPIDFile(dataDir string) (daemonState, bool) {
	raw, err := os.ReadFile(pidFilePath(dataDir))
	if err != nil {
		return daemonState{}, false
	}
	var state daemonState
	if err := json.Unmarshal(raw, &state); err != nil {
		return daemonState{}, false
	}
	if state.PID <= 0 {
		return daemonState{}, false
	}
	return state, true
}

// runStop 实现 `cfm stop`：停止后台服务。
//
// 定位进程靠 PID 文件，但**先探测端口**再动手：
// 若服务根本没在跑，PID 文件就是陈旧的，此时只清理文件、不杀任何进程，
// 避免 PID 已被系统复用给别的程序时误杀。
func runStop(args []string, stdout, stderr io.Writer) int {
	opts, err := parseServiceOptions(args)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n用法：cloudflare-manager stop %s\n", err, serviceOptsUsage)
		return 2
	}
	cfg := applyServiceOptions(config.Load(), opts)

	running := probeLocal(context.Background(), cfg.LocalAddr)
	state, hasPID := readPIDFile(cfg.DataDir)

	if !running {
		// 没在运行：清掉可能残留的 PID 文件与锁，然后如实汇报。
		// 锁指向的进程也可能还活着（例如它绑的是另一个地址）——
		// 那种情况交给下面的锁检查处理，不能在这里盲目删除。
		if holder, alive := lockIsHeldByLiveInstance(cfg.DataDir); alive {
			fmt.Fprintf(stderr, "检测到另一个实例仍在运行：PID %d，监听 %s\n", holder.PID, holder.Addr)
			fmt.Fprintf(stderr, "请按它实际监听的地址停止，例如：cloudflare-manager stop --port %s\n",
				portOf(holder.Addr))
			return 1
		}
		_ = os.Remove(pidFilePath(cfg.DataDir))
		_ = os.Remove(lockPath(cfg.DataDir))
		fmt.Fprintln(stdout, "服务未在运行。")
		return 0
	}

	if !hasPID {
		// 服务在跑但找不到 PID 文件（可能是手工 `serve` 起的）。
		// 不猜测、不暴力按端口杀进程——那可能杀掉别的程序。
		fmt.Fprintf(stderr, "检测到服务在 %s 运行，但没有 PID 文件，无法安全停止。\n", cfg.LocalAddr)
		fmt.Fprintf(stderr, "如果是手工启动的实例，请回到那个终端按 Ctrl+C 结束。\n")
		return 1
	}

	// 用 killProcessTree 而不是 proc.Kill()：后者只杀直接子进程，
	// 漏掉的子进程会继续占着端口，导致紧接着的 start 失败。
	if killErr := killProcessTree(state.PID); killErr != nil {
		// 进程可能已经自行退出（PID 文件还没更新），这不算法失败。
		if !processAlive(state.PID) {
			_ = os.Remove(pidFilePath(cfg.DataDir))
			_ = os.Remove(lockPath(cfg.DataDir))
			fmt.Fprintf(stdout, "服务已停止（PID %d 早已退出，已清理记录）。\n", state.PID)
			return 0
		}
		fmt.Fprintf(stderr, "结束进程 %d 失败：%v\n", state.PID, killErr)
		return 1
	}

	// 等端口真正释放：Kill 返回只代表信号已发出，
	// 立刻宣告成功会让用户紧接着执行 start 时撞上端口占用。
	//
	// 判据只用端口探测，不看 processAlive：Windows 上进程退出后
	// 在句柄全部关闭前仍可能被查到（僵尸态），拿它判断会误报「仍在运行」，
	// 而用户真正关心的是「端口能不能重新用」。
	deadline := time.Now().Add(stopWait)
	for time.Now().Before(deadline) {
		if !probeLocal(context.Background(), cfg.LocalAddr) {
			_ = os.Remove(pidFilePath(cfg.DataDir))
			// 锁文件由服务进程退出时自行删除；进程被强杀时不会执行 defer，
			// 这里顺手清掉，否则下一次 start 会误判「已有实例在运行」。
			_ = os.Remove(lockPath(cfg.DataDir))
			fmt.Fprintf(stdout, "服务已停止（PID %d）。\n", state.PID)
			return 0
		}
		time.Sleep(100 * time.Millisecond)
	}

	fmt.Fprintf(stderr, "已向进程 %d 发出终止信号，但端口仍在监听。\n", state.PID)

	// 兜底回收：端口被本程序的其他残留实例占着时清掉它们。
	//
	// 按「进程名必须匹配自身可执行文件名」过滤，绝不按端口盲杀——
	// 端口可能被完全无关的程序占用，盲杀等于误伤用户的其他服务。
	if reaped := reapPortListeners(cfg.Port, selfExeBaseName()); len(reaped) > 0 {
		fmt.Fprintf(stderr, "已回收占用端口 %d 的本程序残留进程：%v\n", cfg.Port, reaped)
		_ = os.Remove(pidFilePath(cfg.DataDir))
		_ = os.Remove(lockPath(cfg.DataDir))
		return 0
	}
	return 1
}

// stopWait 是等待端口释放的上限。
const stopWait = 10 * time.Second

// portOf 从 host:port 里取出端口部分，取不到时原样返回。
//
// 用于把「另一个实例监听的地址」翻译成一条可直接复制执行的 stop 命令。
func portOf(addr string) string {
	if _, port, err := net.SplitHostPort(addr); err == nil {
		return port
	}
	return addr
}

// runStatus 实现 `cfm status`：查看后台服务状态。
func runStatus(args []string, stdout, stderr io.Writer) int {
	opts, err := parseServiceOptions(args)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n用法：cloudflare-manager status %s\n", err, serviceOptsUsage)
		return 2
	}
	cfg := applyServiceOptions(config.Load(), opts)

	if probeLocal(context.Background(), cfg.LocalAddr) {
		fmt.Fprintf(stdout, "运行中\n")
		fmt.Fprintf(stdout, "  监听：%s\n", cfg.Addr)
		// 非回环绑定时额外说明可访问范围：用户最关心的就是
		// 「局域网里能不能连上」，只给一个 0.0.0.0 等于没说。
		if !config.IsLoopbackBind(cfg.BindHost) {
			fmt.Fprintf(stdout, "  访问：本机 http://%s；其它设备 http://<本机IP>:%d\n",
				cfg.LocalAddr, cfg.Port)
		} else {
			fmt.Fprintf(stdout, "  访问：仅本机 http://%s\n", cfg.LocalAddr)
		}
		if state, ok := readPIDFile(cfg.DataDir); ok {
			fmt.Fprintf(stdout, "  PID：%d\n", state.PID)
			if state.StartedAt != "" {
				fmt.Fprintf(stdout, "  启动于：%s\n", state.StartedAt)
			}
		} else {
			// 能跑但无 PID 文件：多半是手工 `serve` 起的
			fmt.Fprintf(stdout, "  PID：未知（未通过 start 启动）\n")
		}
		fmt.Fprintf(stdout, "  日志：%s\n", serveLogPath(cfg.DataDir))
		return 0
	}

	fmt.Fprintln(stdout, "未运行")
	// 有 PID 文件但服务不在跑 → 陈旧记录，顺手清掉免得下次 status 误导
	if _, ok := readPIDFile(cfg.DataDir); ok {
		_ = os.Remove(pidFilePath(cfg.DataDir))
		fmt.Fprintln(stdout, "  （已清理陈旧的 PID 记录）")
	}
	return 0
}
