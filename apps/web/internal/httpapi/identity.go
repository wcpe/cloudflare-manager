package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// 账户身份信息（邮箱、用户名）的自动拉取。
//
// 这里必须说清能力边界，否则界面会给出无法兑现的承诺：
//
//   cfat_（账户级 token）无法访问 /user 系列端点——Cloudflare 直接返回
//   9109 "Valid user-level authentication not found"。实测三个账户全部如此。
//   因此「拉取真实登录邮箱」依赖的不是 /user，而是 /accounts/{id} 返回的
//   name 字段：Cloudflare 把它固定成 "<邮箱>'s Account" 的形式，可以解析出邮箱。
//
//   用户名则没有官方字段。这里用账户名的邮箱前缀（@ 之前），
//   例如 "OpsTeam@example.com's Account" → 用户名 "OpsTeam"。
//   这是个推断值，所以来源标记为 fetched 但仍允许用户手填覆盖。
//
// 若将来换成 cfut_（用户级 token），/user 会直接给出 email 与 username，
// 届时只需在 fetchIdentity 里加一条优先分支，调用方无需改动。

// identityResult 是一次身份拉取的结果。
type identityResult struct {
	Email    string
	Username string
	// AccountName 是 Cloudflare 侧的原始账户名，便于排查解析失败
	AccountName string
	// Error 非空表示拉取失败，此时 Email/Username 不可信
	Error string
}

// fetchIdentity 从 Cloudflare 拉取账户身份信息。
func (s *Server) fetchIdentity(ctx context.Context, acc accounts.Account) identityResult {
	accountID := strings.TrimSpace(acc.AccountID)
	if accountID == "" {
		// 用户级 token 可能没预置 account_id，现解析一次
		if resolved, err := s.CF.ResolveAccountID(ctx, acc); err == nil {
			accountID = resolved
		}
	}
	if accountID == "" {
		return identityResult{Error: "账户缺少 account_id，无法拉取身份信息"}
	}

	// 先试用户级端点。账户级 token 必然失败，但用户级 token 能直接拿到准确值，
	// 比从账户名解析更可靠，所以值得先尝试。
	if email, username, ok := s.tryUserEndpoint(ctx, acc); ok {
		return identityResult{Email: email, Username: username}
	}

	raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   "/accounts/" + accountID,
	})
	if err != nil {
		return identityResult{Error: err.Error()}
	}

	var info struct {
		Name string `json:"name"`
	}
	if err := decode(raw, &info); err != nil {
		return identityResult{Error: "解析账户信息失败：" + err.Error()}
	}

	email := parseEmail(info.Name)
	username := usernameFromEmail(email)
	if email == "" {
		// 账户名不符合 "<邮箱>'s Account" 形式（例如企业账户用自定义名），
		// 此时无法推断，交给用户手填。
		return identityResult{
			AccountName: info.Name,
			Error:       "账户名中未包含邮箱，无法自动解析，请手动填写",
		}
	}

	return identityResult{
		Email:       email,
		Username:    username,
		AccountName: info.Name,
	}
}

// tryUserEndpoint 尝试用 /user 拿到真实身份。
//
// 只有用户级 token（cfut_）才会成功；账户级 token 会被 Cloudflare 拒绝，
// 这里把失败当作「此路不通」而不是错误，交给账户名解析兜底。
func (s *Server) tryUserEndpoint(ctx context.Context, acc accounts.Account) (email, username string, ok bool) {
	raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   "/user",
	})
	if err != nil {
		return "", "", false
	}

	var user struct {
		Email    string `json:"email"`
		Username string `json:"username"`
	}
	if err := decode(raw, &user); err != nil {
		return "", "", false
	}
	if strings.TrimSpace(user.Email) == "" {
		return "", "", false
	}
	uname := strings.TrimSpace(user.Username)
	if uname == "" {
		uname = usernameFromEmail(user.Email)
	}
	return strings.TrimSpace(user.Email), uname, true
}

// usernameFromEmail 从邮箱前缀推断用户名。
// "OpsTeam@example.com" → "OpsTeam"
func usernameFromEmail(email string) string {
	email = strings.TrimSpace(email)
	if email == "" {
		return ""
	}
	if idx := strings.Index(email, "@"); idx > 0 {
		return email[:idx]
	}
	return email
}

// handleFetchIdentity 拉取单个账户的身份信息并落库。
//
// 注意：只更新 email/username 中「未被用户手填过」的部分。
// 用户明确填写的值比机器推断更可信，不能被覆盖。
func (s *Server) handleFetchIdentity(w http.ResponseWriter, r *http.Request) {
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

	res := s.fetchIdentity(r.Context(), acc)
	if res.Error != "" && res.Email == "" {
		// 拉取彻底失败：如实回报，不要把空值当成「已拉取成功」
		writeJSON(w, http.StatusOK, map[string]any{
			"fetched":     false,
			"accountName": res.AccountName,
			"error":       res.Error,
		})
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	updated, err := s.Store.Update(acc.Name, accounts.Patch{
		Identity: &accounts.IdentityPatch{
			Email:     res.Email,
			Username:  res.Username,
			FetchedAt: now,
		},
	})
	if err != nil {
		s.failStoreWrite(w, err, "保存身份信息")
		return
	}

	if s.Log != nil {
		s.Log.Info("已拉取账户身份", "账户", acc.Name,
			"邮箱", res.Email, "用户名", res.Username, "来源", s.clientIP(r))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"fetched":     true,
		"accountName": res.AccountName,
		// 部分成功：邮箱解析到了但原先已被手填，所以没覆盖
		"warning": res.Error,
		"account": toView(updated),
	})
}

// handleFetchAllIdentities 批量拉取所有账户的身份信息。
//
// 逐个处理而不是并发：账户数通常是个位数，且每个都打 Cloudflare，
// 并发既没有明显收益，也更容易触发限流。
func (s *Server) handleFetchAllIdentities(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.Load()
	if err != nil {
		s.failStoreWrite(w, err, "读取账户列表")
		return
	}

	type item struct {
		Name    string `json:"name"`
		Fetched bool   `json:"fetched"`
		Email   string `json:"email,omitempty"`
		Skipped bool   `json:"skipped,omitempty"`
		Error   string `json:"error,omitempty"`
	}

	results := make([]item, 0, len(list))
	for _, acc := range list {
		if r.Context().Err() != nil {
			break
		}

		res := s.fetchIdentity(r.Context(), acc)
		if res.Email == "" {
			results = append(results, item{Name: acc.Name, Error: res.Error})
			continue
		}

		now := time.Now().UTC().Format(time.RFC3339)
		if _, err := s.Store.Update(acc.Name, accounts.Patch{
			Identity: &accounts.IdentityPatch{
				Email: res.Email, Username: res.Username, FetchedAt: now,
			},
		}); err != nil {
			results = append(results, item{Name: acc.Name, Error: err.Error()})
			continue
		}
		results = append(results, item{Name: acc.Name, Fetched: true, Email: res.Email})
	}

	okCount := 0
	for _, it := range results {
		if it.Fetched {
			okCount++
		}
	}
	if s.Log != nil {
		s.Log.Info("批量拉取账户身份", "成功", okCount, "总数", len(results),
			"来源", s.clientIP(r))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"results": results,
		"total":   len(results),
		"success": okCount,
	})
}
