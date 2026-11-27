package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// DNS 记录允许的类型。Cloudflare 支持更多类型，这里覆盖日常使用的主流集合，
// 避免把任意字符串透传给接口。
var validDNSTypes = []string{
	"A", "AAAA", "CNAME", "MX", "TXT", "NS", "SRV", "CAA", "PTR", "HTTPS", "SVCB", "DS", "DNSKEY", "TLSA", "URI", "NAPTR", "SSHFP", "SPF",
}

// 不需要代理开关的类型（只有 A/AAAA/CNAME 支持橙云）。
var proxiableTypes = []string{"A", "AAAA", "CNAME"}

// dnsRecordPayload 是 DNS 记录写入的统一入参。
// 用指针区分「未提供」与「提供零值」，这样 PATCH 只改用户实际填写的字段。
type dnsRecordPayload struct {
	Type     *string `json:"type"`
	Name     *string `json:"name"`
	Content  *string `json:"content"`
	TTL      *int    `json:"ttl"`
	Proxied  *bool   `json:"proxied"`
	Priority *int    `json:"priority"`
	Comment  *string `json:"comment"`
	Tags     *[]string `json:"tags"`
}

// handleDNSCreate 新建一条 DNS 记录。
func (s *Server) handleDNSCreate(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	zoneParam := strings.TrimSpace(r.URL.Query().Get("zone"))
	if zoneParam == "" {
		writeError(w, http.StatusBadRequest, "必须提供 zone 参数")
		return
	}

	var payload dnsRecordPayload
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是合法的 JSON："+err.Error())
		return
	}

	// 新建时 type / name / content 都必填
	if payload.Type == nil || strings.TrimSpace(*payload.Type) == "" {
		writeError(w, http.StatusBadRequest, "必须提供记录类型 type")
		return
	}
	recordType := strings.ToUpper(strings.TrimSpace(*payload.Type))
	if !contains(validDNSTypes, recordType) {
		writeError(w, http.StatusBadRequest, "不支持的记录类型："+recordType)
		return
	}
	if payload.Name == nil || strings.TrimSpace(*payload.Name) == "" {
		writeError(w, http.StatusBadRequest, "必须提供记录名 name（完整记录名，如 www.example.com）")
		return
	}
	// 斜杠开头的相对写法容易被误解，明确拒绝并提示完整名
	if strings.HasPrefix(strings.TrimSpace(*payload.Name), "/") {
		writeError(w, http.StatusBadRequest, "name 必须填完整记录名（如 www.example.com），不能以斜杠开头")
		return
	}
	if payload.Content == nil || strings.TrimSpace(*payload.Content) == "" {
		writeError(w, http.StatusBadRequest, "必须提供记录值 content")
		return
	}
	// 代理只对 A/AAAA/CNAME 有效，其他类型显式带上 proxied 会被接口拒绝
	if payload.Proxied != nil && !contains(proxiableTypes, recordType) {
		writeError(w, http.StatusBadRequest, recordType+" 类型不支持代理开关 proxied")
		return
	}

	zoneID, err := s.CF.ResolveZoneID(r.Context(), acc, zoneParam)
	if err != nil {
		s.fail(w, err)
		return
	}

	body := map[string]any{
		"type":    recordType,
		"name":    strings.TrimSpace(*payload.Name),
		"content": strings.TrimSpace(*payload.Content),
		"ttl":     orDefaultInt(payload.TTL, 1),
	}
	if payload.Proxied != nil {
		body["proxied"] = *payload.Proxied
	}
	if payload.Priority != nil {
		body["priority"] = *payload.Priority
	}
	if payload.Comment != nil {
		body["comment"] = *payload.Comment
	}
	if payload.Tags != nil {
		body["tags"] = *payload.Tags
	}

	raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodPost,
		Path:   "/zones/" + zoneID + "/dns_records",
		Body:   body,
	})
	if err != nil {
		s.fail(w, err)
		return
	}

	view, err := dnsRecordView(raw)
	if err != nil {
		writeError(w, http.StatusBadGateway, "解析新建结果失败："+err.Error())
		return
	}
	// DNS 记录变了，清掉该账户的派生缓存（域名列表含记录统计）
	zonesListCache.invalidatePrefix(acc.Name + "|")
	writeJSON(w, http.StatusCreated, map[string]any{"record": view})
}

