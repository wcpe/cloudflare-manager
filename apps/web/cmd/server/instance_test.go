package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

// 单实例锁的测试。
//
// 只用 httptest 桩与临时目录，不创建任何子进程、不占固定端口。

// startFakeService 起一个只应答 GET /mcp 的桩服务，返回其 host:port。
//
// 锁的有效性要求「进程活着且地址确实有服务响应」，因此测试需要一个
// 真的在监听的地址；用 httptest 即可，无需拉起真实 serve。
func startFakeService(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"` + mcpServerName + `"}`))
	}))
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("解析桩地址失败：%v", err)
	}
	return u.Host
}

// 拿到锁后，第二个持有者必须被拒绝。
func TestInstanceLockExcludesSecondHolder(t *testing.T) {
	dir := t.TempDir()
	addr := startFakeService(t)

	release, err := acquireInstanceLock(dir, addr)
	if err != nil {
		t.Fatalf("首次取锁应成功：%v", err)
	}
	defer release()

	// 第二次取锁：锁文件已存在，且记录的地址确实有服务在响应
	if _, err := acquireInstanceLock(dir, addr); err == nil {
		t.Fatal("第二个实例不应取得锁")
	}
}

// 释放后应能重新取得锁，否则服务只能起一次。
func TestInstanceLockReleased(t *testing.T) {
	dir := t.TempDir()
	addr := startFakeService(t)

	release, err := acquireInstanceLock(dir, addr)
	if err != nil {
		t.Fatalf("首次取锁应成功：%v", err)
	}
	release()

	release2, err := acquireInstanceLock(dir, addr)
	if err != nil {
		t.Fatalf("释放后应能重新取锁：%v", err)
	}
	release2()
}

// 持有者已死时，陈旧锁必须能被接管。
//
// 否则服务崩溃一次后就再也起不来，用户只能手动删文件。
func TestInstanceLockTakesOverStale(t *testing.T) {
	dir := t.TempDir()

	// 伪造一个几乎不可能存在的 PID
	stale := []byte(`{"pid":999999,"addr":"127.0.0.1:59998","startedAt":"2020-01-01T00:00:00Z"}`)
	if err := os.WriteFile(lockPath(dir), stale, 0o600); err != nil {
		t.Fatalf("写入陈旧锁失败：%v", err)
	}

	release, err := acquireInstanceLock(dir, "127.0.0.1:8787")
	if err != nil {
		t.Fatalf("陈旧锁应被接管：%v", err)
	}
	release()
}

// 锁文件内容损坏时也应能接管：无法解析就当作没有有效持有者。
func TestInstanceLockHandlesCorruptFile(t *testing.T) {
	dir := t.TempDir()

	if err := os.WriteFile(lockPath(dir), []byte("garbage"), 0o600); err != nil {
		t.Fatalf("写入损坏锁失败：%v", err)
	}

	release, err := acquireInstanceLock(dir, "127.0.0.1:8787")
	if err != nil {
		t.Fatalf("损坏的锁文件应被接管：%v", err)
	}
	release()
}

// 持有者信息必须被写进锁文件，供第二个实例给出可读提示。
func TestInstanceLockRecordsHolder(t *testing.T) {
	dir := t.TempDir()
	addr := startFakeService(t)

	release, err := acquireInstanceLock(dir, addr)
	if err != nil {
		t.Fatalf("取锁失败：%v", err)
	}
	defer release()

	holder, ok := readInstanceLock(dir)
	if !ok {
		t.Fatal("应能读回锁内容")
	}
	if holder.PID != os.Getpid() {
		t.Errorf("PID 应为当前进程 %d，实际 %d", os.Getpid(), holder.PID)
	}
	if holder.Addr != addr {
		t.Errorf("Addr 记录不符：%q", holder.Addr)
	}
	if holder.StartedAt == "" {
		t.Error("应记录启动时间")
	}
}

// 地址与在跑实例不同时，提示里要讲清楚，否则用户会以为新地址没生效。
func TestDescribeLockHolderMentionsAddrMismatch(t *testing.T) {
	dir := t.TempDir()
	addr := startFakeService(t)

	release, err := acquireInstanceLock(dir, addr)
	if err != nil {
		t.Fatalf("取锁失败：%v", err)
	}
	defer release()

	desc := describeLockHolder(dir, "127.0.0.1:59999")
	if desc == "" {
		t.Fatal("应返回持有者描述")
	}
	if !strings.Contains(desc, addr) || !strings.Contains(desc, "59999") {
		t.Errorf("应同时提到实际地址与期望地址：%q", desc)
	}
}

// 陈旧锁（进程已死或地址无人应答）不应被描述为「正在占用」。
func TestDescribeLockHolderEmptyWhenStale(t *testing.T) {
	dir := t.TempDir()

	stale := []byte(`{"pid":999999,"addr":"127.0.0.1:59998","startedAt":"2020-01-01T00:00:00Z"}`)
	if err := os.WriteFile(lockPath(dir), stale, 0o600); err != nil {
		t.Fatalf("写入陈旧锁失败：%v", err)
	}

	if desc := describeLockHolder(dir, "127.0.0.1:8787"); desc != "" {
		t.Errorf("陈旧锁不应报告占用：%q", desc)
	}
}
