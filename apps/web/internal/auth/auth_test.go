package auth

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func newTestManager(t *testing.T) (*Manager, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "users.json")
	m, pw, err := NewManager(path)
	if err != nil {
		t.Fatalf("初始化失败: %v", err)
	}
	return m, pw
}

func TestHashAndVerify(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("哈希失败: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Errorf("应为 PHC 格式的 argon2id 哈希，实际: %s", hash)
	}
	if err := VerifyPassword(hash, "correct horse battery staple"); err != nil {
		t.Errorf("正确密码应校验通过: %v", err)
	}
	if err := VerifyPassword(hash, "wrong password"); err == nil {
		t.Error("错误密码应校验失败")
	}
}

func TestHashIsSalted(t *testing.T) {
	h1, _ := HashPassword("same")
	h2, _ := HashPassword("same")
	if h1 == h2 {
		t.Error("相同密码每次哈希结果应不同（盐不同）")
	}
}

func TestVerifyMalformedHash(t *testing.T) {
	for _, bad := range []string{"", "plaintext", "$argon2i$v=19$m=1,t=1,p=1$aaa$bbb", "$argon2id$broken"} {
		if err := VerifyPassword(bad, "x"); err == nil {
			t.Errorf("畸形哈希 %q 应返回错误", bad)
		}
	}
}

func TestFirstStartGeneratesPassword(t *testing.T) {
	m, pw := newTestManager(t)
	if pw == "" {
		t.Fatal("首次启动应返回初始密码")
	}
	if len(pw) < 12 {
		t.Errorf("初始密码长度不足: %d", len(pw))
	}
	if m.Username() != "admin" {
		t.Errorf("默认用户名应为 admin，实际 %s", m.Username())
	}

	// 再次加载同一文件时不应再生成新密码
	path := filepath.Join(t.TempDir(), "users.json")
	m1, pw1, err := NewManager(path)
	if err != nil || pw1 == "" {
		t.Fatalf("首次初始化失败: %v", err)
	}
	_ = m1
	m2, pw2, err := NewManager(path)
	if err != nil {
		t.Fatalf("二次加载失败: %v", err)
	}
	if pw2 != "" {
		t.Error("已存在用户文件时不应再生成初始密码")
	}
	if m2.Username() != "admin" {
		t.Error("用户名应保持不变")
	}
}

func TestLoginSuccessAndValidate(t *testing.T) {
	m, pw := newTestManager(t)

	sess, err := m.Login("admin", pw, "1.1.1.1")
	if err != nil {
		t.Fatalf("正确凭据应登录成功: %v", err)
	}
	if sess.Token == "" {
		t.Fatal("会话令牌不应为空")
	}

	got, ok := m.Validate(sess.Token)
	if !ok {
		t.Fatal("刚创建的会话应有效")
	}
	if got.Username != "admin" {
		t.Errorf("会话用户名错误: %s", got.Username)
	}
}

func TestLoginWrongPassword(t *testing.T) {
	m, _ := newTestManager(t)
	_, err := m.Login("admin", "wrong", "1.1.1.1")
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("应返回凭据错误，实际: %v", err)
	}
}

func TestLoginWrongUsername(t *testing.T) {
	m, pw := newTestManager(t)
	_, err := m.Login("someoneelse", pw, "1.1.1.1")
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("用户名错误也应返回同一错误（不泄露用户是否存在），实际: %v", err)
	}
}

func TestLoginLockoutAfterFailures(t *testing.T) {
	m, pw := newTestManager(t)
	const ip = "9.9.9.9"

	// 连续失败 maxFailures 次后应锁定
	for i := 0; i < maxFailures; i++ {
		if _, err := m.Login("admin", "wrong", ip); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("第 %d 次失败应返回凭据错误，实际: %v", i+1, err)
		}
	}

	// 此时即使密码正确也应被拒
	_, err := m.Login("admin", pw, ip)
	if !errors.Is(err, ErrLockedOut) {
		t.Errorf("失败达上限后应返回锁定错误，实际: %v", err)
	}

	// 其他来源不受影响
	if _, err := m.Login("admin", pw, "8.8.8.8"); err != nil {
		t.Errorf("其他 IP 不应被连带锁定: %v", err)
	}
}

func TestSuccessResetsFailureCount(t *testing.T) {
	m, pw := newTestManager(t)
	const ip = "7.7.7.7"

	for i := 0; i < maxFailures-1; i++ {
		_, _ = m.Login("admin", "wrong", ip)
	}
	if _, err := m.Login("admin", pw, ip); err != nil {
		t.Fatalf("未达上限时正确密码应成功: %v", err)
	}
	// 计数已清零，再失败一次不应触发锁定
	_, _ = m.Login("admin", "wrong", ip)
	if _, err := m.Login("admin", pw, ip); err != nil {
		t.Errorf("成功后计数应重置，实际: %v", err)
	}
}

func TestLogoutInvalidatesSession(t *testing.T) {
	m, pw := newTestManager(t)
	sess, _ := m.Login("admin", pw, "1.1.1.1")

	m.Logout(sess.Token)
	if _, ok := m.Validate(sess.Token); ok {
		t.Error("登出后会话应失效")
	}
}

func TestValidateRejectsInvalid(t *testing.T) {
	m, _ := newTestManager(t)
	if _, ok := m.Validate(""); ok {
		t.Error("空令牌不应有效")
	}
	if _, ok := m.Validate("nonexistent-token"); ok {
		t.Error("未知令牌不应有效")
	}
}

func TestCleanupExpired(t *testing.T) {
	m, pw := newTestManager(t)
	sess, _ := m.Login("admin", pw, "1.1.1.1")

	// 手动把会话改为已过期
	m.mu.Lock()
	m.sessions[sess.Token].ExpiresAt = time.Now().Add(-time.Hour)
	m.mu.Unlock()

	removed := m.CleanupExpired()
	if removed != 1 {
		t.Errorf("应清理 1 个过期会话，实际 %d", removed)
	}
	if _, ok := m.Validate(sess.Token); ok {
		t.Error("过期会话不应通过校验")
	}
}

func TestUserFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Windows 不使用 POSIX 权限位，ACL 收紧由 perm_windows.go 处理
		t.Skip("Windows 下不适用 POSIX 权限检查")
	}
	path := filepath.Join(t.TempDir(), "users.json")
	if _, _, err := NewManager(path); err != nil {
		t.Fatalf("初始化失败: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("读取文件信息失败: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("用户文件权限应为 0600，实际 %o", perm)
	}
}

// 验证收紧权限后，Windows 上的文件仍可被当前用户读写。
func TestUserFileWritableAfterRestrict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	m, pw, err := NewManager(path)
	if err != nil {
		t.Fatalf("初始化失败: %v", err)
	}
	// 收紧权限后重新加载，应仍能读取
	m2, _, err := NewManager(path)
	if err != nil {
		t.Fatalf("权限收紧后应仍可读取: %v", err)
	}
	if _, err := m2.Login("admin", pw, "1.1.1.1"); err != nil {
		t.Errorf("应仍可登录: %v", err)
	}
	_ = m
}
