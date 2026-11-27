package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// R2 凭据的 HTTP 层。
//
// 安全约定：
//   - 默认输出一律脱敏。S3 的 Secret Access Key 等同密码，
//     一旦出现在列表接口里，任何截图/日志都会泄露它。
//   - ?reveal=true 才返回明文，供「复制到剪贴板」这类明确动作使用，
//     且每次都会记日志。

// r2View 是对外暴露的 R2 凭据形态。
type r2View struct {
	AccountID string `json:"accountId"`
	AccessKey string `json:"accessKey"`
	SecretKey string `json:"secretKey"`
	Endpoint  string `json:"endpoint"`
	Note      string `json:"note,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

func toR2View(c accounts.R2Credential, reveal bool) r2View {
	// 默认脱敏；只有显式要求时才给明文
	if !reveal {
		c = c.Masked()
	}
	return r2View{
		AccountID: c.AccountID,
		AccessKey: c.AccessKey,
		SecretKey: c.SecretKey,
		Endpoint:  c.Endpoint,
		Note:      c.Note,
		CreatedAt: c.CreatedAt,
		UpdatedAt: c.UpdatedAt,
	}
}

// handleListR2 列出全部 R2 凭据。
// 默认脱敏；?reveal=true 返回明文（用于导出或复制）。
func (s *Server) handleListR2(w http.ResponseWriter, r *http.Request) {
	reveal := r.URL.Query().Get("reveal") == "true"

	// 此接口用于「复制/导出」，属于敏感操作，如实记录以便追溯
	if reveal && s.Log != nil {
		s.Log.Warn("以明文读取 R2 凭据", "来源", s.clientIP(r))
	}

	all, err := s.Store.ListR2()
	if err != nil {
		s.failStoreWrite(w, err, "读取 R2 凭据")
		return
	}

	// 固定按 accountId 排序，避免前端渲染顺序随机抖动
	views := make([]r2View, 0, len(all))
	for _, c := range all {
		views = append(views, toR2View(c, reveal))
	}
	sortR2Views(views)

	writeJSON(w, http.StatusOK, map[string]any{"credentials": views})
}

// r2UpsertRequest 是保存 R2 凭据的请求体。
type r2UpsertRequest struct {
	AccessKey string `json:"accessKey"`
	SecretKey string `json:"secretKey"`
	Endpoint  string `json:"endpoint"`
	Note      string `json:"note"`
}

// handleUpsertR2 新增或更新某账户的 R2 凭据。
func (s *Server) handleUpsertR2(w http.ResponseWriter, r *http.Request) {
	accountID := strings.TrimSpace(r.PathValue("accountId"))
	if accountID == "" {
		writeError(w, http.StatusBadRequest, "缺少 accountId")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var req r2UpsertRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式不正确")
		return
	}

	// 拒绝含替换字符（U+FFFD）的备注。
	// 原因同账户备注：非 UTF-8 提交可能被静默解码成乱码并存库。
	if strings.ContainsRune(req.Note, utf8.RuneError) {
		writeError(w, http.StatusBadRequest,
			"备注包含无法解码的字符，请确认以 UTF-8 编码提交")
		return
	}

	saved, err := s.Store.UpsertR2(accounts.R2Credential{
		AccountID: accountID,
		AccessKey: req.AccessKey,
		SecretKey: req.SecretKey,
		Endpoint:  req.Endpoint,
		Note:      req.Note,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if s.Log != nil {
		// 日志只记 AccessKey 的脱敏结果，绝不写 Secret
		s.Log.Info("保存 R2 凭据", "accountId", accountID,
			"accessKey", accounts.MaskToken(saved.AccessKey), "来源", s.clientIP(r))
	}

	writeJSON(w, http.StatusOK, map[string]any{"credential": toR2View(saved, false)})
}

// handleDeleteR2 删除某账户的 R2 凭据。
func (s *Server) handleDeleteR2(w http.ResponseWriter, r *http.Request) {
	accountID := strings.TrimSpace(r.PathValue("accountId"))
	if accountID == "" {
		writeError(w, http.StatusBadRequest, "缺少 accountId")
		return
	}

	deleted, err := s.Store.DeleteR2(accountID)
	if err != nil {
		s.failStoreWrite(w, err, "删除 R2 凭据")
		return
	}
	if !deleted {
		writeError(w, http.StatusNotFound, "该账户没有 R2 凭据")
		return
	}

	if s.Log != nil {
		s.Log.Info("删除 R2 凭据", "accountId", accountID, "来源", s.clientIP(r))
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// sortR2Views 按 accountId 排序，保证输出顺序稳定。
func sortR2Views(v []r2View) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j].AccountID < v[j-1].AccountID; j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}
