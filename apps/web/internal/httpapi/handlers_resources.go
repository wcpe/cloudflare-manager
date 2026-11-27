package httpapi

import (
	"strconv"
	"time"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// 违规参数提示，避免把任意值透传给 Cloudflare。
var (
	validAbuseActions = []string{"received", "submitted"}
	validAbuseStatus  = []string{"accepted", "in_review"}
	validAbuseTypes   = []string{"PHISH", "GEN", "THREAT", "DMCA", "EMER", "TM", "REG_WHO", "NCSEI", "NETWORK"}
	// 处置状态。cancelled 与 removed 是终态，能拉到已结案的举报。
	validMitigationStatus = []string{"pending", "active", "in_review", "cancelled", "removed"}
)

// decode 把 Cloudflare 返回的 result 解到目标结构。
func decode(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, target)
}

// handleZones 列出账户下的域名。
func (s *Server) handleZones(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	// 域名列表低频变化，走 2 分钟缓存，避免每次切面板都重拉
	cacheKey := acc.Name + "|zones|full"
	if cached, err, ok := zonesListCache.get(cacheKey); ok {
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"zones": cached})
		return
	}

	query := url.Values{}
	query.Set("per_page", "50")

	raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{Method: http.MethodGet, Path: "/zones", Query: query})
	if err != nil {
		if !isTransientError(err) {
			zonesListCache.set(cacheKey, nil, err, ttlZones)
		}
		s.fail(w, err)
		return
	}

	var zones []struct {
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		Status      string   `json:"status"`
		Paused      bool     `json:"paused"`
		Type        string   `json:"type"`
		NameServers []string `json:"name_servers"`
	}
	if err := decode(raw, &zones); err != nil {
		writeError(w, http.StatusBadGateway, "解析域名列表失败："+err.Error())
		return
	}

	views := make([]map[string]any, 0, len(zones))
	for _, z := range zones {
		views = append(views, map[string]any{
			"id":          z.ID,
			"name":        z.Name,
			"status":      z.Status,
			"paused":      z.Paused,
			"type":        z.Type,
			"nameServers": z.NameServers,
		})
	}
	zonesListCache.set(cacheKey, views, nil, ttlZones)
	writeJSON(w, http.StatusOK, map[string]any{"zones": views})
}

// handleDNS 列出某域名下的 DNS 记录。
func (s *Server) handleDNS(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	zoneParam := strings.TrimSpace(r.URL.Query().Get("zone"))
	if zoneParam == "" {
		writeError(w, http.StatusBadRequest, "必须提供 zone 参数（域名或 zone_id）")
		return
	}

	zoneID, err := s.CF.ResolveZoneID(r.Context(), acc, zoneParam)
	if err != nil {
		s.fail(w, err)
		return
	}

	query := url.Values{}
	query.Set("per_page", "100")
	if name := r.URL.Query().Get("name"); name != "" {
		query.Set("name", name)
	}
	if typ := r.URL.Query().Get("type"); typ != "" {
		query.Set("type", strings.ToUpper(typ))
	}

	raw, info, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   "/zones/" + zoneID + "/dns_records",
		Query:  query,
	})
	if err != nil {
		s.fail(w, err)
		return
	}

	var records []struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Name     string `json:"name"`
		Content  string `json:"content"`
		Proxied  bool   `json:"proxied"`
		TTL      int    `json:"ttl"`
		Priority *int   `json:"priority"`
	}
	if err := decode(raw, &records); err != nil {
		writeError(w, http.StatusBadGateway, "解析 DNS 记录失败："+err.Error())
		return
	}

	views := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		item := map[string]any{
			"id":      rec.ID,
			"type":    rec.Type,
			"name":    rec.Name,
			"content": rec.Content,
			"proxied": rec.Proxied,
			"ttl":     rec.TTL,
		}
		if rec.Priority != nil {
			item["priority"] = *rec.Priority
		}
		views = append(views, item)
	}

	total := len(views)
	if info != nil && info.TotalCount > 0 {
		total = info.TotalCount
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"zone":    map[string]any{"id": zoneID, "name": zoneParam},
		"total":   total,
		"records": views,
	})
}

