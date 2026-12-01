package mcp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// 管理器本地快照工具（cf_mgr_*）。
//
// 与 cf_* 系列的分工：
//   cf_*     直连 Cloudflare API，拿到的是「此刻真实状态」，慢且消耗配额
//   cf_mgr_* 只读管理器自己的 SQLite 快照，不打任何 API，毫秒级返回
//
// 这些工具的价值在于「不需要网络也能回答：上次巡检看到什么」，
// 而代价是数据可能过期——因此每条结果都带快照时间与新鲜度，
// 描述里也统一注明数据来源，避免模型把旧快照当成实时状态。

// SnapshotStore 是管理器本地快照的只读能力。
//
// 单独定义而不并入 AccountStore：既有实现（含测试桩）只需要「列出账户」，
// 把它们全部绑上快照方法会让「只读账户」的替身无法使用。
// 快照类工具遇到不支持的实现时给出明确提示，而不是静默返回空结果。
type SnapshotStore interface {
	LoadSummaries() (map[string]accounts.SummarySnapshot, error)
	DiffLatestSnapshot(accountID string) (*accounts.SnapshotDiff, error)
	ListSnapshotHistory(accountID string, limit int) ([]accounts.HistorySnapshot, error)
	LoadAbuseSnapshotsFlat() ([]accounts.AbuseSnapshot, error)
}

// snapshots 取出快照能力，不支持时返回带指引的错误。
func (s *Server) snapshots() (SnapshotStore, error) {
	if ss, ok := s.Accounts.(SnapshotStore); ok {
		return ss, nil
	}
	return nil, fmt.Errorf("当前账户存储不支持读取管理器本地快照（需要 SQLite 存储）")
}

// 快照类工具的共用参数描述。
var (
	// accountFilterParam 与 accountParam 的区别：这里的账户是「过滤条件」，
	// 省略表示全部账户，因此不能复用「多账户时必须指定」的那份描述。
	accountFilterParam = map[string]any{
		"type":        "string",
		"description": "账户名称（或 account_id）。省略表示全部账户。",
	}
	daysParam = map[string]any{
		"type":        "number",
		"description": "回看天数，默认 30，上限 365。",
	}
	sinceParam = map[string]any{
		"type":        "string",
		"description": "只看该时间之后发生的告警，可选。支持相对时长（24h、7d、2w）或 RFC3339 绝对时间。",
	}
)

// mgrTools 返回管理器本地快照类工具的定义。
//
// 单独一个方法而不是全部塞进 tools()：这类工具的共性（只读本地、不打 API）
// 需要在描述里统一体现，集中在一处更容易保持一致。
func (s *Server) mgrTools() []toolDefinition {
	return []toolDefinition{
		{
			Name: "cf_mgr_snapshot_summary",
			Description: "读取管理器本地快照里各账户最近一次巡检摘要（域名数、Tunnel 健康数、举报数、账户是否可达、与上一次相比的变化）。" +
				"数据来源：管理器本地快照，非实时 API。响应包含快照时间与距今分钟数，据此判断数据新鲜度。" +
				"需要「此刻真实状态」请改用 cf_tunnels / cf_abuse_reports。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"account": accountFilterParam,
				},
			},
		},
		{
			Name: "cf_mgr_alerts",
			Description: "列出管理器本地快照推导出的当前告警（账户失联、Tunnel 有实例离线、举报已被认定/新收到举报）。" +
				"数据来源：管理器本地快照，非实时 API。" +
				"注意：Web 服务的实时告警中心保存在进程内存里，MCP 是独立进程无法读取；本工具用同一套判定标准从持久化快照重建等价视图，" +
				"因此「刚发生、尚未巡检」的变化不会出现在这里。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"account": accountFilterParam,
					"since":   sinceParam,
				},
			},
		},
		{
			Name: "cf_mgr_abuse_timeline",
			Description: "从管理器本地快照还原举报历史时间线：按天给出各账户的举报计数、域名数、Tunnel 健康数变化，并列出仍在生效的举报明细。" +
				"数据来源：管理器本地快照，非实时 API。" +
				"说明：举报快照表只保留「当前仍存在」的记录，历史状态变迁未落库，因此时间线是按天聚合的快照计数，不是逐条状态流转。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"account": accountFilterParam,
					"days":    daysParam,
				},
			},
		},
		// 账户搜索定义单独放在 find_account.go：它与上述三个工具的数据来源
		// 相同但用途独立（定位账户 vs 汇报状态），单独成文件更容易维护
		findAccountTool(),
	}
}

