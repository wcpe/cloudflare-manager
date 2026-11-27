package accounts

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 邮件通知配置的持久化。
//
// 单行表（id 恒为 1）：这是单人自用工具，一个发信账号够了。
// 多套配置会让「这次用哪个发」变成需要额外解释的问题。

// MailSettings 是 SMTP 发信配置。
type MailSettings struct {
	Enabled bool `json:"enabled"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	// Username 是 SMTP 登录名，多数邮件服务就是完整邮箱地址
	Username string `json:"username"`
	// Password 是明文口令。QQ/163 等需要的是「授权码」而不是登录密码。
	Password string `json:"password"`
	// FromAddr 为空时回退到 Username
	FromAddr string `json:"fromAddr"`
	// ToAddrs 是收件人，逗号分隔
	ToAddrs string `json:"toAddrs"`
	// TLSMode 取值 ssl / starttls / none
	TLSMode   string `json:"tlsMode"`
	UpdatedAt string `json:"updatedAt"`
}

// MailTLSMode 是允许的加密方式。
//
// none 只应在内网中继场景使用：公网明文发信会让口令暴露在链路上。
const (
	MailTLSModeSSL      = "ssl"
	MailTLSModeStartTLS = "starttls"
	MailTLSModeNone     = "none"
)

// ErrInvalidMailSettings 表示配置不完整或不合法。
var ErrInvalidMailSettings = errors.New("邮件配置不完整")

// Recipients 把逗号分隔的收件人拆成切片，自动去空白与空项。
func (m MailSettings) Recipients() []string {
	var out []string
	for _, part := range strings.Split(m.ToAddrs, ",") {
		v := strings.TrimSpace(part)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// Sender 返回实际使用的发件人地址。
func (m MailSettings) Sender() string {
	if v := strings.TrimSpace(m.FromAddr); v != "" {
		return v
	}
	return strings.TrimSpace(m.Username)
}

// Validate 校验配置是否可用于发信。
//
// 分成「基本必填」与「按模式必填」两类：
// TLSMode=none 时允许不填用户名密码（内网中继常见），
// 其余模式必须有凭据，否则连上去也发不出去。
func (m MailSettings) Validate() error {
	if strings.TrimSpace(m.Host) == "" {
		return fmt.Errorf("%w：请填写 SMTP 服务器", ErrInvalidMailSettings)
	}
	if m.Port <= 0 || m.Port > 65535 {
		return fmt.Errorf("%w：端口必须在 1-65535 之间", ErrInvalidMailSettings)
	}
	switch m.TLSMode {
	case MailTLSModeSSL, MailTLSModeStartTLS, MailTLSModeNone:
	default:
		return fmt.Errorf("%w：TLS 模式只能是 ssl / starttls / none", ErrInvalidMailSettings)
	}
	if m.TLSMode != MailTLSModeNone {
		if strings.TrimSpace(m.Username) == "" {
			return fmt.Errorf("%w：请填写 SMTP 用户名", ErrInvalidMailSettings)
		}
		if m.Password == "" {
			return fmt.Errorf("%w：请填写 SMTP 密码或授权码", ErrInvalidMailSettings)
		}
	}
	if m.Sender() == "" {
		return fmt.Errorf("%w：请填写发件人地址", ErrInvalidMailSettings)
	}
	// 收件人是唯一真正必须的目标，没有它发信毫无意义
	if len(m.Recipients()) == 0 {
		return fmt.Errorf("%w：请至少填写一个收件人", ErrInvalidMailSettings)
	}
	return nil
}

// SaveMailSettings 保存配置（UPSERT 单行）。
func (s *Store) SaveMailSettings(m MailSettings) error {
	now := time.Now().UTC().Format(time.RFC3339)
	enabled := 0
	if m.Enabled {
		enabled = 1
	}
	_, err := s.db.Exec(`
INSERT INTO mail_settings
    (id, enabled, host, port, username, password, from_addr, to_addrs, tls_mode, updated_at)
VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
    enabled = excluded.enabled,
    host = excluded.host,
    port = excluded.port,
    username = excluded.username,
    password = excluded.password,
    from_addr = excluded.from_addr,
    to_addrs = excluded.to_addrs,
    tls_mode = excluded.tls_mode,
    updated_at = excluded.updated_at`,
		enabled, m.Host, m.Port, m.Username, m.Password,
		m.FromAddr, m.ToAddrs, m.TLSMode, now)
	if err != nil {
		return fmt.Errorf("保存邮件配置失败：%w", err)
	}
	return nil
}

// LoadMailSettings 读取配置。从未配置过时返回零值 + nil（不是错误）。
//
// 返回零值而不是 ErrNotFound，是因为「没配过」与「配置坏了」
// 在界面上是同一件事：都显示成空白表单让用户填。
func (s *Store) LoadMailSettings() (MailSettings, error) {
	var m MailSettings
	var enabled int
	err := s.db.QueryRow(`
SELECT enabled, host, port, username, password, from_addr, to_addrs, tls_mode, updated_at
FROM mail_settings WHERE id = 1`).Scan(
		&enabled, &m.Host, &m.Port, &m.Username, &m.Password,
		&m.FromAddr, &m.ToAddrs, &m.TLSMode, &m.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return MailSettings{Port: 465, TLSMode: MailTLSModeSSL}, nil
		}
		return MailSettings{}, fmt.Errorf("读取邮件配置失败：%w", err)
	}
	m.Enabled = enabled != 0
	return m, nil
}
