// Package auth 提供单用户登录、会话管理与失败限流。
// 服务部署到公网后，这一层是唯一的访问屏障，因此全部失败路径都显式拒绝。
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

// Argon2id 参数。取值参考 OWASP 推荐，在交互式登录延迟与抗暴力破解之间取平衡。
const (
	argonTime    = 3
	argonMemory  = 64 * 1024 // 64 MiB
	argonThreads = 2
	argonKeyLen  = 32
	argonSaltLen = 16
)

// 登录失败限流参数。
const (
	maxFailures     = 5
	lockoutDuration = 15 * time.Minute
	failureWindow   = 15 * time.Minute
)

// ErrInvalidCredentials 表示用户名或密码错误。
// 对外只返回这一种错误，避免泄露「用户是否存在」。
var ErrInvalidCredentials = errors.New("用户名或密码错误")

// ErrLockedOut 表示该来源因失败次数过多被临时锁定。
var ErrLockedOut = errors.New("登录失败次数过多，请稍后再试")

// User 是唯一的管理员账号。
type User struct {
	Username     string `json:"username"`
	PasswordHash string `json:"passwordHash"`
	SessionDays  int    `json:"sessionDays"`
}

// Session 是一个已登录会话。
type Session struct {
	Token     string
	Username  string
	ExpiresAt time.Time
}

// Manager 管理用户、会话与失败计数。可安全并发使用。
type Manager struct {
	path string

	mu       sync.Mutex
	user     *User
	sessions map[string]*Session
	failures map[string]*failureRecord
}

// failureRecord 记录某个来源 IP 的连续失败情况。
type failureRecord struct {
	Count       int
	FirstAt     time.Time
	LockedUntil time.Time
}

// NewManager 加载或初始化用户文件。
// 首次启动时生成随机密码，通过返回的 initialPassword 交给调用方打印一次。
func NewManager(path string) (*Manager, string, error) {
	m := &Manager{
		path:     path,
		sessions: make(map[string]*Session),
		failures: make(map[string]*failureRecord),
	}

	user, err := loadUser(path)
	if err == nil {
		m.user = user
		return m, "", nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, "", err
	}

	// 首次启动：生成随机密码，绝不使用 admin/admin 这类可被扫描的默认值
	pw, err := randomPassword()
	if err != nil {
		return nil, "", fmt.Errorf("生成初始密码失败：%w", err)
	}
	hash, err := HashPassword(pw)
	if err != nil {
		return nil, "", err
	}
	user = &User{Username: "admin", PasswordHash: hash, SessionDays: 7}
	if err := saveUser(path, user); err != nil {
		return nil, "", err
	}
	m.user = user
	return m, pw, nil
}

// Username 返回当前管理员用户名。
func (m *Manager) Username() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.user.Username
}

// SessionDays 返回会话有效期天数。
func (m *Manager) SessionDays() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.user.SessionDays <= 0 {
		return 7
	}
	return m.user.SessionDays
}

// Login 校验凭据并创建会话。
// source 用于失败计数，通常是客户端 IP。
func (m *Manager) Login(username, password, source string) (*Session, error) {
	if m.isLocked(source) {
		return nil, ErrLockedOut
	}

	m.mu.Lock()
	user := m.user
	m.mu.Unlock()

	// 用户名与密码都要校验，且都用常量时间比较，避免时序侧信道
	userOK := subtle.ConstantTimeCompare([]byte(username), []byte(user.Username)) == 1
	passOK := VerifyPassword(user.PasswordHash, password) == nil

	if !userOK || !passOK {
		m.recordFailure(source)
		return nil, ErrInvalidCredentials
	}

	m.clearFailures(source)
	return m.createSession(user)
}

// Logout 使指定会话立即失效。
func (m *Manager) Logout(token string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, token)
}