// handleDNSUpdate 修改一条 DNS 记录，只提交用户实际改动的字段。
func (s *Server) handleDNSUpdate(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	zoneParam := strings.TrimSpace(r.URL.Query().Get("zone"))
	if zoneParam == "" {
		writeError(w, http.StatusBadRequest, "必须提供 zone 参数")
		return
	}
	recordID := strings.TrimSpace(r.PathValue("id"))
	if recordID == "" {
		writeError(w, http.StatusBadRequest, "缺少 DNS 记录 ID")
		return
	}

	var payload dnsRecordPayload
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是合法的 JSON："+err.Error())
		return
	}

	body := map[string]any{}
	if payload.Type != nil {
		recordType := strings.ToUpper(strings.TrimSpace(*payload.Type))
		if !contains(validDNSTypes, recordType) {
			writeError(w, http.StatusBadRequest, "不支持的记录类型："+recordType)
			return
		}
		body["type"] = recordType
	}
	if payload.Name != nil {
		name := strings.TrimSpace(*payload.Name)
		if name == "" || strings.HasPrefix(name, "/") {
			writeError(w, http.StatusBadRequest, "name 必须填完整记录名（如 www.example.com），不能为空或以斜杠开头")
			return
		}
		body["name"] = name
	}
	if payload.Content != nil {
		content := strings.TrimSpace(*payload.Content)
		if content == "" {
			writeError(w, http.StatusBadRequest, "content 不能为空")
			return
		}
		body["content"] = content
	}
	if payload.TTL != nil {
		body["ttl"] = *payload.TTL
	}
	if payload.Proxied != nil {
		body["proxied"] = *payload.Proxied
	}
	if payload.Priority != nil {
		body["priority"] = *payload.Priority
	}
	if payload.Comment != nil {
		body["comment"] = *payload.Comment
	}
	if payload.Tags != nil {
		body["tags"] = *payload.Tags
	}

	if len(body) == 0 {
		writeError(w, http.StatusBadRequest, "没有提供任何要修改的字段")
		return
	}

	zoneID, err := s.CF.ResolveZoneID(r.Context(), acc, zoneParam)
	if err != nil {
		s.fail(w, err)
		return
	}

	raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodPatch,
		Path:   "/zones/" + zoneID + "/dns_records/" + url.PathEscape(recordID),
		Body:   body,
	})
	if err != nil {
		s.fail(w, err)
		return
	}

	view, err := dnsRecordView(raw)
	if err != nil {
		writeError(w, http.StatusBadGateway, "解析修改结果失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"record": view})
}

// handleDNSDelete 删除一条 DNS 记录。
func (s *Server) handleDNSDelete(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	zoneParam := strings.TrimSpace(r.URL.Query().Get("zone"))
	if zoneParam == "" {
		writeError(w, http.StatusBadRequest, "必须提供 zone 参数")
		return
	}
	recordID := strings.TrimSpace(r.PathValue("id"))
	if recordID == "" {
		writeError(w, http.StatusBadRequest, "缺少 DNS 记录 ID")
		return
	}

	zoneID, err := s.CF.ResolveZoneID(r.Context(), acc, zoneParam)
	if err != nil {
		s.fail(w, err)
		return
	}

	raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodDelete,
		Path:   "/zones/" + zoneID + "/dns_records/" + url.PathEscape(recordID),
	})
	if err != nil {
		s.fail(w, err)
		return
	}

	var deleted struct {
		ID string `json:"id"`
	}
	_ = decode(raw, &deleted)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": deleted.ID})
}

