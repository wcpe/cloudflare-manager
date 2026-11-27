package httpapi

import (
	"net/http"
	"strings"
)

// Cloudflare 控制台登录凭据的明文读取。
//
// 这个功能刻意做成独立的接口，而不是把密码随账户列表一起返回：
//
//   1. 明文只在用户主动「显示/复制」时才通过网络传输一次，
//      不会因为打开列表页就整批落到浏览器内存与 DevTools 里；
//   2. 每次读取都会记日志，便于回溯「谁在什么时候看了密码」；
//   3. 将来若要加二次验证或频率限制，只需改这一处。
//
// 存储本身是明文（用户明确要求用于本机备忘），所以这里的防护重点
// 不是「数据库里看不到」，而是「不要在不必要的地方扩散」。

// handleLoginCredential 返回某个账户的控制台登录邮箱与密码明文。
func (s *Server) handleLoginCredential(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		writeError(w, http.StatusBadRequest, "缺少账户名")
		return
	}

	acc, ok, err := s.Store.Get(name)
	if err != nil {
		s.failStoreWrite(w, err, "读取账户")
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "账户不存在："+name)
		return
	}

	// 读取明文属于敏感操作，如实记录，便于日后审计
	if s.Log != nil {
		s.Log.Warn("读取 Cloudflare 登录密码明文",
			"账户", acc.Name, "来源", s.clientIP(r))
	}

	// 字段名与 accountView 保持一致（loginEmail），
	// 避免前端为了同一份数据记两个名字。
	// email 作为兼容别名保留：早期版本用过这个名字。
	writeJSON(w, http.StatusOK, map[string]any{
		"account":    acc.Name,
		"loginEmail": acc.LoginEmail,
		"email":      acc.LoginEmail,
		"password":   acc.LoginPassword,
		// 明确告知存储形式，避免使用者误以为已加密
		"storage": "plaintext",
	})
}