// ─── 摘要工具 ────────────────────────────────────────────

// summaryPayload 是 account_summaries.payload 的结构镜像。
//
// 与 httpapi.accountSummaryView 同构，但刻意只取需要的字段：
// 这里是跨包读取历史 payload，字段缺失必须降级为零值，
// 不能因为旧版本少个别字段就整个解析失败。
type summaryPayload struct {
	ZoneCount        int      `json:"zoneCount"`
	Zones            []string `json:"zones"`
	TunnelCount      int      `json:"tunnelCount"`
	HealthyTunnels   int      `json:"healthyTunnels"`
	AbuseReportCount int      `json:"abuseReportCount"`
	AbuseHasPending  bool     `json:"abuseHasPending"`
	Reachable        bool     `json:"reachable"`
	ReachErr         string   `json:"reachErr"`
	ZoneError        string   `json:"zoneError"`
	TunnelError      string   `json:"tunnelError"`
	AbuseError       string   `json:"abuseError"`
}

// mgrSnapshotRow 是摘要工具输出的单账户一行。
type mgrSnapshotRow struct {
	Name      string `json:"name"`
	AccountID string `json:"accountId,omitempty"`
	// HasSnapshot 为 false 表示该账户还没有任何快照
	HasSnapshot bool   `json:"hasSnapshot"`
	SnapshotAt  string `json:"snapshotAt,omitempty"`
	// AgeMinutes 是快照至今的分钟数，负数无法判断时给 -1
	AgeMinutes int  `json:"ageMinutes,omitempty"`
	OK         bool `json:"ok,omitempty"`
	Reachable  bool `json:"reachable"`

	ZoneCount        int      `json:"zoneCount"`
	Zones            []string `json:"zones,omitempty"`
	TunnelCount      int      `json:"tunnelCount"`
	HealthyTunnels   int      `json:"healthyTunnels"`
	AbuseReportCount int      `json:"abuseReportCount"`
	AbuseHasPending  bool     `json:"abuseHasPending,omitempty"`

	// Errors 只在某个数据源失败时出现，避免 0 与「查询失败」混淆
	Errors map[string]string `json:"errors,omitempty"`
	// Diff 是与上一次快照的对比结果，首次抓取的账户没有
	Diff *accounts.SnapshotDiff `json:"diff,omitempty"`
}

// mgrSummaryTotals 是摘要工具的合计数字。
type mgrSummaryTotals struct {
	Accounts       int `json:"accounts"`
	WithSnapshot   int `json:"withSnapshot"`
	Unreachable    int `json:"unreachable"`
	Zones          int `json:"zones"`
	Tunnels        int `json:"tunnels"`
	HealthyTunnels int `json:"healthyTunnels"`
	AbuseReports   int `json:"abuseReports"`
	PendingAbuse   int `json:"abuseHasPending"`
}

// mgrSummaryResult 是摘要工具的完整响应。
type mgrSummaryResult struct {
	Source string `json:"source"`
	// GeneratedAt 是本次读取的本地时间，配合各行的 snapshotAt 计算新鲜度
	GeneratedAt string           `json:"generatedAt"`
	Totals      mgrSummaryTotals `json:"totals"`
	Accounts    []mgrSnapshotRow `json:"accounts"`
	Note        string           `json:"note,omitempty"`
}

