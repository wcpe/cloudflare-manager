package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// 侧边栏摘要最多返回多少个域名。超出的部分只给数量，
// 具体列表在 tooltip 里展示，避免一次拉太多把侧边栏拖慢。
const sidebarZonePreviewLimit = 6

// 侧边栏摘要：把「快速判断该切哪个账号」所需的信息一次给全。
//
// 每个数据源相互独立，任一失败不影响其他部分——用户至少还能看到
// 账户名、邮箱、备注和时间戳，不至于整个侧边栏空白。
type accountSummaryView struct {
	Name string `json:"name"`
	// 邮箱从 Cloudflare 账户名里解析（形如 "xxx@yyy's Account"）
	Email     string `json:"email,omitempty"`
	AccountID string `json:"accountId"`
	// 备注与 note 分开：note 记录来源，remark 记录用途
	Remark string `json:"remark,omitempty"`
	// 时间戳，前端用于展示「配置于 / 更新于 / 最近使用」
	CreatedAt  string `json:"createdAt,omitempty"`
	UpdatedAt  string `json:"updatedAt,omitempty"`
	LastUsedAt string `json:"lastUsedAt,omitempty"`

	// 域名：给出总数 + 前若干个名称，供侧边栏缩略与 tooltip 展开
	ZoneCount int      `json:"zoneCount"`
	Zones     []string `json:"zones"`
	ZonesMore int      `json:"zonesMore"`

	// 其他资源的计数，0 与「查询失败」区分开
	TunnelCount       int    `json:"tunnelCount"`
	HealthyTunnels    int    `json:"healthyTunnels"`
	AbuseReportCount  int    `json:"abuseReportCount"`
	AbuseHasPending   bool   `json:"abuseHasPending"`
	TunnelError       string `json:"tunnelError,omitempty"`
	ZoneError         string `json:"zoneError,omitempty"`
	AbuseError        string `json:"abuseError,omitempty"`
	// 账户 API 是否可用。token 失效时这里会给出原因
	Reachable bool   `json:"reachable"`
	ReachErr  string `json:"reachErr,omitempty"`
}

