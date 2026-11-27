package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/auth"
)

// loginRequest 是登录请求体。
type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// handleLogin 校验凭据并下发会话 Cookie。
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	// 限制请求体大小，避免被超大 body 拖垮
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)

	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式不正确")
		return
	}

	sess, err := s.Auth.Login(req.Username, req.Password, s.clientIP(r))
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrLockedOut):
			if s.Log != nil {
				s.Log.Warn("登录被限流", "来源", s.clientIP(r))
			}
			writeError(w, http.StatusTooManyRequests, auth.ErrLockedOut.Error())
		case errors.Is(err, auth.ErrInvalidCredentials):
			if s.Log != nil {
				s.Log.Warn("登录失败", "用户名", req.Username, "来源", s.clientIP(r))
			}
			writeError(w, http.StatusUnauthorized, auth.ErrInvalidCredentials.Error())
		default:
			if s.Log != nil {
				s.Log.Error("登录处理异常", "错误", err)
			}
			writeError(w, http.StatusInternalServerError, "登录处理失败")
		}
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    sess.Token,
		Path:     "/",
		Expires:  sess.ExpiresAt,
		HttpOnly: true,
		// Secure 在 HTTPS 下才会发送。反向代理终止 TLS 时浏览器看到的是 HTTPS，
		// 因此这里始终为 true；纯 HTTP 本地调试时浏览器会忽略该 Cookie，
		// 那样反而无法登录，所以按请求是否 TLS 动态决定。
		Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
		SameSite: http.SameSiteLaxMode,
	})

	if s.Log != nil {
		s.Log.Info("登录成功", "用户", sess.Username, "来源", s.clientIP(r))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"username":  sess.Username,
		"expiresAt": sess.ExpiresAt.Format(time.RFC3339),
	})
}

// handleLogout 清除会话与 Cookie。
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		s.Auth.Logout(cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleMe 返回当前登录状态。
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	cookie, _ := r.Cookie(sessionCookie)
	sess, ok := s.Auth.Validate(cookie.Value)
	if !ok {
		writeError(w, http.StatusUnauthorized, "会话已失效")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"username":  sess.Username,
		"expiresAt": sess.ExpiresAt.Format(time.RFC3339),
	})
}

// accountView 是账户列表的对外结构，token 已脱敏。
type accountView struct {
	Name        string `json:"name"`
	AccountID   string `json:"accountId"`
	TokenMasked string `json:"tokenMasked"`
	Note        string `json:"note,omitempty"`
	Remark      string `json:"remark,omitempty"`
	Kind        string `json:"kind"` // cfat 或 cfut
	// 身份信息。Source 为 fetched（自动拉取）或 manual（手工填写），
	// 前端据此标注该值是否可信，避免把推断值当成事实展示。
	Email                string `json:"email,omitempty"`
	Username             string `json:"username,omitempty"`
	EmailSource          string `json:"emailSource,omitempty"`
	UsernameSource       string `json:"usernameSource,omitempty"`
	IdentityFetchedAt    string `json:"identityFetchedAt,omitempty"`
	// 控制台登录凭据。密码默认不返回明文，
	// 只有 hasLoginPassword 标记「已保存过」，需要时单独请求明文。
	LoginEmail       string `json:"loginEmail,omitempty"`
	HasLoginPassword bool   `json:"hasLoginPassword,omitempty"`
	// 分组归属与组内排序，供侧边栏分目录与拖拽使用
	GroupID  int64 `json:"groupId"`
	Position int   `json:"position"`
	// 时间戳：本地数据库维护，用于侧边栏展示配置新旧
	CreatedAt string `json:"createdAt,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

// handleAccounts 列出所有已配置账户。
func (s *Server) handleAccounts(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.Load()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	views := make([]accountView, 0, len(list))
	for _, acc := range list {
		// 复用 toView，避免这里与其它接口各写一份字段映射而漏掉新字段
		// （历史上 email/username 就是因为两处重复构造而没被带出来）
		views = append(views, toView(acc))
	}

	// 顺带报告配置文件路径，便于用户确认服务读的是哪一份
	writeJSON(w, http.StatusOK, map[string]any{
		"accounts":     views,
		"configSource": s.Store.Path(),
	})
}

// newLogger 便于在测试中构造静默 logger。
func newLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(discardWriter{}, &slog.HandlerOptions{Level: slog.LevelError}))
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }
