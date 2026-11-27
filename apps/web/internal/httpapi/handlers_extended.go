package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// 批量删除单次上限。设限是为了避免一次请求删掉整个域名的解析。
const maxBulkDeleteDNS = 200

// handleDNSBulkDelete 批量删除 DNS 记录。
//
// 逐条删除并回报每条结果，不采用「全成功或全回滚」：
// 删到一半失败时，用户需要知道哪几条真的删掉了，否则无从判断现状。
func (s *Server) handleDNSBulkDelete(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	zoneParam := strings.TrimSpace(r.URL.Query().Get("zone"))
	if zoneParam == "" {
		writeError(w, http.StatusBadRequest, "必须提供 zone 参数")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式不正确："+err.Error())
		return
	}

	if len(req.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "没有要删除的记录 ID")
		return
	}
	if len(req.IDs) > maxBulkDeleteDNS {
		writeError(w, http.StatusBadRequest,
			"单次最多删除 "+strconv.Itoa(maxBulkDeleteDNS)+" 条，请分批操作")
		return
	}

	zoneID, err := s.CF.ResolveZoneID(r.Context(), acc, zoneParam)
	if err != nil {
		s.fail(w, err)
		return
	}

	type itemResult struct {
		ID     string `json:"id"`
		OK     bool   `json:"ok"`
		Reason string `json:"reason,omitempty"`
	}

	results := make([]itemResult, 0, len(req.IDs))
	deleted := 0

	for _, id := range req.IDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		_, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
			Method: http.MethodDelete,
			Path:   "/zones/" + zoneID + "/dns_records/" + url.PathEscape(id),
		})
		if err != nil {
			results = append(results, itemResult{ID: id, OK: false, Reason: err.Error()})
			continue
		}
		results = append(results, itemResult{ID: id, OK: true})
		deleted++
	}

	// 记录集变了，清缓存
	zonesListCache.invalidatePrefix(acc.Name + "|")

	status := http.StatusOK
	if deleted == 0 {
		status = http.StatusUnprocessableEntity
	}
	writeJSON(w, status, map[string]any{
		"total":   len(req.IDs),
		"deleted": deleted,
		"results": results,
	})
}

// handleZoneAnalytics 用 GraphQL 拉取域名的流量趋势。
//
// 为什么不用 /analytics/dashboard：账户级 token（cfat_）调用它会返回
// 1016 错误，Cloudflare 要求改用 GraphQL。实测 GraphQL 对两种 token 都可用。
func (s *Server) handleZoneAnalytics(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	zoneParam := strings.TrimSpace(r.URL.Query().Get("zone"))
	if zoneParam == "" {
		writeError(w, http.StatusBadRequest, "必须提供 zone 参数")
		return
	}

	// 天数限制在 1~30：1 天用小时粒度，多天用日粒度
	days := 7
	if raw := r.URL.Query().Get("days"); raw != "" {
		if n, err := atoiSafe(raw); err == nil {
			if n < 1 {
				n = 1
			}
			if n > 30 {
				n = 30
			}
			days = n
		}
	}

	zoneID, err := s.CF.ResolveZoneID(r.Context(), acc, zoneParam)
	if err != nil {
		s.fail(w, err)
		return
	}

	cacheKey := acc.Name + "|analytics|" + zoneID + "|" + strconv.Itoa(days)
	if cached, err, hit := analyticsCache.get(cacheKey); hit {
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, cached)
		return
	}

	points, err := s.fetchZoneAnalytics(r, acc, zoneID, days)
	if err != nil {
		if !isTransientError(err) {
			analyticsCache.set(cacheKey, nil, err, ttlAnalytics)
		}
		s.fail(w, err)
		return
	}

	writeJSON(w, http.StatusOK, points)
	analyticsCache.set(cacheKey, points, nil, ttlAnalytics)
}

// analyticsPoint 是趋势图上的一个数据点。
type analyticsPoint struct {
	Date     string `json:"date"`
	Requests int    `json:"requests"`
	Bytes    int64  `json:"bytes"`
	Threats  int    `json:"threats"`
	// 缓存命中率（百分比），部分套餐才有数据，没有时为 -1
	CachedPercent float64 `json:"cachedPercent"`
}