// handleTunnels 列出账户下的 Cloudflare Tunnel。
func (s *Server) handleTunnels(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	accountID, err := s.CF.ResolveAccountID(r.Context(), acc)
	if err != nil {
		s.fail(w, err)
		return
	}

	query := url.Values{}
	query.Set("is_deleted", "false")
	if status := r.URL.Query().Get("status"); status != "" {
		query.Set("status", status)
	}
	if name := r.URL.Query().Get("name"); name != "" {
		query.Set("name", name)
	}

	raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   "/accounts/" + accountID + "/cfd_tunnel",
		Query:  query,
	})
	if err != nil {
		s.fail(w, err)
		return
	}

	var tunnels []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Status      string `json:"status"`
		TunType     string `json:"tun_type"`
		ConfigSrc   string `json:"config_src"`
		CreatedAt   string `json:"created_at"`
		// 连接建立/断开时间。inactive 为 null 表示当前仍在线，
		// 前端据此计算「已在线多久」，无需额外轮询接口。
		ConnsActiveAt   *string `json:"conns_active_at"`
		ConnsInactiveAt *string `json:"conns_inactive_at"`
		Connections     []struct {
			ID              string `json:"id"`
			ColoName        string `json:"colo_name"`
			OriginIP        string `json:"origin_ip"`
			ClientVersion   string `json:"client_version"`
			OpenedAt        string `json:"opened_at"`
			IsPendingReconn bool   `json:"is_pending_reconnect"`
		} `json:"connections"`
	}
	if err := decode(raw, &tunnels); err != nil {
		writeError(w, http.StatusBadGateway, "解析 Tunnel 列表失败："+err.Error())
		return
	}

	views := make([]map[string]any, 0, len(tunnels))
	for _, t := range tunnels {
		// 连接明细，前端用来展示机房分布与每个连接的存活时长
		conns := make([]map[string]any, 0, len(t.Connections))
		oldest := ""
		for _, c := range t.Connections {
			conns = append(conns, map[string]any{
				"id":              c.ID,
				"coloName":        c.ColoName,
				"originIP":        c.OriginIP,
				"clientVersion":   c.ClientVersion,
				"openedAt":        c.OpenedAt,
				"pendingReconnect": c.IsPendingReconn,
			})
			// 最早开启的连接决定「已稳定运行多久」
			if c.OpenedAt != "" && (oldest == "" || c.OpenedAt < oldest) {
				oldest = c.OpenedAt
			}
		}

		item := map[string]any{
			"id":          t.ID,
			"name":        t.Name,
			"status":      t.Status,
			"tunType":     t.TunType,
			"configSrc":   t.ConfigSrc,
			"createdAt":   t.CreatedAt,
			"connections": len(t.Connections),
			"connList":    conns,
			"oldestConnAt": oldest,
		}
		if t.ConnsActiveAt != nil {
			item["connsActiveAt"] = *t.ConnsActiveAt
		}
		if t.ConnsInactiveAt != nil {
			item["connsInactiveAt"] = *t.ConnsInactiveAt
		}
		views = append(views, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"tunnels": views})
}

// handleTunnelConfig 读取某 Tunnel 的 ingress 配置。
func (s *Server) handleTunnelConfig(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}
	tunnelID := strings.TrimSpace(r.PathValue("id"))
	if tunnelID == "" {
		writeError(w, http.StatusBadRequest, "缺少 Tunnel ID")
		return
	}

	accountID, err := s.CF.ResolveAccountID(r.Context(), acc)
	if err != nil {
		s.fail(w, err)
		return
	}

	raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   "/accounts/" + accountID + "/cfd_tunnel/" + tunnelID + "/configurations",
	})
	if err != nil {
		s.fail(w, err)
		return
	}

	var cfg struct {
		Source string          `json:"source"`
		Config json.RawMessage `json:"config"`
	}
	if err := decode(raw, &cfg); err != nil {
		writeError(w, http.StatusBadGateway, "解析 Tunnel 配置失败："+err.Error())
		return
	}

	// local 模式的配置在机器本地的 config.yml 里，服务端看不到规则内容
	if cfg.Source == "local" {
		writeJSON(w, http.StatusOK, map[string]any{
			"source": "local",
			"note":   "该 Tunnel 使用本地配置（config.yml），服务端无法读取其 ingress 规则",
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"source": cfg.Source,
		"config": cfg.Config,
	})
}

