package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// 账户名的长度与字符限制。
// 账户名会出现在 URL 路径与 MCP 的 account 参数里，因此需限制字符集。
const (
	maxAccountNameLen = 64
	maxTokenLen       = 512
	maxNoteLen        = 256
)

// createAccountRequest 是新增账户的请求体。
type createAccountRequest struct {
	Name      string `json:"name"`
	Token     string `json:"token"`
	AccountID string `json:"account_id"`
	Note      string `json:"note"`
	// Remark 是面向人的用途备注，显示在侧边栏卡片上
	Remark string `json:"remark"`
	// 控制台登录凭据（明文备忘），与 API token 无关
	LoginEmail    string `json:"loginEmail"`
	LoginPassword string `json:"loginPassword"`
}

// updateAccountRequest 是修改账户的请求体。
//
// token 为指针：nil 表示不修改；非 nil 表示要替换。
// 这样的语义让「只改备注」与「清空 token」能区分开。
type updateAccountRequest struct {
	Name      *string `json:"name"`
	Token     *string `json:"token"`
	AccountID *string `json:"account_id"`
	Note      *string `json:"note"`
	// Remark 是面向人的用途备注，与 note（来源说明）分开维护
	Remark *string `json:"remark"`
	// Email / Username 手工填写。非 nil 时来源标记会变成 manual，
	// 之后自动拉取不会再覆盖它。
	Email    *string `json:"email"`
	Username *string `json:"username"`
	// 控制台登录凭据（明文备忘）。与 token 无关，仅用于日后登录 Cloudflare 后台。
	LoginEmail    *string `json:"loginEmail"`
	LoginPassword *string `json:"loginPassword"`
}

// Store 抽象账户存储的读写能力，便于测试替换。
type Store interface {
	Load() ([]accounts.Account, error)
	Get(string) (accounts.Account, bool, error)
	Path() string
	Create(accounts.Account) (accounts.Account, error)
	Update(string, accounts.Patch) (accounts.Account, error)
	Delete(string) (accounts.Account, error)

	// R2 凭据：与账户 token 是两套独立凭据，单独一张表。
	ListR2() (map[string]accounts.R2Credential, error)
	UpsertR2(accounts.R2Credential) (accounts.R2Credential, error)
	DeleteR2(string) (bool, error)

	// 账户分组与拖拽排序。分组支持多级（最多 GroupMaxDepth 层）。
	ListGroups() ([]accounts.Group, error)
	CreateGroup(string, int64) (accounts.Group, error)
	RenameGroup(int64, string) (accounts.Group, error)
	MoveGroup(int64, int64) (accounts.Group, error)
	SetGroupCollapsed(int64, bool) error
	DeleteGroup(int64) error
	ReorderAccounts([]accounts.AccountOrder) error

	// 摘要快照：最新一份，供界面快速渲染
	SaveSummary(accounts.SummarySnapshot) error
	LoadSummaries() (map[string]accounts.SummarySnapshot, error)
	DeleteSummary(string) error

	// 快照历史：追加保存每一次抓取，供「和历史比」
	ListSnapshotHistory(string, int) ([]accounts.HistorySnapshot, error)
	AppendSnapshotHistory(accounts.HistorySnapshot, int) error
	DiffLatestSnapshot(string) (*accounts.SnapshotDiff, error)

	// 举报快照。既是巡检的差分基线（跨重启延续），
	// 也是首页通告流的数据源（不用每次打开页面都打 Cloudflare）。
	SaveAbuseSnapshots(string, string, []accounts.AbuseSnapshot) error
	LoadAbuseSnapshots() (map[string][]accounts.AbuseSnapshot, error)
	LoadAbuseSnapshotsFlat() ([]accounts.AbuseSnapshot, error)

	// 邮件通知配置。单行表，LoadMailSettings 在未配置时返回零值而非错误。
	SaveMailSettings(accounts.MailSettings) error
	LoadMailSettings() (accounts.MailSettings, error)
}

