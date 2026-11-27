package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// 邮件通知配置的 HTTP 层。
//
// 密码的处理是这里唯一的敏感点：
//   - 读取时**不返回明文**，只回 hasPassword 标记；
//   - 保存时若密码字段为空，表示「保持不变」而非「清空」。
//
// 这两条一起保证「用户能看到当前配了什么」与「密码不回传」同时成立。
// 若直接把明文回传给前端，它会进入浏览器缓存、开发者工具、日志，
// 而用户其实只需要知道「已经配过了」。

// mailSettingsView 是返回给前端的配置，密码已脱敏。
type mailSettingsView struct {
	Enabled bool   `json:"enabled"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	Username string `json:"username"`
	// HasPassword 表示已保存过密码，前端据此显示占位符
	HasPassword bool   `json:"hasPassword"`
	FromAddr    string `json:"fromAddr"`
	ToAddrs     string `json:"toAddrs"`
	TLSMode     string `json:"tlsMode"`
	UpdatedAt   string `json:"updatedAt"`
	// DailyLimit 让前端能提示「每天最多 N 封」
	DailyLimit int `json:"dailyLimit"`
	// SentToday 是当前窗口已发送的封数
	SentToday int `json:"sentToday"`
}

// handleGetMailSettings 返回邮件配置（不含密码明文）。
func (s *Server) handleGetMailSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.Store.LoadMailSettings()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.mailMu.Lock()
	sent := s.mail.sentToday
	s.mailMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"settings": mailSettingsView{
			Enabled:     cfg.Enabled,
			Host:        cfg.Host,
			Port:        cfg.Port,
			Username:    cfg.Username,
			HasPassword: cfg.Password != "",
			FromAddr:    cfg.FromAddr,
			ToAddrs:     cfg.ToAddrs,
			TLSMode:     cfg.TLSMode,
			UpdatedAt:   cfg.UpdatedAt,
			DailyLimit:  mailDailyLimit,
			SentToday:   sent,
		},
	})
}

// handleSaveMailSettings 保存邮件配置。
//
// password 字段语义：
//   不传 / null  → 保持原有密码不变
//   空字符串     → 同样视为不变（避免前端把占位符当新密码提交）
//   非空         → 用新密码覆盖
//
// 之所以不提供「清空密码」的显式操作：清空密码等于让配置失效，
// 用户想停用通知直接关 enabled 即可，不必单独清密码。
func (s *Server) handleSaveMailSettings(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)

	var req struct {
		Enabled  *bool   `json:"enabled"`
		Host     *string `json:"host"`
		Port     *int    `json:"port"`
		Username *string `json:"username"`
		Password *string `json:"password"`
		FromAddr *string `json:"fromAddr"`
		ToAddrs  *string `json:"toAddrs"`
		TLSMode  *string `json:"tlsMode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式不正确")
		return
	}

	// 以现有配置为基础做增量更新，避免「只改收件人」时把其他字段清空
	cfg, err := s.Store.LoadMailSettings()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if req.Enabled != nil {
		cfg.Enabled = *req.Enabled
	}
	if req.Host != nil {
		cfg.Host = strings.TrimSpace(*req.Host)
	}
	if req.Port != nil {
		cfg.Port = *req.Port
	}
	if req.Username != nil {
		cfg.Username = strings.TrimSpace(*req.Username)
	}
	if req.Password != nil && *req.Password != "" {
		cfg.Password = *req.Password
	}
	if req.FromAddr != nil {
		cfg.FromAddr = strings.TrimSpace(*req.FromAddr)
	}
	if req.ToAddrs != nil {
		cfg.ToAddrs = strings.TrimSpace(*req.ToAddrs)
	}
	if req.TLSMode != nil {
		cfg.TLSMode = strings.TrimSpace(*req.TLSMode)
	}

	// 只有「启用」时才校验完整性：允许先存一份不完整的草稿，
	// 否则用户必须一次填对所有字段才能保存，体验很差。
	if cfg.Enabled {
		if err := cfg.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	if err := s.Store.SaveMailSettings(cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"saved": true})
}

// handleTestMail 用当前配置发一封测试邮件。
//
// 单独一个端点而不是「保存时顺便测」：用户需要能在不影响已保存配置的前提下
// 验证连通性，尤其是调试授权码/端口时。
func (s *Server) handleTestMail(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.Store.LoadMailSettings()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 测试发信不看 enabled：用户可能正在配置过程中想先验证能不能发
	if err := cfg.Validate(); err != nil {
		if errors.Is(err, accounts.ErrInvalidMailSettings) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	subject := "【Cloudflare 举报】测试邮件"
	body := "这是一封测试邮件。\n\n" +
		"收到它说明 SMTP 配置可用，发现新高危举报时会自动发送提醒。\n\n" +
		"---\n此邮件由 Cloudflare 多账户管理服务发送。\n"

	if err := SendMail(cfg, subject, body); err != nil {
		// 发信失败是外部服务问题，用 502 而不是 500：
		// 让前端能区分「我们内部错了」与「SMTP 那边不通」
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"sent":       true,
		"recipients": cfg.Recipients(),
	})
}