// handleTunnelConfigUpdate 覆盖写入某 Tunnel 的 ingress 配置。
// 只允许 config_src=cloudflare（远程管理）的 Tunnel，因为 local 模式的配置在
// 各机器本地的 config.yml 里，服务端改了也不会生效。
func (s *Server) handleTunnelConfigUpdate(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	tunnelID := strings.TrimSpace(r.PathValue("id"))
	if tunnelID == "" {
		writeError(w, http.StatusBadRequest, "缺少 Tunnel ID")
		return
	}

	var payload struct {
		Ingress []struct {
			Hostname *string `json:"hostname"`
			Path     *string `json:"path"`
			Service  string  `json:"service"`
		} `json:"ingress"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是合法的 JSON："+err.Error())
		return
	}
	if len(payload.Ingress) == 0 {
		writeError(w, http.StatusBadRequest, "ingress 不能为空，至少需要一条兜底规则")
		return
	}

	// Cloudflare 要求最后一条必须是兜底规则（没有 hostname），否则配置无效
	last := payload.Ingress[len(payload.Ingress)-1]
	if last.Hostname != nil && strings.TrimSpace(*last.Hostname) != "" {
		writeError(w, http.StatusBadRequest, "最后一条 ingress 规则必须是不带 hostname 的兜底规则")
		return
	}

	rules := make([]map[string]any, 0, len(payload.Ingress))
	for i, rule := range payload.Ingress {
		service := strings.TrimSpace(rule.Service)
		if service == "" {
			writeError(w, http.StatusBadRequest, "第 "+strconv.Itoa(i+1)+" 条规则缺少 service 目标")
			return
		}
		item := map[string]any{"service": service}
		if rule.Hostname != nil && strings.TrimSpace(*rule.Hostname) != "" {
			item["hostname"] = strings.TrimSpace(*rule.Hostname)
		}
		if rule.Path != nil && strings.TrimSpace(*rule.Path) != "" {
			item["path"] = strings.TrimSpace(*rule.Path)
		}
		rules = append(rules, item)
	}

	accountID, err := s.CF.ResolveAccountID(r.Context(), acc)
	if err != nil {
		s.fail(w, err)
		return
	}

	basePath := "/accounts/" + accountID + "/cfd_tunnel/" + url.PathEscape(tunnelID)

	// 先读当前配置判断来源：local 模式无法从服务端修改
	rawCfg, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   basePath + "/configurations",
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	var current struct {
		Source string `json:"source"`
	}
	_ = decode(rawCfg, &current)
	if current.Source != "" && current.Source != "cloudflare" {
		writeError(w, http.StatusConflict,
			"该 Tunnel 的配置来源是 "+current.Source+"，配置在各自机器本地的 config.yml 中，服务端无法修改")
		return
	}

	raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodPut,
		Path:   basePath + "/configurations",
		Body: map[string]any{
			"config": map[string]any{"ingress": rules},
		},
	})
	if err != nil {
		s.fail(w, err)
		return
	}

	var result struct {
		Config struct {
			Ingress []map[string]any `json:"ingress"`
		} `json:"config"`
	}
	_ = decode(raw, &result)
	writeJSON(w, http.StatusOK, map[string]any{
		"ingress": result.Config.Ingress,
		"rules":   rules,
	})
}

// handleAbuseReportDetail 读取单条举报的完整详情。
//
// 列表接口（/abuse-reports）只给摘要字段：id / domain / type / status / cdate /
// mitigation_summary。举报理由（justification）、涉及作品（original_work）、
// 被举报 URL 列表（urls）只在单条详情里才有，所以展开详情时必须单独拉一次。
func (s *Server) handleAbuseReportDetail(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	reportID := strings.TrimSpace(r.PathValue("id"))
	if reportID == "" {
		writeError(w, http.StatusBadRequest, "缺少举报单号")
		return
	}

	accountID, err := s.CF.ResolveAccountID(r.Context(), acc)
	if err != nil {
		s.fail(w, err)
		return
	}

	raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodGet,
		Path: "/accounts/" + accountID + "/abuse-reports/" + url.PathEscape(reportID),
	})
	if err != nil {
		s.fail(w, err)
		return
	}

	var detail struct {
		ID               string          `json:"id"`
		Domain           string          `json:"domain"`
		Type             string          `json:"type"`
		Status           string          `json:"status"`
		Cdate            string          `json:"cdate"`
		Justification    string          `json:"justification"`
		OriginalWork     string          `json:"original_work"`
		HasPendingNotice bool            `json:"has_pending_notice"`
		URLs             []string        `json:"urls"`
		MitigationSummary json.RawMessage `json:"mitigation_summary"`
		// 举报人信息。Cloudflare 在某些举报类型下不返回该字段，
		// 前端据此显示「未提供」而不是留空。
		Submitter *struct {
			Name    string `json:"name"`
			Company string `json:"company"`
			Email   string `json:"email"`
		} `json:"submitter"`
	}
	if err := decode(raw, &detail); err != nil {
		writeError(w, http.StatusBadGateway, "解析举报详情失败："+err.Error())
		return
	}
	if detail.URLs == nil {
		detail.URLs = []string{}
	}

	writeJSON(w, http.StatusOK, map[string]any{"report": detail})
}

// handleAbuseMitigation 读取某条举报的处置（mitigation）明细。
// 这是 Cloudflare 的 abuse-reports/mitigations 子资源，用于判断是否已下架、
// 能否申请复议。
func (s *Server) handleAbuseMitigation(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	reportID := strings.TrimSpace(r.PathValue("id"))
	if reportID == "" {
		writeError(w, http.StatusBadRequest, "缺少举报单号")
		return
	}

	accountID, err := s.CF.ResolveAccountID(r.Context(), acc)
	if err != nil {
		s.fail(w, err)
		return
	}

	raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   "/accounts/" + accountID + "/abuse-reports/" + url.PathEscape(reportID) + "/mitigations",
	})
	if err != nil {
		s.fail(w, err)
		return
	}

	// Cloudflare 的实际结构是：
	//   { "result": { "mitigations": [ {id,type,effective_date,status,entity_type,entity_id}, ... ] } }
	// 即 result 是对象，里面才是真正的处置记录数组。
	// 早期实现把 result 直接当数组解码，解出 0 条，导致前端「处置明细」整行显示 —。
	var payload struct {
		Mitigations []map[string]any `json:"mitigations"`
	}
	if err := decode(raw, &payload); err != nil {
		writeError(w, http.StatusBadGateway, "解析处置明细失败："+err.Error())
		return
	}

	flat := payload.Mitigations
	if flat == nil {
		flat = []map[string]any{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"mitigations": flat,
		"total":       len(flat),
	})
}

// dnsRecordView 把 Cloudflare 的 DNS 记录 result 转成前端使用的字段集合。
func dnsRecordView(raw json.RawMessage) (map[string]any, error) {
	var rec struct {
		ID       string   `json:"id"`
		Type     string   `json:"type"`
		Name     string   `json:"name"`
		Content  string   `json:"content"`
		Proxied  bool     `json:"proxied"`
		TTL      int      `json:"ttl"`
		Priority *int     `json:"priority"`
		Comment  *string  `json:"comment"`
		Tags     []string `json:"tags"`
	}
	if err := decode(raw, &rec); err != nil {
		return nil, err
	}
	view := map[string]any{
		"id":      rec.ID,
		"type":    rec.Type,
		"name":    rec.Name,
		"content": rec.Content,
		"proxied": rec.Proxied,
		"ttl":     rec.TTL,
	}
	if rec.Priority != nil {
		view["priority"] = *rec.Priority
	}
	if rec.Comment != nil {
		view["comment"] = *rec.Comment
	}
	if len(rec.Tags) > 0 {
		view["tags"] = rec.Tags
	}
	return view, nil
}

// orDefaultInt 在指针为 nil 时返回默认值。
func orDefaultInt(v *int, def int) int {
	if v == nil {
		return def
	}
	return *v
}
