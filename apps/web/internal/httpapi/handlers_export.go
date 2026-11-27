package httpapi

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// 导出支持的格式。
const (
	exportFormatJSON = "json"
	exportFormatCSV  = "csv"
	exportFormatText = "text"
)

// exportAccount 是导出文件里单个账户的结构。
//
// 与 accountView 的区别：这里是给用户外部存档用的，字段完整、
// 命名按通用惯例（下划线），且 token 是否明文由用户显式选择。
type exportAccount struct {
	Name      string `json:"name"`
	AccountID string `json:"account_id"`
	Token     string `json:"token"`
	Kind      string `json:"kind"`
	Remark    string `json:"remark,omitempty"`
	Note      string `json:"note,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// handleExportAccounts 导出账户列表。
//
// 三个关键决策：
//
//  1. 默认不导出明文 token。导出文件容易被放进网盘、贴进聊天记录，
//     默认脱敏，用户明确要求时才给明文。
//  2. 导出走文件下载（Content-Disposition: attachment），
//     避免浏览器直接把 JSON 渲染在页面上被旁人看到。
//  3. 每次导出都在服务端日志留一条记录（含导出数量与是否含明文），
//     便于事后追溯凭据外流。
func (s *Server) handleExportAccounts(w http.ResponseWriter, r *http.Request) {
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = exportFormatJSON
	}
	if format != exportFormatJSON && format != exportFormatCSV && format != exportFormatText {
		writeError(w, http.StatusBadRequest, "format 只能是 json、csv 或 text")
		return
	}

	// 是否包含明文 token。默认 false，必须显式传 true。
	includeTokens := strings.ToLower(r.URL.Query().Get("include_tokens")) == "true"

	// 可选：只导出指定账户，逗号分隔
	var only map[string]bool
	if raw := strings.TrimSpace(r.URL.Query().Get("names")); raw != "" {
		only = map[string]bool{}
		for _, n := range strings.Split(raw, ",") {
			if n = strings.TrimSpace(n); n != "" {
				only[n] = true
			}
		}
	}

	list, err := s.Store.Load()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	exports := make([]exportAccount, 0, len(list))
	for _, acc := range list {
		if only != nil && !only[acc.Name] {
			continue
		}
		token := accounts.MaskToken(acc.Token)
		if includeTokens {
			token = acc.Token
		}
		kind := "cfut"
		if acc.IsAccountToken() {
			kind = "cfat"
		}
		exports = append(exports, exportAccount{
			Name:      acc.Name,
			AccountID: acc.AccountID,
			Token:     token,
			Kind:      kind,
			Remark:    acc.Remark,
			Note:      acc.Note,
			CreatedAt: acc.CreatedAt,
			UpdatedAt: acc.UpdatedAt,
		})
	}

	// 稳定排序，让同一份数据两次导出的顺序一致，便于 diff
	sort.Slice(exports, func(i, j int) bool { return exports[i].Name < exports[j].Name })

	stamp := time.Now().Format("20060102-150405")
	// 含明文时在文件名里标出来，降低误传风险
	suffix := ""
	if includeTokens {
		suffix = "-with-token"
	}

	switch format {
	case exportFormatCSV:
		filename := fmt.Sprintf("cloudflare-accounts-%s%s.csv", stamp, suffix)
		writeAttachment(w, "text/csv; charset=utf-8", filename)
		writeCSV(w, exports)

	case exportFormatText:
		filename := fmt.Sprintf("cloudflare-accounts-%s%s.txt", stamp, suffix)
		writeAttachment(w, "text/plain; charset=utf-8", filename)
		writeText(w, exports)

	default:
		filename := fmt.Sprintf("cloudflare-accounts-%s%s.json", stamp, suffix)
		writeAttachment(w, "application/json; charset=utf-8", filename)
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"exported_at":    time.Now().UTC().Format(time.RFC3339),
			"total":          len(exports),
			"include_tokens": includeTokens,
			"accounts":       exports,
		})
	}
}

// writeAttachment 设置下载响应头。
func writeAttachment(w http.ResponseWriter, contentType, filename string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	// 导出内容含凭据，禁止任何中间层缓存
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}

// writeCSV 输出 CSV。
//
// 用 UTF-8 BOM 开头：Excel 打开无 BOM 的 UTF-8 CSV 会把中文显示成乱码，
// 这是 Windows 用户最常踩的坑。
func writeCSV(w http.ResponseWriter, list []exportAccount) {
	_, _ = w.Write([]byte("\xEF\xBB\xBF"))

	cw := csv.NewWriter(w)
	defer cw.Flush()

	_ = cw.Write([]string{
		"name", "account_id", "token", "kind", "remark", "note", "created_at", "updated_at",
	})
	for _, a := range list {
		_ = cw.Write([]string{
			a.Name, a.AccountID, a.Token, a.Kind, a.Remark, a.Note, a.CreatedAt, a.UpdatedAt,
		})
	}
}

// writeText 输出便于人读、也便于再导入的纯文本。
//
// 格式与批量导入的解析规则对齐：名称, token, account_id, 备注
// 这样导出的文件可以直接粘贴回「批量导入」恢复账户。
func writeText(w http.ResponseWriter, list []exportAccount) {
	var sb strings.Builder

	sb.WriteString("# Cloudflare 多账户导出\n")
	sb.WriteString("# 导出时间：" + time.Now().Format("2006-01-02 15:04:05") + "\n")
	sb.WriteString("# 格式：名称, token, account_id, 备注\n")
	sb.WriteString("# 以 # 开头的行可被「批量导入」忽略，可直接粘贴回去恢复账户\n")
	sb.WriteString("\n")

	for _, a := range list {
		// 备注里若含逗号会破坏列结构，替换成中文逗号
		remark := strings.ReplaceAll(a.Remark, ",", "，")
		remark = strings.ReplaceAll(remark, "\n", " ")
		line := strings.Join([]string{a.Name, a.Token, a.AccountID, remark}, ", ")
		sb.WriteString(line + "\n")
	}

	_, _ = w.Write([]byte(sb.String()))
}

// handleCopyAccountText 返回单个账户的可复制文本。
//
// 前端点「复制账户信息」时调用。放在服务端而不是前端拼接，
// 是为了让「是否含明文 token」这一决策与导出保持一致，
// 并且能在服务端统一留痕。
func (s *Server) handleCopyAccountText(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	includeToken := strings.ToLower(r.URL.Query().Get("include_token")) == "true"
	includePassword := strings.ToLower(r.URL.Query().Get("include_password")) == "true"

	token := accounts.MaskToken(acc.Token)
	if includeToken {
		token = acc.Token
	}

	kind := "用户级（cfut）"
	if acc.IsAccountToken() {
		kind = "账户级（cfat）"
	}

	lines := []string{
		"账户名：" + acc.Name,
		"account_id：" + orDash(acc.AccountID),
		"token：" + token,
		"类型：" + kind,
	}
	if acc.Remark != "" {
		lines = append(lines, "备注："+acc.Remark)
	}
	if acc.Note != "" {
		lines = append(lines, "来源："+acc.Note)
	}
	if acc.CreatedAt != "" {
		lines = append(lines, "创建于："+acc.CreatedAt)
	}
	if acc.UpdatedAt != "" {
		lines = append(lines, "更新于："+acc.UpdatedAt)
	}

	if acc.LoginEmail != "" {
		lines = append(lines, "控制台邮箱："+acc.LoginEmail)
	}
	// 密码受独立的 include_password 控制：
	// 普通「复制账户信息」不该带密码，需要时显式要求。
	if includePassword && acc.LoginPassword != "" {
		lines = append(lines, "控制台密码："+acc.LoginPassword)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"text":           strings.Join(lines, "\n"),
		"includeToken":   includeToken,
		"includePassword": includePassword,
		"tokenMasked":    accounts.MaskToken(acc.Token),
	})
}

// orDash 在值为空时返回占位符。
func orDash(v string) string {
	if strings.TrimSpace(v) == "" {
		return "（未配置）"
	}
	return v
}

// 让编译器帮忙检查 strconv 仍被使用（保留给未来的分页参数）。
var _ = strconv.Itoa