// Validate 校验会话有效性，并在接近过期时自动续期（滑动过期）。
func (m *Manager) Validate(token string) (*Session, bool) {
	if token == "" {
		return nil, false
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	sess, ok := m.sessions[token]
	if !ok {
		return nil, false
	}
	if time.Now().After(sess.ExpiresAt) {
		delete(m.sessions, token)
		return nil, false
	}

	// 剩余时间不足一半时延长，避免频繁写入
	lifetime := time.Duration(m.sessionDaysLocked()) * 24 * time.Hour
	if time.Until(sess.ExpiresAt) < lifetime/2 {
		sess.ExpiresAt = time.Now().Add(lifetime)
	}
	return sess, true
}

func (m *Manager) sessionDaysLocked() int {
	if m.user.SessionDays <= 0 {
		return 7
	}
	return m.user.SessionDays
}

func (m *Manager) createSession(user *User) (*Session, error) {
	token, err := randomToken()
	if err != nil {
		return nil, fmt.Errorf("生成会话令牌失败：%w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	lifetime := time.Duration(m.sessionDaysLocked()) * 24 * time.Hour
	sess := &Session{
		Token:     token,
		Username:  user.Username,
		ExpiresAt: time.Now().Add(lifetime),
	}
	m.sessions[token] = sess
	return sess, nil
}

func (m *Manager) isLocked(source string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	rec, ok := m.failures[source]
	if !ok {
		return false
	}
	if time.Now().After(rec.LockedUntil) && !rec.LockedUntil.IsZero() {
		// 锁定已过期，重置记录
		delete(m.failures, source)
		return false
	}
	return rec.Count >= maxFailures
}

func (m *Manager) recordFailure(source string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now()
	rec, ok := m.failures[source]

	// 超出统计窗口则重新计数
	if !ok || now.Sub(rec.FirstAt) > failureWindow {
		m.failures[source] = &failureRecord{Count: 1, FirstAt: now}
		return
	}

	rec.Count++
	if rec.Count >= maxFailures {
		rec.LockedUntil = now.Add(lockoutDuration)
	}
}

func (m *Manager) clearFailures(source string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.failures, source)
}

// CleanupExpired 清理过期会话，由后台定期调用，避免内存无限增长。
func (m *Manager) CleanupExpired() int {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now()
	removed := 0
	for token, sess := range m.sessions {
		if now.After(sess.ExpiresAt) {
			delete(m.sessions, token)
			removed++
		}
	}
	// 顺带清理已过期的失败记录
	for source, rec := range m.failures {
		if now.Sub(rec.FirstAt) > failureWindow && (rec.LockedUntil.IsZero() || now.After(rec.LockedUntil)) {
			delete(m.failures, source)
		}
	}
	return removed
}

// HashPassword 用 Argon2id 生成密码哈希，格式为 PHC 字符串。
func HashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("生成盐失败：%w", err)
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	// PHC 格式，便于日后调整参数而不破坏兼容性
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

// VerifyPassword 校验密码是否与 PHC 格式的哈希匹配。
func VerifyPassword(phcHash, password string) error {
	parts := strings.Split(phcHash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return errors.New("哈希格式不正确")
	}

	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil {
		return fmt.Errorf("解析版本失败：%w", err)
	}

	var memory uint32
	var iter uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iter, &threads); err != nil {
		return fmt.Errorf("解析参数失败：%w", err)
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return fmt.Errorf("解析盐失败：%w", err)
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return fmt.Errorf("解析哈希失败：%w", err)
	}

	got := argon2.IDKey([]byte(password), salt, iter, memory, threads, uint32(len(want)))
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return ErrInvalidCredentials
	}
	return nil
}

func loadUser(path string) (*User, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var user User
	if err := json.Unmarshal(raw, &user); err != nil {
		return nil, fmt.Errorf("解析用户文件失败：%w", err)
	}
	if user.Username == "" || user.PasswordHash == "" {
		return nil, errors.New("用户文件缺少 username 或 passwordHash")
	}
	return &user, nil
}

func saveUser(path string, user *User) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("创建目录失败：%w", err)
	}
	raw, err := json.MarshalIndent(user, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化用户失败：%w", err)
	}
	// 文件内含密码哈希，必须限制为属主可读写。
	// 注意：Windows 会忽略 0600 这类 POSIX 位，需在写后单独收紧 ACL。
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return fmt.Errorf("写入用户文件失败：%w", err)
	}
	restrictToOwner(path)
	return nil
}

func randomPassword() (string, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