// toolMgrSnapshotSummary 读取各账户最近一次巡检摘要。
func (s *Server) toolMgrSnapshotSummary(args map[string]any) toolCallResult {
	store, err := s.snapshots()
	if err != nil {
		return errorResult(err)
	}
	list, err := s.Accounts.Load()
	if err != nil {
		return errorResult(fmt.Errorf("%w\n请检查数据目录与 CF_DB_PATH 环境变量", err))
	}
	if len(list) == 0 {
		return textResult("账户数据库中没有任何账户。")
	}

	only, err := mgrAccountFilter(list, argString(args, "account"))
	if err != nil {
		return errorResult(err)
	}

	summaries, err := store.LoadSummaries()
	if err != nil {
		return errorResult(fmt.Errorf("读取本地摘要快照失败：%w", err))
	}
	if len(summaries) == 0 {
		return textResult(fmt.Sprintf(
			"管理器本地还没有任何账户摘要快照（数据库：%s）。\n"+
				"快照由 Web 服务的后台巡检或手动刷新写入；请先启动 Web 面板并完成一次巡检，再来查询。",
			s.Accounts.Path()))
	}

	now := time.Now()
	rows := make([]mgrSnapshotRow, 0, len(list))
	totals := mgrSummaryTotals{}
	var missing []string

	for _, acc := range list {
		if only != nil && !only[acc.Name] {
			continue
		}
		totals.Accounts++

		snap, ok := mgrFindSummary(summaries, acc)
		if !ok {
			missing = append(missing, acc.Name)
			rows = append(rows, mgrSnapshotRow{Name: acc.Name, AccountID: acc.AccountID})
			continue
		}

		payload := mgrParseSummaryPayload(snap.Payload)
		row := mgrSnapshotRow{
			Name:             acc.Name,
			AccountID:        acc.AccountID,
			HasSnapshot:      true,
			SnapshotAt:       snap.FetchedAt,
			AgeMinutes:       mgrAgeMinutes(snap.FetchedAt, now),
			OK:               snap.OK,
			Reachable:        payload.Reachable,
			ZoneCount:        payload.ZoneCount,
			Zones:            payload.Zones,
			TunnelCount:      payload.TunnelCount,
			HealthyTunnels:   payload.HealthyTunnels,
			AbuseReportCount: payload.AbuseReportCount,
			AbuseHasPending:  payload.AbuseHasPending,
			Errors:           mgrPayloadErrors(payload),
		}
		// 与上一次历史快照的差异直接用 accounts 包的实现：
		// 「怎么算变化」是业务口径，重复实现迟早会跟 Web 端分叉。
		if id := strings.TrimSpace(acc.AccountID); id != "" {
			if diff, dErr := store.DiffLatestSnapshot(id); dErr == nil && diff != nil {
				row.Diff = diff
			}
		}
		rows = append(rows, row)

		totals.WithSnapshot++
		totals.Zones += payload.ZoneCount
		totals.Tunnels += payload.TunnelCount
		totals.HealthyTunnels += payload.HealthyTunnels
		totals.AbuseReports += payload.AbuseReportCount
		if payload.AbuseHasPending {
			totals.PendingAbuse++
		}
		if !payload.Reachable {
			totals.Unreachable++
		}
	}

	if len(rows) == 0 {
		return textResult(fmt.Sprintf("没有匹配的账户「%s」。", argString(args, "account")))
	}

	result := mgrSummaryResult{
		Source:      "管理器本地快照（非实时 API）",
		GeneratedAt: now.UTC().Format(time.RFC3339),
		Totals:      totals,
		Accounts:    rows,
	}
	if len(missing) > 0 {
		result.Note = "以下账户还没有快照，需在 Web 面板完成一次巡检后才会出现：" + strings.Join(missing, "、")
	}

	text, err := marshalContent(result)
	if err != nil {
		return errorResult(err)
	}
	return textResult(truncate(text, maxOutput))
}

// mgrFindSummary 在摘要表里定位某账户的快照。
//
// 优先按 account_id（改名不失联），退化时按名称匹配：
// 早期版本的快照以名称为主键，老库迁移后仍可能有只对得上名字的行。
func mgrFindSummary(m map[string]accounts.SummarySnapshot, acc accounts.Account) (accounts.SummarySnapshot, bool) {
	if id := strings.TrimSpace(acc.AccountID); id != "" {
		if snap, ok := m[id]; ok {
			return snap, true
		}
	}
	for _, snap := range m {
		if strings.EqualFold(snap.Name, acc.Name) {
			return snap, true
		}
	}
	return accounts.SummarySnapshot{}, false
}

// mgrParseSummaryPayload 宽松解析摘要 payload，失败时返回零值。
func mgrParseSummaryPayload(raw []byte) summaryPayload {
	var p summaryPayload
	if len(raw) == 0 {
		return p
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return summaryPayload{}
	}
	return p
}