// fetchZoneAnalytics 走 GraphQL 取数据。
func (s *Server) fetchZoneAnalytics(r *http.Request, acc accounts.Account, zoneID string, days int) ([]analyticsPoint, error) {
	// 1 天用小时维度，多天用天维度
	var query string
	if days == 1 {
		query = `query($zoneTag: string, $since: Date, $until: Date) {
  viewer {
    zones(filter: {zoneTag: $zoneTag}) {
      httpRequests1hGroups(limit: 24, filter: {date_geq: $since, date_leq: $until}, orderBy: [datetime_ASC]) {
        dimensions { datetime }
        sum { requests bytes threats }
        sum { cachedRequests }
      }
    }
  }
}`
	} else {
		query = `query($zoneTag: string, $since: Date, $until: Date) {
  viewer {
    zones(filter: {zoneTag: $zoneTag}) {
      httpRequests1dGroups(limit: 31, filter: {date_geq: $since, date_leq: $until}, orderBy: [date_ASC]) {
        dimensions { date }
        sum { requests bytes threats }
        sum { cachedRequests }
      }
    }
  }
}`
	}

	now := timeNowUTC()
	since := now.AddDate(0, 0, -days+1).Format("2006-01-02")
	until := now.Format("2006-01-02")

	raw, err := s.CF.DoGraphQL(r.Context(), acc, query, map[string]any{
		"zoneTag": zoneID,
		"since":   since,
		"until":   until,
	})
	if err != nil {
		return nil, err
	}

	// DoGraphQL 返回的是 data 部分，结构为 { viewer: { zones: [...] } }
	var payload struct {
		Viewer struct {
			Zones []struct {
				Daily  []graphQLGroup `json:"httpRequests1dGroups"`
				Hourly []graphQLGroup `json:"httpRequests1hGroups"`
			} `json:"zones"`
		} `json:"viewer"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, errGraphQL("解析响应失败：" + err.Error())
	}

	points := make([]analyticsPoint, 0, 31)
	for _, zone := range payload.Viewer.Zones {
		groups := zone.Daily
		if len(groups) == 0 {
			groups = zone.Hourly
		}
		for _, g := range groups {
			label := g.Dimensions.Date
			if label == "" {
				label = g.Dimensions.Datetime
			}
			p := analyticsPoint{
				Date:          label,
				Requests:      g.Sum.Requests,
				Bytes:         g.Sum.Bytes,
				Threats:       g.Sum.Threats,
				CachedPercent: -1,
			}
			if g.Sum.Requests > 0 {
				p.CachedPercent = float64(g.Sum.CachedRequests) / float64(g.Sum.Requests) * 100
			}
			points = append(points, p)
		}
	}

	sort.Slice(points, func(i, j int) bool { return points[i].Date < points[j].Date })
	return points, nil
}

// graphQLGroup 是 GraphQL 响应里的一组聚合数据。
type graphQLGroup struct {
	Dimensions struct {
		Date     string `json:"date"`
		Datetime string `json:"datetime"`
	} `json:"dimensions"`
	Sum struct {
		Requests      int   `json:"requests"`
		Bytes         int64 `json:"bytes"`
		Threats       int   `json:"threats"`
		CachedRequests int  `json:"cachedRequests"`
	} `json:"sum"`
}

// errGraphQL 表示 GraphQL 层返回的业务错误（HTTP 200 但 data.errors 非空）。
type errGraphQL string

func (e errGraphQL) Error() string { return "GraphQL 查询失败：" + string(e) }

// globalSearchResult 是全局搜索的一条结果。
type globalSearchResult struct {
	Account string `json:"account"`
	// 类型：zone / dns / tunnel
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Detail  string `json:"detail"`
	// DNS 记录需要的额外字段，便于前端直接跳转操作
	Zone      string `json:"zone,omitempty"`
	RecordID  string `json:"recordId,omitempty"`
	RecordType string `json:"recordType,omitempty"`
	TunnelID  string `json:"tunnelId,omitempty"`
	ZoneID    string `json:"zoneId,omitempty"`
}

// handleGlobalSearch 跨账户搜索域名、DNS 记录与 Tunnel。
//
// 每个账户的搜索并行执行，单个账户失败不影响其他账户。
// 结果按相关度粗排序：名称完全匹配 > 前缀匹配 > 包含匹配。
func (s *Server) handleGlobalSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeError(w, http.StatusBadRequest, "必须提供搜索词 q")
		return
	}
	if len([]rune(q)) < 2 {
		writeError(w, http.StatusBadRequest, "搜索词至少 2 个字符")
		return
	}

	// 可限制账户范围
	var only map[string]bool
	if raw := strings.TrimSpace(r.URL.Query().Get("accounts")); raw != "" {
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

	needle := strings.ToLower(q)

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		results []globalSearchResult
		errs    []string
	)

	for _, acc := range list {
		if only != nil && !only[acc.Name] {
			continue
		}
		wg.Add(1)
		go func(acc accounts.Account) {
			defer wg.Done()
			found, err := s.searchAccount(r, acc, needle)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, acc.Name+"："+err.Error())
				return
			}
			results = append(results, found...)
		}(acc)
	}
	wg.Wait()

	// 粗排序：完全匹配 > 前缀匹配 > 包含匹配；同档按名称长度
	rank := func(name string) int {
		lower := strings.ToLower(name)
		switch {
		case lower == needle:
			return 0
		case strings.HasPrefix(lower, needle):
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(results, func(i, j int) bool {
		ri, rj := rank(results[i].Name), rank(results[j].Name)
		if ri != rj {
			return ri < rj
		}
		return len(results[i].Name) < len(results[j].Name)
	})

	// 结果过多时截断，避免前端渲染压力
	const maxResults = 200
	truncated := false
	if len(results) > maxResults {
		results = results[:maxResults]
		truncated = true
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"query":     q,
		"total":     len(results),
		"truncated": truncated,
		"results":   results,
		"errors":    errs,
	})
}

// searchAccount 在单个账户内搜索三类资源。
func (s *Server) searchAccount(r *http.Request, acc accounts.Account, needle string) ([]globalSearchResult, error) {
	ctx := r.Context()
	var out []globalSearchResult

	// 域名
	zones, err := s.cachedZones(ctx, acc)
	if err != nil {
		return nil, err
	}

	matchedZones := make([]zoneSummary, 0, len(zones.Zones))
	for _, z := range zones.Zones {
		if strings.Contains(strings.ToLower(z.Name), needle) {
			out = append(out, globalSearchResult{
				Account: acc.Name,
				Kind:    "zone",
				Name:    z.Name,
				Detail:  "域名 · " + z.ID,
				Zone:    z.Name,
				ZoneID:  z.ID,
			})
			matchedZones = append(matchedZones, z)
		}
	}
	if len(out) >= 50 {
		return out, nil
	}

	// DNS 记录：只搜名称匹配的域名，避免对所有域名逐个拉记录
	for _, z := range matchedZones {
		if len(out) >= 80 {
			break
		}
		raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
			Method: http.MethodGet,
			Path:   "/zones/" + z.ID + "/dns_records",
			Query:  url.Values{"per_page": []string{"100"}},
		})
		if err != nil {
			continue // 单个域名失败不影响整体搜索
		}
		var records []struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Name    string `json:"name"`
			Content string `json:"content"`
		}
		if err := decode(raw, &records); err != nil {
			continue
		}
		for _, rec := range records {
			if strings.Contains(strings.ToLower(rec.Name), needle) ||
				strings.Contains(strings.ToLower(rec.Content), needle) {
				out = append(out, globalSearchResult{
					Account:    acc.Name,
					Kind:       "dns",
					Name:       rec.Name,
					Detail:     rec.Type + " → " + rec.Content,
					Zone:       z.Name,
					ZoneID:     z.ID,
					RecordID:   rec.ID,
					RecordType: rec.Type,
				})
				if len(out) >= 80 {
					break
				}
			}
		}
	}

	// Tunnel
	accountID := strings.TrimSpace(acc.AccountID)
	if accountID == "" {
		if resolved, err := s.CF.ResolveAccountID(ctx, acc); err == nil {
			accountID = resolved
		}
	}
	if accountID != "" {
		raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
			Method: http.MethodGet,
			Path:   "/accounts/" + accountID + "/cfd_tunnel",
			Query:  url.Values{"is_deleted": []string{"false"}},
		})
		if err == nil {
			var tunnels []struct {
				ID          string `json:"id"`
				Name        string `json:"name"`
				Status      string `json:"status"`
				Connections []struct {
					ID string `json:"id"`
				} `json:"connections"`
			}
			if decode(raw, &tunnels) == nil {
				for _, t := range tunnels {
					if strings.Contains(strings.ToLower(t.Name), needle) {
						out = append(out, globalSearchResult{
							Account:  acc.Name,
							Kind:     "tunnel",
							Name:     t.Name,
							Detail:   "Tunnel · " + t.Status,
							TunnelID: t.ID,
						})
					}
				}
			}
		}
	}

	return out, nil
}

// atoiSafe 是宽松的字符串转整数，失败时返回错误。
func atoiSafe(s string) (int, error) {
	n := 0
	if s == "" {
		return 0, errGraphQL("空字符串")
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, errGraphQL("非数字")
		}
		n = n*10 + int(c-'0')
		if n > 1_000_000 {
			return 0, errGraphQL("数值过大")
		}
	}
	return n, nil
}