// handleAbuseReports 查询滥用举报。
func (s *Server) handleAbuseReports(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	action := r.URL.Query().Get("action")
	if action == "" {
		action = "received"
	}
	if !contains(validAbuseActions, action) {
		writeError(w, http.StatusBadRequest, "action 只能是 received 或 submitted")
		return
	}

	accountID, err := s.CF.ResolveAccountID(r.Context(), acc)
	if err != nil {
		s.fail(w, err)
		return
	}

	if action == "submitted" {
		raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
			Method: http.MethodGet,
			Path:   "/accounts/" + accountID + "/abuse-reports/submitted",
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		var payload struct {
			Reports []map[string]any `json:"reports"`
		}
		if err := decode(raw, &payload); err != nil {
			writeError(w, http.StatusBadGateway, "解析举报列表失败："+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"submitted": payload.Reports, "action": action})
		return
	}

	query := url.Values{}

	if status := strings.TrimSpace(r.URL.Query().Get("status")); status != "" {
		if !contains(validAbuseStatus, status) {
			writeError(w, http.StatusBadRequest, "status 只能是 accepted 或 in_review")
			return
		}
		query.Set("status", status)
	}
	if typ := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("type"))); typ != "" {
		if !contains(validAbuseTypes, typ) {
			writeError(w, http.StatusBadRequest, "type 不是合法的举报类型")
			return
		}
		query.Set("type", typ)
	}
	// 处置状态：这是能拉到「已结案」举报的关键参数。
	// pending 待生效 / active 生效中 / in_review 复议中 / cancelled 已取消 / removed 已撤销
	if ms := strings.TrimSpace(r.URL.Query().Get("mitigation_status")); ms != "" {
		if !contains(validMitigationStatus, ms) {
			writeError(w, http.StatusBadRequest,
				"mitigation_status 只能是 pending、active、in_review、cancelled 或 removed")
			return
		}
		query.Set("mitigation_status", ms)
	}
	// 是否包含处于「通知与下架等待期」的报告
	if pn := strings.TrimSpace(r.URL.Query().Get("pending_notice")); pn != "" {
		if pn != "true" && pn != "false" {
			writeError(w, http.StatusBadRequest, "pending_notice 只能是 true 或 false")
			return
		}
		query.Set("pending_notice", pn)
	}
	// 按域名过滤
	if domain := strings.TrimSpace(r.URL.Query().Get("domain")); domain != "" {
		query.Set("domain", domain)
	}
	// 自由文本搜索：命中举报 ID 前缀或域名
	if search := strings.TrimSpace(r.URL.Query().Get("search")); search != "" {
		if len([]rune(search)) > 255 {
			writeError(w, http.StatusBadRequest, "search 不能超过 255 个字符")
			return
		}
		query.Set("search", search)
	}
	// 时间范围。Cloudflare 只接受 RFC3339；前端传 YYYY-MM-DD 时这里补齐。
	if after := strings.TrimSpace(r.URL.Query().Get("created_after")); after != "" {
		normalized, err := normalizeRFC3339(after, false)
		if err != nil {
			writeError(w, http.StatusBadRequest, "created_after 格式应为 RFC3339 或 YYYY-MM-DD")
			return
		}
		query.Set("created_after", normalized)
	}
	if before := strings.TrimSpace(r.URL.Query().Get("created_before")); before != "" {
		// 「截止到某天」应包含当天，所以补到 23:59:59
		normalized, err := normalizeRFC3339(before, true)
		if err != nil {
			writeError(w, http.StatusBadRequest, "created_before 格式应为 RFC3339 或 YYYY-MM-DD")
			return
		}
		query.Set("created_before", normalized)
	}
	// 排序：字段 + 方向，字段须在白名单内（Cloudflare 对非法字段静默忽略，这里提前拦下）
	if sortBy := strings.TrimSpace(r.URL.Query().Get("sort")); sortBy != "" {
		if !validAbuseSort(sortBy) {
			writeError(w, http.StatusBadRequest,
				"sort 只能是 id、cdate、domain、type、status 之一，可选后接 ASC 或 DESC")
			return
		}
		query.Set("sort", sortBy)
	}
	// 分页
	if page := strings.TrimSpace(r.URL.Query().Get("page")); page != "" {
		if !isPositiveInt(page) {
			writeError(w, http.StatusBadRequest, "page 必须是正整数")
			return
		}
		query.Set("page", page)
	}
	// 每页条数上限 100，避免一次拉太多
	perPage := "50"
	if raw := strings.TrimSpace(r.URL.Query().Get("per_page")); raw != "" {
		if !isPositiveInt(raw) {
			writeError(w, http.StatusBadRequest, "per_page 必须是正整数")
			return
		}
		if n, err := atoiSafe(raw); err == nil {
			if n > 100 {
				n = 100
			}
			perPage = strconv.Itoa(n)
		}
	}
	query.Set("per_page", perPage)

	raw, info, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   "/accounts/" + accountID + "/abuse-reports",
		Query:  query,
	})
	if err != nil {
		s.fail(w, err)
		return
	}

	// 接口在没有举报时返回 reports: null，需要与查询失败区分
	var payload struct {
		Reports []map[string]any `json:"reports"`
	}
	if err := decode(raw, &payload); err != nil {
		writeError(w, http.StatusBadGateway, "解析举报列表失败："+err.Error())
		return
	}

	page, perPageNum, total := 1, 0, 0
	if info != nil {
		page = info.Page
		perPageNum = info.PerPage
		total = info.TotalCount
	}
	if perPageNum == 0 {
		if n, err := atoiSafe(perPage); err == nil {
			perPageNum = n
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"action":  "received",
		"reports": payload.Reports,
		"empty":   payload.Reports == nil,
		// 分页信息让前端能翻页与显示总数
		"page":     page,
		"perPage":  perPageNum,
		"total":    total,
	})
}

