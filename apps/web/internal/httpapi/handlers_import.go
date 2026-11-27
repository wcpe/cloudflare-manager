package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// 批量导入的单条上限。设这个限不是为了省内存，而是避免用户误贴整份
// 无关文件时把界面和服务都拖死。
const maxBulkImport = 100

// bulkImportItem 是批量导入的单个账户输入。
type bulkImportItem struct {
	Name      string `json:"name"`
	Token     string `json:"token"`
	AccountID string `json:"account_id"`
	Note      string `json:"note"`
	Remark    string `json:"remark"`
	// Verify=true 时先校验 token 再入库。批量场景下逐个校验会打很多次
	// Cloudflare，默认关闭；用户可在界面上开启。
	Verify bool `json:"verify"`
}

// bulkImportResult 是单条导入的结果。
//
// 批量导入不采用「全成功或全回滚」：用户贴 20 条，不该因为其中 1 条
// 重名就全部失败。改为逐条处理并回报每一条的结局。
type bulkImportResult struct {
	Index   int    `json:"index"`
	Name    string `json:"name"`
	Status  string `json:"status"` // created / skipped / failed
	Reason  string `json:"reason,omitempty"`
	// Verified 表示是否真的做过 token 校验，以及校验是否通过
	Verified bool `json:"verified,omitempty"`
}

// handleBulkImportAccounts 批量导入账户。
func (s *Server) handleBulkImportAccounts(w http.ResponseWriter, r *http.Request) {
	// 100 条 × 每条最多几百字节，32KB 足够
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)

	var req struct {
		Items []bulkImportItem `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式不正确："+err.Error())
		return
	}

	if len(req.Items) == 0 {
		writeError(w, http.StatusBadRequest, "没有要导入的账户")
		return
	}
	if len(req.Items) > maxBulkImport {
		writeError(w, http.StatusBadRequest,
			"单次最多导入 "+strconv.Itoa(maxBulkImport)+" 个账户，请分批提交")
		return
	}

	// 已有账户名，用于提前判断重名。
	// 注意 SQLite 的名称是 UNIQUE COLLATE NOCASE，所以比较也要忽略大小写。
	existing, err := s.Store.Load()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	taken := make(map[string]bool, len(existing))
	for _, a := range existing {
		taken[strings.ToLower(a.Name)] = true
	}

	results := make([]bulkImportResult, 0, len(req.Items))
	created := 0
	// 本批次内也要防重名：同一份输入里出现两次同名，第二条应跳过
	seenInBatch := map[string]bool{}

	for i, item := range req.Items {
		name := strings.TrimSpace(item.Name)
		token := strings.TrimSpace(item.Token)
		accountID := strings.TrimSpace(item.AccountID)

		// 名称为空时用 account_id 兜底生成，便于纯 token 列表导入
		if name == "" && accountID != "" {
			name = accountID
		}

		result := bulkImportResult{Index: i, Name: name}

		if name == "" {
			result.Status = "failed"
			result.Reason = "缺少账户名，且没有 account_id 可用于生成名称"
			results = append(results, result)
			continue
		}
		if token == "" {
			result.Status = "failed"
			result.Reason = "缺少 token"
			results = append(results, result)
			continue
		}

		lower := strings.ToLower(name)
		if taken[lower] {
			result.Status = "skipped"
			result.Reason = "同名账户已存在"
			results = append(results, result)
			continue
		}
		if seenInBatch[lower] {
			result.Status = "skipped"
			result.Reason = "同一批次内有重复名称"
			results = append(results, result)
			continue
		}

		// 账户级 token 必须有 account_id，否则后续无法定位账户。
		// 这里直接拒绝，而不是入库后到用时才报错。
		probe := accounts.Account{Name: name, Token: token, AccountID: accountID}
		if probe.IsAccountToken() && accountID == "" {
			result.Status = "failed"
			result.Reason = "账户级 token（cfat_）需要同时提供 account_id"
			results = append(results, result)
			continue
		}

		// 按需校验 token。校验失败不阻止导入（可能是权限受限但仍有部分可用），
		// 只在结果里标记，由用户决定是否保留。
		if item.Verify {
			if err := s.verifyProbeToken(r, probe); err != nil {
				result.Status = "failed"
				result.Reason = "token 校验失败：" + err.Error()
				results = append(results, result)
				continue
			}
			result.Verified = true
		}

		if _, err := s.Store.Create(accounts.Account{
			Name:      name,
			Token:     token,
			AccountID: accountID,
			Note:      strings.TrimSpace(item.Note),
			Remark:    strings.TrimSpace(item.Remark),
		}); err != nil {
			result.Status = "failed"
			if err == accounts.ErrDuplicateName {
				// 并发下可能刚好被别的请求插入了
				result.Status = "skipped"
				result.Reason = "同名账户已存在"
			} else {
				result.Reason = err.Error()
			}
			results = append(results, result)
			continue
		}

		seenInBatch[lower] = true
		taken[lower] = true
		created++
		result.Status = "created"
		results = append(results, result)
	}

	// 有新账户进来，清掉全部缓存让摘要重新计算
	if created > 0 {
		clearAllCaches()
	}

	status := http.StatusOK
	if created == 0 {
		// 一条都没成功，用 422 让前端能明确区分「全部失败」
		status = http.StatusUnprocessableEntity
	}

	writeJSON(w, status, map[string]any{
		"total":   len(req.Items),
		"created": created,
		"results": results,
	})
}

// verifyProbeToken 校验一个 token 是否可用。
// 与 handleVerifyToken 共用同一套探测逻辑，但只返回是否通过。
func (s *Server) verifyProbeToken(r *http.Request, probe accounts.Account) error {
	path := "/user/tokens/verify"
	if probe.IsAccountToken() {
		path = "/accounts/" + probe.AccountID + "/tokens/verify"
	}
	_, _, err := s.CF.Do(r.Context(), probe, cfapi.Request{
		Method: http.MethodGet,
		Path:   path,
	})
	return err
}