// handleCreateAccount 新增账户。
func (s *Server) handleCreateAccount(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req createAccountRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式不正确")
		return
	}

	name := strings.TrimSpace(req.Name)
	token := strings.TrimSpace(req.Token)
	if err := validateAccountFields(name, token, req.Note); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	created := accounts.Account{
		Name:      name,
		Token:     token,
		AccountID: strings.TrimSpace(req.AccountID),
		Note:      strings.TrimSpace(req.Note),
		Remark:    strings.TrimSpace(req.Remark),
		// 登录凭据：邮箱去空格，密码原样保存（空格可能是密码的一部分）
		LoginEmail:    strings.TrimSpace(req.LoginEmail),
		LoginPassword: req.LoginPassword,
	}

	// 账户级 token 必须有 account_id，否则后续无法调用任何接口
	if created.IsAccountToken() && created.AccountID == "" {
		writeError(w, http.StatusBadRequest,
			"账户级 token（cfat_）必须同时提供 account_id，否则无法定位账户")
		return
	}

	saved, err := s.Store.Create(created)
	if err != nil {
		s.failStoreWrite(w, err, "新增账户")
		return
	}

	if s.Log != nil {
		s.Log.Info("新增账户", "名称", saved.Name, "类型", kindOf(saved), "来源", s.clientIP(r))
	}
	writeJSON(w, http.StatusCreated, map[string]any{"account": toView(saved)})
}

// handleUpdateAccount 修改账户。只更新请求体中出现的字段。
func (s *Server) handleUpdateAccount(w http.ResponseWriter, r *http.Request) {
	target := strings.TrimSpace(r.PathValue("name"))
	if target == "" {
		writeError(w, http.StatusBadRequest, "缺少账户名")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req updateAccountRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式不正确")
		return
	}

	patch := accounts.Patch{}
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if err := validateAccountFields(n, "placeholder", ""); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		patch.Name = &n
	}
	if req.Token != nil {
		t := strings.TrimSpace(*req.Token)
		if t == "" {
			writeError(w, http.StatusBadRequest, "token 不能为空")
			return
		}
		if len(t) > maxTokenLen {
			writeError(w, http.StatusBadRequest, "token 过长")
			return
		}
		patch.Token = &t
	}
	if req.AccountID != nil {
		v := strings.TrimSpace(*req.AccountID)
		patch.AccountID = &v
	}
	if req.Note != nil {
		v := strings.TrimSpace(*req.Note)
		if err := validateFreeText(v, "备注", maxNoteLen); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		patch.Note = &v
	}
	if req.Remark != nil {
		v := strings.TrimSpace(*req.Remark)
		if err := validateFreeText(v, "备注", maxNoteLen); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		patch.Remark = &v
	}
	// 身份信息：出现即视为用户手工修改，Store 会把来源标为 manual，
	// 从而不会被后续自动拉取覆盖。
	if req.Email != nil {
		v := strings.TrimSpace(*req.Email)
		if len([]rune(v)) > 320 {
			writeError(w, http.StatusBadRequest, "邮箱过长")
			return
		}
		patch.Email = &v
	}
	if req.Username != nil {
		v := strings.TrimSpace(*req.Username)
		if len([]rune(v)) > 128 {
			writeError(w, http.StatusBadRequest, "用户名过长")
			return
		}
		patch.Username = &v
	}
	// 控制台登录凭据。密码原样保存，不做 TrimSpace。
	if req.LoginEmail != nil {
		v := strings.TrimSpace(*req.LoginEmail)
		if len([]rune(v)) > 320 {
			writeError(w, http.StatusBadRequest, "登录邮箱过长")
			return
		}
		patch.LoginEmail = &v
	}
	if req.LoginPassword != nil {
		v := *req.LoginPassword
		if len([]rune(v)) > 256 {
			writeError(w, http.StatusBadRequest, "密码过长")
			return
		}
		patch.LoginPassword = &v
	}

	updated, err := s.Store.Update(target, patch)
	if err != nil {
		s.failStoreWrite(w, err, "修改账户")
		return
	}

	// 改完后校验 token 类型与 account_id 的搭配。
	// 若已经落库则回滚这次修改，避免留下无法使用的账户。
	if updated.IsAccountToken() && updated.AccountID == "" {
		restore := updated.AccountID
		if _, rbErr := s.Store.Update(updated.Name, accounts.Patch{AccountID: &restore}); rbErr != nil && s.Log != nil {
			s.Log.Error("回滚账户修改失败", "名称", updated.Name, "错误", rbErr)
		}
		writeError(w, http.StatusBadRequest,
			"账户级 token（cfat_）必须同时提供 account_id")
		return
	}

	if s.Log != nil {
		s.Log.Info("修改账户", "名称", updated.Name, "来源", s.clientIP(r))
	}
	// 凭据或 account_id 可能变了，清掉该账户名下的派生缓存，
	// 否则会继续展示用旧 token 拉到的数据。改名时新旧两个前缀都清。
	invalidateAccountCaches(target)
	if updated.Name != target {
		invalidateAccountCaches(updated.Name)
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": toView(updated)})
}