func contains(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

// normalizeRFC3339 把 YYYY-MM-DD 或 RFC3339 归一化成 RFC3339。
// endOfDay=true 时把纯日期补到当天 23:59:59，让「截止某天」包含当天。
func normalizeRFC3339(v string, endOfDay bool) (string, error) {
	v = strings.TrimSpace(v)
	// 纯日期
	if len(v) == 10 {
		if _, err := time.Parse("2006-01-02", v); err != nil {
			return "", err
		}
		if endOfDay {
			return v + "T23:59:59Z", nil
		}
		return v + "T00:00:00Z", nil
	}
	// 完整 RFC3339
	if _, err := time.Parse(time.RFC3339, v); err != nil {
		return "", err
	}
	return v, nil
}

// validAbuseSort 校验排序表达式：字段 + 可选方向。
func validAbuseSort(v string) bool {
	parts := strings.Fields(v)
	if len(parts) == 0 || len(parts) > 2 {
		return false
	}
	fields := []string{"id", "cdate", "domain", "type", "status"}
	if !contains(fields, parts[0]) {
		return false
	}
	if len(parts) == 2 {
		dir := strings.ToUpper(parts[1])
		if dir != "ASC" && dir != "DESC" {
			return false
		}
	}
	return true
}

// isPositiveInt 判断字符串是否是正整数。
func isPositiveInt(v string) bool {
	if v == "" {
		return false
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return false
		}
	}
	return v != "0"
}