// mgrPayloadErrors 把各数据源的错误合并成一map，全成功时返回 nil。
func mgrPayloadErrors(p summaryPayload) map[string]string {
	out := map[string]string{}
	if p.ReachErr != "" {
		out["account"] = p.ReachErr
	}
	if p.ZoneError != "" {
		out["zones"] = p.ZoneError
	}
	if p.TunnelError != "" {
		out["tunnels"] = p.TunnelError
	}
	if p.AbuseError != "" {
		out["abuse"] = p.AbuseError
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// mgrAgeMinutes 返回时间戳至今的分钟数；解析失败返回 -1。
func mgrAgeMinutes(at string, now time.Time) int {
	t, ok := mgrParseTime(at)
	if !ok {
		return -1
	}
	minutes := int(now.Sub(t).Minutes())
	if minutes < 0 {
		// 时钟回拨时不显示「-3 分钟前」这种费解的数字
		return 0
	}
	return minutes
}

// ─── 告警工具 ────────────────────────────────────────────

// mgrAlert 是一条由本地快照推导出的告警。
//
// Kind 与 Level 沿用 httpapi 告警中心的取值口径
// （abuse_new / abuse_accepted / tunnel_down / account_unreachable、
// critical / warning / info），这样同一个现象在 MCP 与 Web 界面里的措辞一致。
type mgrAlert struct {
	Account string `json:"account"`
	Kind    string `json:"kind"`
	Level   string `json:"level"`
	Title   string `json:"title"`
	Detail  string `json:"detail,omitempty"`
	Subject string `json:"subject,omitempty"`
	// At 是这条现象的「起点」：失联/Tunnel 用快照时间，举报用首次发现时间
	At string `json:"at,omitempty"`
}

// mgrAlertsResult 是告警工具的完整响应。
type mgrAlertsResult struct {
	Source      string         `json:"source"`
	GeneratedAt string         `json:"generatedAt"`
	Window      string         `json:"window,omitempty"`
	Total       int            `json:"total"`
	Counts      map[string]int `json:"counts"`
	Alerts      []mgrAlert     `json:"alerts"`
	Note        string         `json:"note,omitempty"`
}

// toolMgrAlerts 用同一套判定标准从持久化快照重建告警视图。
func (s *Server) toolMgrAlerts(args map[string]any) toolCallResult {
	store, err := s.snapshots()
	if err != nil {
		return errorResult(err)
	}
	list, err := s.Accounts.Load()
	if err != nil {
		return errorResult(fmt.Errorf("%w\n请检查数据目录与 CF_DB_PATH 环境变量", err))
	}
	if len(list) == 0 {
		return textResult("账户数据库中没有任何账户。")
	}

	only, err := mgrAccountFilter(list, argString(args, "account"))
	if err != nil {
		return errorResult(err)
	}

	now := time.Now()
	since, hasSince, err := mgrParseSince(argString(args, "since"), now)
	if err != nil {
		return errorResult(err)
	}

	summaries, err := store.LoadSummaries()
	if err != nil {
		return errorResult(fmt.Errorf("读取本地摘要快照失败：%w", err))
	}
	abuseRows, err := store.LoadAbuseSnapshotsFlat()
	if err != nil {
		return errorResult(fmt.Errorf("读取举报快照失败：%w", err))
	}
	if len(summaries) == 0 && len(abuseRows) == 0 {
		return textResult(fmt.Sprintf(
			"管理器本地还没有任何快照数据（数据库：%s），因此无法推导告警。\n"+
				"请先启动 Web 面板并完成一次巡检。", s.Accounts.Path()))
	}

	alerts := make([]mgrAlert, 0, 16)
	// 账户名 -> 是否在筛选范围内。以名称为键：快照表的冗余列就是名称，
	// 而 account_id 可能为空（用户级 token 的账户）。
	inScope := func(name string) bool {
		return only == nil || only[name]
	}

	for _, acc := range list {
		if !inScope(acc.Name) {
			continue
		}
		snap, ok := mgrFindSummary(summaries, acc)
		if !ok {
			continue
		}
		payload := mgrParseSummaryPayload(snap.Payload)

		// 账户失联：最需要立刻知道的一种，与告警中心的 account_unreachable 对应
		if !payload.Reachable {
			alerts = append(alerts, mgrAlert{
				Account: acc.Name,
				Kind:    "account_unreachable",
				Level:   "critical",
				Title:   acc.Name + " 账户失联",
				Detail:  payload.ReachErr,
				At:      snap.FetchedAt,
			})
		}

		// Tunnel：快照里只有聚合数字（总数 / 健康数），
		// 具体是哪条隧道离线要看 cf_tunnels，这里如实说明而不臆测。
		if payload.TunnelCount > payload.HealthyTunnels {
			alerts = append(alerts, mgrAlert{
				Account: acc.Name,
				Kind:    "tunnel_down",
				Level:   "warning",
				Title:   fmt.Sprintf("%s：有 Tunnel 离线", acc.Name),
				Detail: fmt.Sprintf("共 %d 条 Tunnel，健康 %d 条（快照只记录聚合数量，具体是哪条请用 cf_tunnels 查看）",
					payload.TunnelCount, payload.HealthyTunnels),
				At: snap.FetchedAt,
			})
		}
	}

	// 举报：快照表里留存的每一条都代表「此刻仍然存在」，逐个转成告警。
	for _, r := range abuseRows {
		if !inScope(r.AccountName) {
			continue
		}
		kind, level := mgrAbuseAlertKind(r.Status, r.Type)
		at := r.FirstSeenAt
		if strings.TrimSpace(at) == "" {
			at = r.Created
		}
		detail := fmt.Sprintf("%s · %s · 举报单 %s",
			r.Domain, mgrAbuseTypeLabel(r.Type), r.ReportID)
		if r.Created != "" {
			detail += " · 举报时间 " + r.Created
		}
		alerts = append(alerts, mgrAlert{
			Account: r.AccountName,
			Kind:    kind,
			Level:   level,
			Title:   fmt.Sprintf("%s：%s", r.AccountName, mgrAbuseAlertTitle(kind, r.Status)),
			Detail:  detail,
			Subject: r.Domain,
			At:      at,
		})
	}

	// since 过滤：没有可解析时间的历史行在带窗口时一并丢弃，
	// 因为无法证明它落在窗口内。
	if hasSince {
		kept := alerts[:0]
		for _, a := range alerts {
			t, ok := mgrParseTime(a.At)
			if ok && !t.Before(since) {
				kept = append(kept, a)
			}
		}
		alerts = kept
	}

	if len(alerts) == 0 {
		if hasSince {
			return textResult(fmt.Sprintf("在 %s 之后的窗口内，本地快照没有发现需要关注的告警。",
				since.UTC().Format(time.RFC3339)))
		}
		return textResult("本地快照中没有发现需要关注的告警：账户均可达、Tunnel 全部健康、举报快照为空。")
	}

	// 时间倒序：最近发生的排在最前面，等级相同的情况下这更符合阅读顺序
	sort.SliceStable(alerts, func(i, j int) bool {
		ti, oki := mgrParseTime(alerts[i].At)
		tj, okj := mgrParseTime(alerts[j].At)
		if !oki || !okj {
			return oki && !okj
		}
		return ti.After(tj)
	})

	counts := map[string]int{"critical": 0, "warning": 0, "info": 0}
	for _, a := range alerts {
		counts[a.Level]++
	}

	result := mgrAlertsResult{
		Source:      "管理器本地快照（非实时 API）",
		GeneratedAt: now.UTC().Format(time.RFC3339),
		Total:       len(alerts),
		Counts:      counts,
		Alerts:      alerts,
		Note: "本列表由本地快照推导，与 Web 界面告警中心的区别是：告警中心保存的是" +
			"「本轮巡检相对上一轮的变化」，只存在于 Web 进程内存中；MCP 是独立进程，读不到它。",
	}
	if hasSince {
		result.Window = "自 " + since.UTC().Format(time.RFC3339) + " 起"
	}

	text, err := marshalContent(result)
	if err != nil {
		return errorResult(err)
	}
	return textResult(truncate(text, maxOutput))
}

// mgrAbuseAlertKind 把举报状态映射成告警类型与级别。
//
// 与 httpapi 的 abuseLevel 保持同一口径：
// 已认定一律 critical；未认定时按类型判断，钓鱼/紧急/威胁/儿童安全对处置时限敏感。
func mgrAbuseAlertKind(status, typ string) (kind, level string) {
	if strings.EqualFold(status, "accepted") {
		return "abuse_accepted", "critical"
	}
	switch strings.ToUpper(strings.TrimSpace(typ)) {
	case "PHISH", "EMER", "THREAT", "NCSEI":
		return "abuse_new", "critical"
	default:
		return "abuse_new", "warning"
	}
}

// mgrAbuseAlertTitle 返回告警标题的后半句。
func mgrAbuseAlertTitle(kind, status string) string {
	if kind == "abuse_accepted" {
		return "举报已被认定"
	}
	if strings.EqualFold(status, "in_review") {
		return "举报审核中"
	}
	return "存在未结案的滥用举报"
}

// mgrAbuseTypeLabel 把举报类型码翻译成可读中文。
//
// 与 httpapi.abuseTypeLabel 是同一张映射表，但无法复用：
// httpapi 依赖 mcp，反向 import 会形成循环。改动任一侧时请同步另一侧。
func mgrAbuseTypeLabel(t string) string {
	switch strings.ToUpper(strings.TrimSpace(t)) {
	case "PHISH":
		return "钓鱼"
	case "DMCA":
		return "版权（DMCA）"
	case "THREAT":
		return "威胁"
	case "TM":
		return "商标"
	case "EMER":
		return "紧急"
	case "REG_WHO":
		return "注册信息"
	case "NCSEI":
		return "儿童安全"
	case "NETWORK":
		return "网络滥用"
	case "GEN":
		return "一般"
	default:
		if strings.TrimSpace(t) == "" {
			return "未知类型"
		}
		return t
	}
}

// ─── 举报时间线工具 ──────────────────────────────────────

// mgrTimelinePoint 是时间线上的一个点（每个账户每天最多一个）。
type mgrTimelinePoint struct {
	// Date 是 UTC 自然日，便于跨账户横向比较
	Date             string `json:"date"`
	At               string `json:"at"`
	AbuseReportCount int    `json:"abuseReportCount"`
	ZoneCount        int    `json:"zoneCount"`
	TunnelCount      int    `json:"tunnelCount"`
	HealthyTunnels   int    `json:"healthyTunnels"`
	Reachable        bool   `json:"reachable"`
}

// mgrTimelineReport 是仍在生效的举报明细（时间线里的「事件」部分）。
type mgrTimelineReport struct {
	Account     string `json:"account"`
	ReportID    string `json:"reportId"`
	Domain      string `json:"domain"`
	Type        string `json:"type"`
	TypeLabel   string `json:"typeLabel"`
	Status      string `json:"status"`
	StatusLabel string `json:"statusLabel"`
	Created     string `json:"created,omitempty"`
	FirstSeenAt string `json:"firstSeenAt,omitempty"`
	SeenAt      string `json:"seenAt,omitempty"`
}

// mgrTimelineAccount 是单账户的时间线。
type mgrTimelineAccount struct {
	Name      string `json:"name"`
	AccountID string `json:"accountId,omitempty"`
	// DaysWithData 是窗口内实际有快照的天数，用于判断曲线是否可信
	DaysWithData int                 `json:"daysWithData"`
	Points       []mgrTimelinePoint  `json:"points"`
	Reports      []mgrTimelineReport `json:"reports,omitempty"`
	// Truncated 表示历史被服务端裁剪过，窗口内可能缺天
	Truncated bool `json:"truncated,omitempty"`
}

// mgrTimelineResult 是时间线工具的完整响应。
type mgrTimelineResult struct {
	Source      string               `json:"source"`
	GeneratedAt string               `json:"generatedAt"`
	Days        int                  `json:"days"`
	Accounts    []mgrTimelineAccount `json:"accounts"`
	Note        string               `json:"note,omitempty"`
}

// mgrTimelineHistoryLimit 是每账户最多回看的历史快照条数。
//
// Web 端为每个账户最多保留 200 条历史（见 httpapi.snapshotHistoryLimit），
// 这里取一个更大的上限：若服务端放宽裁剪策略，本工具不必同步修改；
// 若实际条数少于请求值，也只说明裁剪更严，不影响正确性。
const mgrTimelineHistoryLimit = 2000

// mgrMaxTimelineDays 是 days 参数上限。
//
// 上限的存在意义是「别让一次调用扫十年历史」：库里的历史本身有上限，
// 再往大取只会拉更多行而不会多出信息。
const mgrMaxTimelineDays = 365

// toolMgrAbuseTimeline 从本地快照还原举报时间线。
func (s *Server) toolMgrAbuseTimeline(args map[string]any) toolCallResult {
	store, err := s.snapshots()
	if err != nil {
		return errorResult(err)
	}
	list, err := s.Accounts.Load()
	if err != nil {
		return errorResult(fmt.Errorf("%w\n请检查数据目录与 CF_DB_PATH 环境变量", err))
	}
	if len(list) == 0 {
		return textResult("账户数据库中没有任何账户。")
	}

	only, err := mgrAccountFilter(list, argString(args, "account"))
	if err != nil {
		return errorResult(err)
	}

	days := argInt(args, "days", 30)
	if days <= 0 {
		days = 30
	}
	if days > mgrMaxTimelineDays {
		days = mgrMaxTimelineDays
	}

	now := time.Now()
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)

	abuseRows, err := store.LoadAbuseSnapshotsFlat()
	if err != nil {
		return errorResult(fmt.Errorf("读取举报快照失败：%w", err))
	}
	// 按账户名分组：快照表的冗余列就是名称，且 account_id 可能为空
	reportsByAccount := map[string][]mgrTimelineReport{}
	for _, r := range abuseRows {
		reportsByAccount[r.AccountName] = append(reportsByAccount[r.AccountName], mgrTimelineReport{
			Account:     r.AccountName,
			ReportID:    r.ReportID,
			Domain:      r.Domain,
			Type:        r.Type,
			TypeLabel:   mgrAbuseTypeLabel(r.Type),
			Status:      r.Status,
			StatusLabel: mgrAbuseStatusLabel(r.Status),
			Created:     r.Created,
			FirstSeenAt: r.FirstSeenAt,
			SeenAt:      r.SeenAt,
		})
	}

	accountsOut := make([]mgrTimelineAccount, 0, len(list))
	emptyAccounts := 0

	for _, acc := range list {
		if only != nil && !only[acc.Name] {
			continue
		}

		item := mgrTimelineAccount{Name: acc.Name, AccountID: acc.AccountID}

		// 时间线来自历史快照表：没有 account_id 的账户无法定位历史，
		// 如实留空并在 note 里说明，而不是拿名称去猜。
		if id := strings.TrimSpace(acc.AccountID); id != "" {
			history, hErr := store.ListSnapshotHistory(id, mgrTimelineHistoryLimit)
			if hErr == nil {
				points, truncated := mgrBuildTimelinePoints(history, cutoff)
				item.Points = points
				item.DaysWithData = len(points)
				item.Truncated = truncated
			}
		}
		if item.Points == nil {
			item.Points = []mgrTimelinePoint{}
		}

		// 举报明细只保留窗口内「发生或首次发现」的那些。
		// 更早的举报仍然存在，但放进来会把 30 天视图灌满历史旧账。
		for _, rep := range reportsByAccount[acc.Name] {
			if mgrReportInWindow(rep, cutoff) {
				item.Reports = append(item.Reports, rep)
			}
		}

		if len(item.Reports) == 0 && len(item.Points) == 0 {
			emptyAccounts++
		}
		accountsOut = append(accountsOut, item)
	}

	if len(accountsOut) == 0 {
		return textResult(fmt.Sprintf("没有匹配的账户「%s」。", argString(args, "account")))
	}
	if emptyAccounts == len(accountsOut) {
		return textResult(fmt.Sprintf(
			"过去 %d 天里，本地快照没有任何举报记录或历史快照。\n"+
				"可能是这段时间举报为空，也可能是 Web 服务未运行、巡检未产生新快照（数据库：%s）。",
			days, s.Accounts.Path()))
	}

	result := mgrTimelineResult{
		Source:      "管理器本地快照（非实时 API）",
		GeneratedAt: now.UTC().Format(time.RFC3339),
		Days:        days,
		Accounts:    accountsOut,
		Note: "两点口径说明：1) 举报快照表只保存「当前仍存在」的记录，历史状态变迁未落库，" +
			"因此曲线是每天的快照计数而非逐条状态流转；2) 历史快照按账户裁剪保留，天数越多越可能缺天。",
	}

	text, err := marshalContent(result)
	if err != nil {
		return errorResult(err)
	}
	return textResult(truncate(text, maxOutput))
}

// mgrBuildTimelinePoints 把历史快照压成「每天一个点」，按日期升序返回。
//
// 为什么按天聚合：默认 15 分钟一次巡检，一天就是 96 条，
// 直接平铺会让输出体积与可读性都失控；按天取当天最后一条既保留趋势，
// 也让不同巡检频率的数据可以横向比较。
func mgrBuildTimelinePoints(history []accounts.HistorySnapshot, cutoff time.Time) ([]mgrTimelinePoint, bool) {
	// history 是从新到旧，这里按日期取「最新的一条」
	byDate := map[string]mgrTimelinePoint{}
	truncated := false
	for _, h := range history {
		at, ok := mgrParseTime(h.FetchedAt)
		if !ok {
			// 时间解析不了就无法判断是否落在窗口内，丢弃
			continue
		}
		if at.Before(cutoff) {
			truncated = true
			continue
		}
		date := at.UTC().Format("2006-01-02")
		if _, exists := byDate[date]; exists {
			// 已按从新到旧遍历，先出现的就是当天最晚的一条
			continue
		}
		p := mgrParseSummaryPayload(h.Payload)
		byDate[date] = mgrTimelinePoint{
			Date:             date,
			At:               h.FetchedAt,
			AbuseReportCount: p.AbuseReportCount,
			ZoneCount:        p.ZoneCount,
			TunnelCount:      p.TunnelCount,
			HealthyTunnels:   p.HealthyTunnels,
			Reachable:        p.Reachable,
		}
	}

	dates := make([]string, 0, len(byDate))
	for d := range byDate {
		dates = append(dates, d)
	}
	sort.Strings(dates)

	out := make([]mgrTimelinePoint, 0, len(dates))
	for _, d := range dates {
		out = append(out, byDate[d])
	}
	return out, truncated
}

// mgrReportInWindow 判断一条举报是否落在回看窗口内。
//
// 口径是「举报发生时间优先，缺失时退化为首次发现时间」：
// 与我们何时开始巡检无关，用户关心的是投诉本身发生在什么时候。
func mgrReportInWindow(rep mgrTimelineReport, cutoff time.Time) bool {
	for _, raw := range []string{rep.Created, rep.FirstSeenAt, rep.SeenAt} {
		if t, ok := mgrParseTime(raw); ok {
			return !t.Before(cutoff)
		}
	}
	return false
}

// mgrAbuseStatusLabel 把举报状态码翻译成可读中文。
func mgrAbuseStatusLabel(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "accepted":
		return "已认定"
	case "in_review":
		return "审核中"
	case "rejected":
		return "已驳回"
	case "":
		return "未知"
	default:
		return status
	}
}

