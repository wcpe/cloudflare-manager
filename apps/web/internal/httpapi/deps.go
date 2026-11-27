package httpapi

import (
	"time"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// CloudflareAPI 抽象 Cloudflare 客户端，便于测试替换。
type CloudflareAPI interface {
	Do(ctx context.Context, acc accounts.Account, req cfapi.Request) (json.RawMessage, *cfapi.ResultInfo, error)
	// DoGraphQL 调用 GraphQL 端点。它的响应没有 REST 的 success/result 信封，
	// 需要单独解析，因此不能复用 Do。
	DoGraphQL(ctx context.Context, acc accounts.Account, query string, variables map[string]any) (json.RawMessage, error)
	ResolveAccountID(ctx context.Context, acc accounts.Account) (string, error)
	ResolveZoneID(ctx context.Context, acc accounts.Account, zone string) (string, error)
}

// fail 把内部错误映射成 HTTP 响应。
// Cloudflare 的权限/未找到类错误统一给 400，避免把内部细节透给前端；
// 但消息本身保留，因为这是单人自用工具，可读性优先。
func (s *Server) fail(w http.ResponseWriter, err error) {
	var apiErr *cfapi.Error
	if errors.As(err, &apiErr) {
		status := http.StatusBadRequest
		switch apiErr.Status {
		case http.StatusUnauthorized, http.StatusForbidden:
			status = http.StatusBadGateway
		case http.StatusNotFound:
			status = http.StatusNotFound
		}
		writeError(w, status, apiErr.Message)
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}

// isReadOnlyError 判断是否为配置层的只读拒绝。
func (s *Server) isReadOnlyError(err error) bool {
	var apiErr *cfapi.Error
	return errors.As(err, &apiErr) && apiErr.Status == 0
}

// findAccount 在列表中按名称或 account_id 查找，大小写不敏感。
func findAccount(list []accounts.Account, selector string) (accounts.Account, bool) {
	key := strings.ToLower(strings.TrimSpace(selector))
	if key == "" {
		return accounts.Account{}, false
	}
	for _, a := range list {
		if strings.ToLower(a.Name) == key {
			return a, true
		}
	}
	for _, a := range list {
		if a.AccountID != "" && strings.ToLower(a.AccountID) == key {
			return a, true
		}
	}
	return accounts.Account{}, false
}

// accountFrom 按路径参数取出账户，失败时已写好响应并返回 false。
func (s *Server) accountFrom(w http.ResponseWriter, r *http.Request) (accounts.Account, bool) {
	name := r.PathValue("name")
	if name == "" {
		writeError(w, http.StatusBadRequest, "缺少账户名")
		return accounts.Account{}, false
	}

	list, err := s.Store.Load()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return accounts.Account{}, false
	}

	// 在内存中匹配，避免为一次查找再开一次查询。
	// 账户数量在数百级别，开销可忽略。
	acc, ok := findAccount(list, name)
	if !ok {
		writeError(w, http.StatusNotFound, "不存在账户："+name)
		return accounts.Account{}, false
	}
	if acc.AccountID == "" && acc.IsAccountToken() {
		writeError(w, http.StatusBadRequest,
			"账户「"+acc.Name+"」使用账户级 token（cfat_），必须在账户配置里填写 account_id")
		return accounts.Account{}, false
	}
	return acc, true
}

// timeNowUTC 便于测试替换当前时间。
func timeNowUTC() time.Time { return time.Now().UTC() }
