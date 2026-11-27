package httpapi

import (
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"strings"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// 邮件通知的发信实现。
//
// 用标准库 net/smtp 而不是第三方库：需求就是「连上去、认证、发一封纯文本」，
// 标准库够用且没有额外依赖与供应链风险。
//
// 三种连接方式对应不同服务商：
//   ssl      465 端口，连上即 TLS（QQ、163、Gmail 常用）
//   starttls 587 端口，先明文连接再升级（企业邮箱、部分自建服务）
//   none     25 端口，内网中继。公网使用会让口令暴露，仅限可信网络

// mailTimeout 是单次发信的总超时。
//
// 必须有上限：SMTP 服务器无响应时若一直等，巡检协程会被卡住，
// 后续账户的检查全部延后，而用户只会觉得「巡检不动了」。
const mailTimeout = 20 * time.Second

// SendMail 发送一封纯文本邮件。
//
// 这里刻意不返回「部分成功」这类模糊结果：
// 用户只需要知道发出去了没有，以及失败时具体卡在哪一步。
func SendMail(cfg accounts.MailSettings, subject, body string) error {
	if err := cfg.Validate(); err != nil {
		return err
	}

	sender := cfg.Sender()
	recipients := cfg.Recipients()

	// 主题含中文时必须编码，否则部分客户端会显示成乱码
	msg := buildMailMessage(sender, recipients, subject, body)

	addr := net.JoinHostPort(cfg.Host, fmt.Sprintf("%d", cfg.Port))

	// 用带超时的连接，而不是 smtp.Dial 的默认无限等待
	dialer := &net.Dialer{Timeout: mailTimeout}
	var conn net.Conn
	var err error

	switch cfg.TLSMode {
	case accounts.MailTLSModeSSL:
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{
			ServerName: cfg.Host,
			MinVersion: tls.VersionTLS12,
		})
	default:
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("连接 SMTP 服务器失败：%w", err)
	}
	// 整个会话共用一个截止时间：连接已建立后仍可能停在
	// 某个慢响应上，只限制拨号是不够的。
	_ = conn.SetDeadline(time.Now().Add(mailTimeout))
	defer func() { _ = conn.Close() }()

	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return fmt.Errorf("初始化 SMTP 会话失败：%w", err)
	}
	defer func() { _ = client.Close() }()

	// STARTTLS 需要在认证之前升级，顺序不能颠倒
	if cfg.TLSMode == accounts.MailTLSModeStartTLS {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("服务器不支持 STARTTLS，请改用 ssl 模式或更换端口")
		}
		if err := client.StartTLS(&tls.Config{
			ServerName: cfg.Host,
			MinVersion: tls.VersionTLS12,
		}); err != nil {
			return fmt.Errorf("STARTTLS 升级失败：%w", err)
		}
	}

	// none 模式下允许匿名（内网中继常见），有凭据则仍尝试认证
	if cfg.TLSMode != accounts.MailTLSModeNone || cfg.Username != "" {
		if ok, _ := client.Extension("AUTH"); ok {
			auth := smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
			if err := client.Auth(auth); err != nil {
				return fmt.Errorf("SMTP 认证失败（QQ/163 等需使用授权码而非登录密码）：%w", err)
			}
		} else if cfg.TLSMode != accounts.MailTLSModeNone {
			return errors.New("服务器不支持 AUTH 认证，请检查端口与 TLS 模式是否匹配")
		}
	}

	if err := client.Mail(sender); err != nil {
		return fmt.Errorf("设置发件人失败：%w", err)
	}
	for _, rcpt := range recipients {
		if err := client.Rcpt(rcpt); err != nil {
			return fmt.Errorf("设置收件人 %s 失败：%w", rcpt, err)
		}
	}

	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("开始传输邮件内容失败：%w", err)
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		_ = w.Close()
		return fmt.Errorf("写入邮件内容失败：%w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("结束邮件传输失败：%w", err)
	}

	// Quit 失败不影响「邮件已提交」的事实，因此不当作错误返回
	_ = client.Quit()
	return nil
}

// buildMailMessage 组装 RFC 5322 消息。
//
// 三处细节不能省：
//   - Subject 用 mime.QEncoding 编码：中文主题不编码会乱码；
//   - MIME-Version + Content-Type 声明 UTF-8：否则正文中文乱码；
//   - Date 头：部分服务端会因缺失而判为垃圾邮件。
func buildMailMessage(from string, to []string, subject, body string) string {
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + strings.Join(to, ", ") + "\r\n")
	b.WriteString("Subject: " + mime.QEncoding.Encode("UTF-8", subject) + "\r\n")
	b.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	b.WriteString("\r\n")
	// 正文里的裸 \n 统一成 \r\n，否则部分客户端会把整封显示成一行
	b.WriteString(strings.ReplaceAll(body, "\n", "\r\n"))
	return b.String()
}