// ─── 公共辅助 ────────────────────────────────────────────

// mgrAccountFilter 把 account 参数解析成账户名集合。
//
// 返回 nil 表示「不过滤」（参数为空）。与 requireAccount 的差别很关键：
// 后者在多账户且未指定时直接报错，而这类只读工具应默认覆盖全部账户。
func mgrAccountFilter(list []accounts.Account, selector string) (map[string]bool, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return nil, nil
	}

	key := strings.ToLower(selector)
	for _, a := range list {
		if strings.ToLower(a.Name) == key {
			return map[string]bool{a.Name: true}, nil
		}
	}
	for _, a := range list {
		if a.AccountID != "" && strings.ToLower(a.AccountID) == key {
			return map[string]bool{a.Name: true}, nil
		}
	}

	names := make([]string, 0, len(list))
	for _, a := range list {
		names = append(names, a.Name)
	}
	return nil, fmt.Errorf("不存在账户「%s」。可用账户：%s", selector, strings.Join(names, "、"))
}

// mgrParseSince 解析 since 参数为窗口起点。
//
// 支持三种写法，覆盖实际使用中最自然的几种表达：
//
//	24h / 90m   相对时长（time.ParseDuration）
//	7d / 2w     相对天数/周数（ParseDuration 不支持，单独处理）
//	RFC3339 绝对时间，或只写日期 YYYY-MM-DD（按当天零点算）
func mgrParseSince(raw string, now time.Time) (time.Time, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false, nil
	}

	lower := strings.ToLower(raw)
	if n := len(lower); n > 1 {
		switch suffix := lower[n-1]; suffix {
		case 'd', 'w':
			if v, err := strconv.Atoi(lower[:n-1]); err == nil && v > 0 {
				unit := 24 * time.Hour
				if suffix == 'w' {
					unit = 7 * 24 * time.Hour
				}
				return now.Add(-time.Duration(v) * unit), true, nil
			}
		}
	}

	if d, err := time.ParseDuration(lower); err == nil && d > 0 {
		return now.Add(-d), true, nil
	}

	if t, ok := mgrParseTime(raw); ok {
		return t, true, nil
	}

	return time.Time{}, false, fmt.Errorf(
		"无法解析 since=%q：支持 24h / 7d / 2w 这类相对时长，或 RFC3339 绝对时间（如 2026-12-01T00:00:00Z）", raw)
}

// mgrParseTime 宽松解析时间字符串。
//
// 快照里的时间有两个来源：我们自己写的 RFC3339（无小数秒），
// 以及 Cloudflare 返回的 RFC3339Nano，因此两种都要认。
func mgrParseTime(v string) (time.Time, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05Z0700",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, v); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