// handleAccountSummaries 为侧边栏并行汇总每个账户的关键信息。
//
// 注意：这个接口会为每个账户打多次 Cloudflare API，账户多时开销明显，
// 因此前端必须走缓存（30 秒 TTL），避免每次渲染都触发。
// handleAccountSummaries 返回侧边栏摘要。
//
// 两种模式：
//   - 默认（有持久化快照时）：立即返回本地快照，标上 fetchedAt；
//     过期与否由前端决定如何提示，不阻塞响应。
//   - ?refresh=true：重新去 Cloudflare 拉一遍并更新快照（较慢）。
//
// 为什么默认不主动拉：每个账户要打 4 次 API，6 个账户就是 24 次。
// 把它从「每次打开页面都跑」改成「读本地快照 + 后台按需刷新」，
// 打开页面就是毫秒级，Cloudflare 调用量也降下来。
//
// fresh=1 表示该条是本次实时拉取的；否则来自快照，
// 前端据此决定是否显示「数据可能已过期」的提示。
func (s *Server) handleAccountSummaries(w http.ResponseWriter, r *http.Request) {
	// 支持用 names=a,b,c 只查指定账户，便于增量刷新
	var only map[string]bool
	if raw := strings.TrimSpace(r.URL.Query().Get("names")); raw != "" {
		only = map[string]bool{}
		for _, n := range strings.Split(raw, ",") {
			if n = strings.TrimSpace(n); n != "" {
				only[n] = true
			}
		}
	}
	forceRefresh := r.URL.Query().Get("refresh") == "true"

	list, err := s.Store.Load()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// 先读快照，作为默认返回内容
	snapshots, _ := s.Store.LoadSummaries()

	type item struct {
		accountSummaryView
		// Fresh 表示本次是实时拉取，而非来自快照
		Fresh bool `json:"fresh"`
		// SnapshotAt 是快照生成时间；实时拉取时等于现在
		SnapshotAt string `json:"snapshotAt,omitempty"`
	}

	views := make([]item, 0, len(list))
	for _, acc := range list {
		if only != nil && !only[acc.Name] {
			continue
		}

		// 命中快照且未要求强制刷新 → 直接返回旧数据，毫秒级
		if !forceRefresh {
			if snap, ok := snapshots[acc.AccountID]; ok {
				var view accountSummaryView
				if err := json.Unmarshal(snap.Payload, &view); err == nil {
					views = append(views, item{
						accountSummaryView: view,
						Fresh:              false,
						SnapshotAt:         snap.FetchedAt,
					})
					continue
				}
				// 快照损坏（结构变更等）就当作没有，走实时拉取
			}
		}

		// 实时拉取并落快照 + 历史
		view := s.summarizeAccount(r, acc)
		at := s.persistSummary(acc, view, TriggerRefreshAuto)
		views = append(views, item{
			accountSummaryView: view,
			Fresh:              true,
			SnapshotAt:         at,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{"summaries": views})
}

// persistSummary 把摘要落到本地快照表，并追加到历史。
//
// 两张表都以 account_id 为关联键：账户改名后快照与历史依然对得上，
// 不会因为改名而丢失「和上次比」的基线。
func (s *Server) persistSummary(acc accounts.Account, view accountSummaryView, trigger string) string {
	payload, err := json.Marshal(view)
	if err != nil {
		return ""
	}
	at := time.Now().UTC().Format(time.RFC3339)
	complete := summaryComplete(view)

	_ = s.Store.SaveSummary(accounts.SummarySnapshot{
		AccountID: acc.AccountID,
		Name:      acc.Name,
		Payload:   payload,
		FetchedAt: at,
		OK:        complete,
	})

	// 历史写入失败不应影响主流程：最新快照已经可用，
	// 丢掉一次历史只是少一个对比点，不该让整个请求失败。
	_ = s.Store.AppendSnapshotHistory(accounts.HistorySnapshot{
		AccountID: acc.AccountID,
		Name:      acc.Name,
		Payload:   payload,
		FetchedAt: at,
		OK:        complete,
		Trigger:   trigger,
	}, snapshotHistoryLimit)

	return at
}

// summarizeAccount 汇总单个账户。所有失败都降级为字段里的错误说明。
//
// 所有 Cloudflare 调用都走带 TTL 的缓存：这些数据实时性要求不高，
// 频繁重拉只会浪费配额并拖慢侧边栏。缓存键统一用「账户名|资源」前缀，
// 便于账户变更时整体失效。
func (s *Server) summarizeAccount(r *http.Request, acc accounts.Account) accountSummaryView {
	ctx := r.Context()

	view := accountSummaryView{
		Name:       acc.Name,
		Email:      emailFromAccountName(acc.AccountID, acc.Name),
		AccountID:  acc.AccountID,
		Remark:     acc.Remark,
		CreatedAt:  acc.CreatedAt,
		UpdatedAt:  acc.UpdatedAt,
		LastUsedAt: acc.LastUsedAt,
		Zones:      []string{},
	}

	// 账户基本信息：几乎不变，缓存 10 分钟
	info, infoErr := s.cachedAccountInfo(ctx, acc)
	if infoErr != nil {
		view.Reachable = false
		view.ReachErr = infoErr.Error()
		// token 或 account_id 不可用时，后续查询大概率也失败，直接返回
		return view
	}
	view.Reachable = true
	if email := parseEmail(info.Name); email != "" {
		view.Email = email
	}

	// 域名：低频变化，缓存 2 分钟
	if zones, err := s.cachedZones(ctx, acc); err != nil {
		view.ZoneError = err.Error()
	} else {
		view.ZoneCount = len(zones.Zones)
		for i, z := range zones.Zones {
			if i >= sidebarZonePreviewLimit {
				break
			}
			view.Zones = append(view.Zones, z.Name)
		}
		if len(zones.Zones) > sidebarZonePreviewLimit {
			view.ZonesMore = len(zones.Zones) - sidebarZonePreviewLimit
		}
	}

	// accountID 已由 cachedAccountInfo 的路径保证可用（否则上面已 return）
	accountID := strings.TrimSpace(acc.AccountID)
	if accountID == "" {
		// 用户级 token 没有预置 account_id，需要现解析一次
		if resolved, err := s.CF.ResolveAccountID(ctx, acc); err == nil {
			accountID = resolved
		}
	}

	// Tunnel：连接状态会随 cloudflared 上下线变化，缓存 30 秒
	if tunnels, err := s.cachedTunnels(ctx, acc, accountID); err != nil {
		view.TunnelError = err.Error()
	} else {
		view.TunnelCount = tunnels.Total
		view.HealthyTunnels = tunnels.Healthy
	}

	// 举报：审核以天计，缓存 1 分钟
	if accountID != "" {
		if abuse, err := s.cachedAbuse(ctx, acc, accountID); err != nil {
			view.AbuseError = err.Error()
		} else {
			view.AbuseReportCount = abuse.Count
			view.AbuseHasPending = abuse.HasPending
		}
	}

	return view
}

// cachedAccountInfo 读取账户基本信息，带 10 分钟缓存。
// 失败也缓存：token 失效在 TTL 内重试不会有不同结果。
func (s *Server) cachedAccountInfo(ctx context.Context, acc accounts.Account) (accountInfoResult, error) {
	key := acc.Name + "|account"
	if v, err, ok := accountInfoCache.get(key); ok {
		return v, err
	}

	raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   "/accounts/" + acc.AccountID,
	})
	if err != nil {
		// 网络类错误不缓存，让下次请求有机会重试
		if isTransientError(err) {
			return accountInfoResult{}, err
		}
		accountInfoCache.set(key, accountInfoResult{}, err, ttlAccountInfo)
		return accountInfoResult{}, err
	}

	var info struct {
		Name string `json:"name"`
	}
	if err := decode(raw, &info); err != nil {
		// 解析失败通常是接口形态变了，缓存一会儿让界面稳定
		err = fmt.Errorf("解析账户信息失败：%w", err)
		accountInfoCache.set(key, accountInfoResult{}, err, ttlAccountInfo)
		return accountInfoResult{}, err
	}

	result := accountInfoResult{Name: info.Name}
	accountInfoCache.set(key, result, nil, ttlAccountInfo)
	return result, nil
}