// handleDeleteAccount 删除账户。
func (s *Server) handleDeleteAccount(w http.ResponseWriter, r *http.Request) {
	target := strings.TrimSpace(r.PathValue("name"))
	if target == "" {
		writeError(w, http.StatusBadRequest, "缺少账户名")
		return
	}

	removed, err := s.Store.Delete(target)
	if err != nil {
		s.failStoreWrite(w, err, "删除账户")
		return
	}

	if s.Log != nil {
		s.Log.Warn("删除账户", "名称", removed.Name, "来源", s.clientIP(r))
	}
	invalidateAccountCaches(removed.Name)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": removed.Name})
}

// failStoreWrite 把存储层错误映射成 HTTP 状态码。
func (s *Server) failStoreWrite(w http.ResponseWriter, err error, action string) {
	switch {
	case errors.Is(err, accounts.ErrDuplicateName):
		writeError(w, http.StatusConflict, "账户名已存在")
	case errors.Is(err, accounts.ErrNotFound):
		writeError(w, http.StatusNotFound, "不存在该账户")
	case errors.Is(err, accounts.ErrLastAccount):
		writeError(w, http.StatusBadRequest,
			"至少保留一个账户，否则服务将无法工作。如需停用请修改 token 而非删除")
	default:
		if s.Log != nil {
			s.Log.Error(action+"失败", "错误", err)
		}
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

// handleVerifyToken 校验给定 token 是否有效，并尝试探测 account_id。
//
// 这是「添加账户前先验证」的辅助接口：token 由用户输入后立即测试，
// 不落盘，也不回显。避免填错 token 后要到使用时才发现。
func (s *Server) handleVerifyToken(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)

	var req struct {
		Token     string `json:"token"`
		AccountID string `json:"account_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式不正确")
		return
	}

	token := strings.TrimSpace(req.Token)
	if token == "" {
		writeError(w, http.StatusBadRequest, "token 不能为空")
		return
	}

	probe := accounts.Account{
		Name:      "__probe__",
		Token:     token,
		AccountID: strings.TrimSpace(req.AccountID),
	}

	result := map[string]any{"valid": false}

	if probe.IsAccountToken() {
		if probe.AccountID == "" {
			writeJSON(w, http.StatusOK, map[string]any{
				"valid":          false,
				"error":          "账户级 token（cfat_）需要同时提供 account_id 才能校验",
				"kind":           "cfat",
				"needsAccountID": true,
			})
			return
		}
		path := "/accounts/" + probe.AccountID + "/tokens/verify"
		raw, _, err := s.CF.Do(r.Context(), probe, cfapi.Request{Method: http.MethodGet, Path: path})
		if err != nil {
			result["error"] = err.Error()
			result["kind"] = "cfat"
			writeJSON(w, http.StatusOK, result)
			return
		}
		result["valid"] = true
		result["kind"] = "cfat"
		result["status"] = extractStatus(raw)
		writeJSON(w, http.StatusOK, result)
		return
	}

	raw, _, err := s.CF.Do(r.Context(), probe, cfapi.Request{Method: http.MethodGet, Path: "/user/tokens/verify"})
	if err != nil {
		result["error"] = err.Error()
		result["kind"] = "cfut"
		writeJSON(w, http.StatusOK, result)
		return
	}
	result["valid"] = true
	result["kind"] = "cfut"
	result["status"] = extractStatus(raw)

	if accRaw, _, accErr := s.CF.Do(r.Context(), probe, cfapi.Request{Method: http.MethodGet, Path: "/accounts"}); accErr == nil {
		var list []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if json.Unmarshal(accRaw, &list) == nil {
			views := make([]map[string]string, 0, len(list))
			for _, a := range list {
				views = append(views, map[string]string{"id": a.ID, "name": a.Name})
			}
			result["accounts"] = views
		}
	}

	writeJSON(w, http.StatusOK, result)
}

// extractStatus 从 verify 响应中取出 status 字段。
func extractStatus(raw json.RawMessage) string {
	var v struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(raw, &v) == nil && v.Status != "" {
		return v.Status
	}
	return "active"
}

// validateAccountFields 校验账户名与备注。
func validateAccountFields(name, token, note string) error {
	if name == "" {
		return errors.New("账户名不能为空")
	}
	if len([]rune(name)) > maxAccountNameLen {
		return errors.New("账户名过长，最多 64 个字符")
	}
	// 账户名会进入 URL 路径与 MCP 参数，禁止斜杠与空白，避免路由歧义
	if strings.ContainsAny(name, "/\\") {
		return errors.New("账户名不能包含斜杠")
	}
	if strings.ContainsAny(name, "\t\n\r") {
		return errors.New("账户名不能包含换行或制表符")
	}
	// 拒绝非法 UTF-8 与不可打印控制字符。
	// 名称会被拼进 URL 路径，乱码字节会让后续按名查找全部失效。
	if !utf8.ValidString(name) {
		return errors.New("账户名包含非法字符编码，请使用 UTF-8 文本")
	}
	// 同 note：拒绝替换字符，避免 GBK 等非 UTF-8 提交被静默存成乱码
	if strings.ContainsRune(name, utf8.RuneError) {
		return errors.New("账户名包含无法解码的字符，请确认以 UTF-8 编码提交")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return errors.New("账户名包含不可打印的控制字符")
		}
	}
	if len(token) > maxTokenLen {
		return errors.New("token 过长")
	}
	return validateFreeText(note, "备注", maxNoteLen)
}

// validateFreeText 统一校验自由文本字段（备注、remark 等）。
//
// 抽成一处的原因：创建与更新两条路径原本各写一份校验，
// 加新规则时只改了一边，导致 PATCH 仍能写入乱码——这是真实发生过的漏洞。
// 所有入口都调用它，才不会有遗漏。
func validateFreeText(v, label string, maxLen int) error {
	if len([]rune(v)) > maxLen {
		return fmt.Errorf("%s过长", label)
	}
	if !utf8.ValidString(v) {
		return fmt.Errorf("%s包含非法字符编码", label)
	}
	// 拒绝含替换字符（U+FFFD）的文本。
	//
	// GBK 编码的中文提交上来时，部分字节序列恰好是合法 UTF-8，
	// utf8.ValidString 会放行，解码后得到一堆 U+FFFD 方块，
	// 乱码被静默存进数据库，直到界面上才被发现。
	// 正常 UTF-8 文本不会包含 U+FFFD，可以安全拒绝。
	if strings.ContainsRune(v, utf8.RuneError) {
		return fmt.Errorf("%s包含无法解码的字符，请确认以 UTF-8 编码提交", label)
	}
	return nil
}

// kindOf 返回 token 类型标识，用于日志。
func kindOf(acc accounts.Account) string {
	if acc.IsAccountToken() {
		return "cfat"
	}
	return "cfut"
}

// toView 把账户转成对外结构，token 已脱敏。
func toView(acc accounts.Account) accountView {
	kind := "cfut"
	if acc.IsAccountToken() {
		kind = "cfat"
	}
	return accountView{
		Name:        acc.Name,
		AccountID:   acc.AccountID,
		TokenMasked: accounts.MaskToken(acc.Token),
		Note:        acc.Note,
		Remark:      acc.Remark,
		Kind:        kind,
		Email:       acc.Email,
		Username:    acc.Username,
		EmailSource:        acc.EmailSource,
		UsernameSource:     acc.UsernameSource,
		IdentityFetchedAt:  acc.IdentityFetchedAt,
		LoginEmail:         acc.LoginEmail,
		// 只暴露「有没有存密码」，不暴露密码本身。
		// 需要明文时走专门的接口，便于单独审计与限制调用频率。
		HasLoginPassword:   acc.LoginPassword != "",
		GroupID:            acc.GroupID,
		Position:           acc.Position,
		CreatedAt:   acc.CreatedAt,
		UpdatedAt:   acc.UpdatedAt,
	}
}
