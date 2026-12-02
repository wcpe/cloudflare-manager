// 单实例约束：同一份数据目录同时只允许一个服务在跑。
//
// 为什么必须约束：服务持有 SQLite 数据库与后台巡检协程。
// 起两个实例会出现两个问题：
//   - 两个进程同时写同一份快照表，巡检告警会重复推送；
//   - 端口若配成不同值，两个都能监听起来，用户会连到一个「看起来正常」
//     但数据与其他实例互相覆盖的服务，排查时极难定位。
//
// 实现方式：在数据目录放一个锁文件，内容是持有者的 PID 与监听地址。
// 拿锁时先看锁是否还被活着的进程持有，若持有者已死则视为陈旧锁并接管。
//
// 为什么不用操作系统级文件锁（flock/LockFileEx）：那类锁在进程被强杀时
// 依赖内核释放，跨平台行为差异大，且无法携带「谁持有、监听在哪」这些
// 排障必需的信息。这里用「锁文件 + 活性探测」，行为可预期、信息也更全。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"time"
)

// lockFileName 是单实例锁文件名。
const lockFileName = "serve.lock"

// instanceLock 描述锁文件的内容。
//
// 比 PID 多存 Addr：当端口被用户改过时，第二个实例需要知道
// 「已经在跑的那个监听在哪」，才能给出有用的提示。
type instanceLock struct {
	PID       int    `json:"pid"`
	Addr      string `json:"addr"`
	StartedAt string `json:"startedAt"`
}

// lockPath 返回锁文件路径。
func lockPath(dataDir string) string {
	return dataDir + string(os.PathSeparator) + lockFileName
}

// errAlreadyRunning 表示已有实例持有锁。
var errAlreadyRunning = errors.New("已有实例在运行")

// acquireInstanceLock 取得单实例锁，返回释放函数。
//
// 这里用 O_CREATE|O_EXCL 做原子创建：两个进程同时启动时，
// 只有一个能成功创建文件，另一个会拿到 os.IsExist 错误，
// 从而避免「先检查再创建」之间那段竞态窗口。
func acquireInstanceLock(dataDir, addr string) (func(), error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录失败：%w", err)
	}

	path := lockPath(dataDir)

	// 最多尝试两轮：第一轮可能撞到陈旧锁，清理后第二轮应当成功。
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			// 拿到锁：写入持有者信息供后续实例与用户查看
			payload, _ := json.Marshal(instanceLock{
				PID:       os.Getpid(),
				Addr:      addr,
				StartedAt: time.Now().Format(time.RFC3339),
			})
			_, _ = f.Write(append(payload, '\n'))
			_ = f.Close()
			return func() { _ = os.Remove(path) }, nil
		}

		if !os.IsExist(err) {
			return nil, fmt.Errorf("创建锁文件失败：%w", err)
		}

		// 锁已存在：判断是否真有实例在服务
		if holder, alive := lockIsHeldByLiveInstance(dataDir); alive {
			return nil, fmt.Errorf("%w（PID %d，监听 %s）", errAlreadyRunning, holder.PID, holder.Addr)
		}

		// 陈旧锁（进程已退出但没来得及删文件）：清理后重试。
		// 不清理的话服务在崩溃后永远起不来，只能让用户手动删文件。
		_ = os.Remove(path)
	}

	return nil, errors.New("无法取得实例锁，请检查数据目录权限")
}

// readInstanceLock 读取锁文件内容。
func readInstanceLock(dataDir string) (instanceLock, bool) {
	raw, err := os.ReadFile(lockPath(dataDir))
	if err != nil {
		return instanceLock{}, false
	}
	var lock instanceLock
	if err := json.Unmarshal(raw, &lock); err != nil {
		return instanceLock{}, false
	}
	if lock.PID <= 0 {
		return instanceLock{}, false
	}
	return lock, true
}

// lockIsHeldByLiveInstance 判断锁是否被一个「确实在服务」的实例持有。
//
// 单看 PID 不够：进程退出后、句柄全部释放前，系统仍可能查到该 PID
// （Windows 上尤其明显），此时若判定为「仍被持有」，服务就再也起不来。
// 因此要求「进程活着」且「记录的地址确实有服务在响应」两个条件同时成立。
//
// 地址探测用短超时，避免在无服务时拖慢启动。
func lockIsHeldByLiveInstance(dataDir string) (instanceLock, bool) {
	holder, ok := readInstanceLock(dataDir)
	if !ok {
		return instanceLock{}, false
	}
	if !processAlive(holder.PID) {
		return instanceLock{}, false
	}
	// 进程活着，还要确认它真的在提供服务
	if holder.Addr == "" {
		return holder, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), lockProbeTimeout)
	defer cancel()
	if !probeLocal(ctx, holder.Addr) {
		return instanceLock{}, false
	}
	return holder, true
}

// lockProbeTimeout 是锁校验时探测地址的超时。
//
// 比常规定位探测更短：拿锁是启动路径上的一步，
// 不该为了确认「服务在不在」让用户多等好几秒。
const lockProbeTimeout = 600 * time.Millisecond

// describeLockHolder 返回「谁在占用」的可读描述，供错误信息使用。
//
// 已运行实例的地址如果和当前配置不同，说明用户改过端口：
// 这时提示里必须把「已经在跑哪个端口」讲清楚，否则用户会以为
// 自己新配的端口没生效。
func describeLockHolder(dataDir, wantAddr string) string {
	holder, alive := lockIsHeldByLiveInstance(dataDir)
	if !alive {
		return ""
	}
	msg := fmt.Sprintf("PID %d，监听 %s", holder.PID, holder.Addr)
	if holder.Addr != "" && holder.Addr != wantAddr {
		msg += fmt.Sprintf("（与本次要求的 %s 不同，请先 stop 再改端口）", wantAddr)
	}
	return msg
}

// 确保 net 被引用：ProbeHost 相关的地址处理在同一包的 config 里，
// 这里保留导入以便将来加入监听地址探测时使用。
var _ = net.JoinHostPort