// cachedZones 读取域名列表，带 2 分钟缓存。
func (s *Server) cachedZones(ctx context.Context, acc accounts.Account) (zonesResult, error) {
	key := acc.Name + "|zones"
	if v, err, ok := zonesCache.get(key); ok {
		return v, err
	}

	raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   "/zones",
	})
	if err != nil {
		if !isTransientError(err) {
			zonesCache.set(key, zonesResult{}, err, ttlZones)
		}
		return zonesResult{}, err
	}

	var zones []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := decode(raw, &zones); err != nil {
		err = fmt.Errorf("解析域名列表失败：%w", err)
		zonesCache.set(key, zonesResult{}, err, ttlZones)
		return zonesResult{}, err
	}

	result := zonesResult{Zones: make([]zoneSummary, 0, len(zones))}
	for _, z := range zones {
		result.Zones = append(result.Zones, zoneSummary{ID: z.ID, Name: z.Name})
	}
	zonesCache.set(key, result, nil, ttlZones)
	return result, nil
}

// cachedTunnels 统计 Tunnel 数量与健康数，带 30 秒缓存。
func (s *Server) cachedTunnels(ctx context.Context, acc accounts.Account, accountID string) (tunnelsResult, error) {
	if accountID == "" {
		return tunnelsResult{}, fmt.Errorf("账户缺少 account_id，无法查询 Tunnel")
	}
	key := acc.Name + "|tunnels"
	if v, err, ok := tunnelsCache.get(key); ok {
		return v, err
	}

	raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   "/accounts/" + accountID + "/cfd_tunnel",
		Query:  url.Values{"is_deleted": []string{"false"}},
	})
	if err != nil {
		if !isTransientError(err) {
			tunnelsCache.set(key, tunnelsResult{}, err, ttlTunnels)
		}
		return tunnelsResult{}, err
	}

	var tunnels []struct {
		Name        string `json:"name"`
		Status      string `json:"status"`
		CreatedAt   string `json:"created_at"`
		Connections []struct {
			ID string `json:"id"`
		} `json:"connections"`
	}
	if err := decode(raw, &tunnels); err != nil {
		err = fmt.Errorf("解析 Tunnel 列表失败：%w", err)
		tunnelsCache.set(key, tunnelsResult{}, err, ttlTunnels)
		return tunnelsResult{}, err
	}

	result := tunnelsResult{Total: len(tunnels), Items: make([]tunnelAlert, 0, len(tunnels))}
	for _, t := range tunnels {
		// 只有健康且有连接的才算真正在提供服务
		healthy := t.Status == "healthy" && len(t.Connections) > 0
		if healthy {
			result.Healthy++
		}
		result.Items = append(result.Items, tunnelAlert{
			Name:      t.Name,
			Status:    t.Status,
			Conns:     len(t.Connections),
			Healthy:   healthy,
			CreatedAt: t.CreatedAt,
		})
	}
	tunnelsCache.set(key, result, nil, ttlTunnels)
	return result, nil
}

// cachedAbuse 统计举报数量与是否有待处理，带 1 分钟缓存。
func (s *Server) cachedAbuse(ctx context.Context, acc accounts.Account, accountID string) (abuseResult, error) {
	key := acc.Name + "|abuse"
	if v, err, ok := abuseCache.get(key); ok {
		return v, err
	}

	raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   "/accounts/" + accountID + "/abuse-reports",
	})
	if err != nil {
		if !isTransientError(err) {
			abuseCache.set(key, abuseResult{}, err, ttlAbuse)
		}
		return abuseResult{}, err
	}

	var payload struct {
		Reports []struct {
			ID               string `json:"id"`
			Domain           string `json:"domain"`
			Type             string `json:"type"`
			Status           string `json:"status"`
			// Cloudflare 的举报时间是 cdate，不是 created。
			// 早期按 created 解析，字段永远是空——界面上表现为
			// 「举报时间」列整列是 —，很容易被误认为接口不返回时间。
			Cdate            string `json:"cdate"`
			HasPendingNotice bool   `json:"has_pending_notice"`
		} `json:"reports"`
	}
	if err := decode(raw, &payload); err != nil {
		err = fmt.Errorf("解析举报列表失败：%w", err)
		abuseCache.set(key, abuseResult{}, err, ttlAbuse)
		return abuseResult{}, err
	}

	result := abuseResult{
		Count:   len(payload.Reports),
		Reports: make([]abuseBrief, 0, len(payload.Reports)),
	}
	for _, rep := range payload.Reports {
		if rep.Status == "accepted" || rep.HasPendingNotice {
			result.HasPending = true
		}
		result.Reports = append(result.Reports, abuseBrief{
			ID:      rep.ID,
			Domain:  rep.Domain,
			Type:    rep.Type,
			Status:  rep.Status,
			Created: rep.Cdate,
		})
	}
	abuseCache.set(key, result, nil, ttlAbuse)
	return result, nil
}

// isTransientError 判断错误是否为「过一会儿再试可能成功」的类型。
// 网络超时、5xx 这类不该缓存；token 无效、权限不足则缓存起来避免反复打。
func isTransientError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *cfapi.Error
	if errors.As(err, &apiErr) {
		// 4xx 是确定性的（token 无效、无权限），可以缓存
		// 5xx 与网络错误则可能是瞬时故障
		return apiErr.Status >= 500 || apiErr.Status == 0
	}
	// 非 API 错误（网络层）视为瞬时
	return true
}

// parseEmail 从 Cloudflare 账户名中解析邮箱。
// 形如 "user@example.com's Account" → "user@example.com"。
func parseEmail(accountName string) string {
	name := strings.TrimSpace(accountName)
	// 去掉 " 's Account" 后缀（含直引号与弯引号两种写法）
	for _, suffix := range []string{"'s Account", "’s Account", "'s account", "’s account"} {
		if idx := strings.Index(name, suffix); idx > 0 {
			name = name[:idx]
			break
		}
	}
	if strings.Contains(name, "@") {
		return strings.TrimSpace(name)
	}
	return ""
}

// emailFromAccountName 在拿不到 Cloudflare 官方账户名时，退回到本地账户名推断。
func emailFromAccountName(accountID, fallback string) string {
	_ = accountID
	if strings.Contains(fallback, "@") {
		if email := parseEmail(fallback); email != "" {
			return email
		}
		return strings.TrimSpace(fallback)
	}
	return ""
}
