package httpapi

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 举报通告流。
//
// 这是首页的数据源：跨账户汇总所有已知举报，让用户一眼看清
// 「我管的这些账户有没有被投诉」。
//
// 数据直接来自数据库快照，不打 Cloudflare：
//   - 打开页面是高频操作，每次都拉全账户会很容易触发限流；
//   - 快照由后台巡检持续刷新，新鲜度由 seenAt 如实告知，
//     比「假装实时但很慢」更诚实。
//
// ---- 为什么按时间分层 ----
//
// 实际数据里最老的举报接近 100 天，而绝大多数在 30 天以外。
// 若首页平铺全部，用户第一眼看到的是几个月前的旧账，
// 真正需要关注的近期投诉反而被淹没。
//
// 因此分成三档，由「举报发生时间」决定（不是我们发现它的时间）：
//
//	recent   30 天内   —— 默认展开，这才是「最近发生了什么」
//	watching 30-90 天  —— 仍未结案的持续观察，折叠 + 计数
//	archive  90 天以上 —— 历史旧账，折叠 + 只给计数
//
// 用举报时间而非发现时间：发现时间取决于我们何时开始巡检，
// 新接入的账户会把一年前的旧举报都记成「今天发现」，
// 那会让 archive 永远是空的、recent 被灌满。

// 时间分层的边界。
const (
	feedRecentDays   = 30
	feedWatchingDays = 90
)

// feedItem 是通告流里的一条举报。
type feedItem struct {
	Account  string `json:"account"`
	ReportID string `json:"reportId"`
	Domain   string `json:"domain"`
	Type     string `json:"type"`
	// TypeLabel 是中文类型名，前端不必再维护一份映射
	TypeLabel string `json:"typeLabel"`
	Status    string `json:"status"`
	// StatusLabel 同理
	StatusLabel string `json:"statusLabel"`
	// Level 是紧急程度，由类型决定，与巡检告警口径一致
	Level string `json:"level"`
	// Created 是举报发生时间，也是分层的依据
	Created string `json:"created"`
	// FirstSeenAt 是我们第一次发现它的时间
	FirstSeenAt string `json:"firstSeenAt"`
	// SeenAt 是最近一次确认它仍存在的时间，用于显示数据新鲜度
	SeenAt string `json:"seenAt"`
	// AgeDays 是举报距今的天数，负数或缺失时为 -1（表示时间未知）
	AgeDays int `json:"ageDays"`
}

// feedLayer 是一个时间层。
type feedLayer struct {
	// Items 该层的明细。archive 层只给数量，不返回明细
	Items []feedItem `json:"items"`
	// Count 是该层的完整数量，不受 items 截断影响
	Count int `json:"count"`
	// 该层内仍处于「已认定」状态的数量，用于折叠时提示风险
	Accepted int `json:"accepted"`
	// Truncated 表示明细被 limit 截断
	Truncated bool `json:"truncated"`
}

// feedResponse 是通告流的完整响应。
type feedResponse struct {
	// Recent 是 30 天内的举报，默认展开
	Recent feedLayer `json:"recent"`
	// Watching 是 30-90 天，默认折叠
	Watching feedLayer `json:"watching"`
	// Archive 是 90 天以上，默认折叠且不返回明细
	Archive feedLayer `json:"archive"`
	// Summary 是全量统计
	Summary feedSummary `json:"summary"`
	// LastInspectAt 是最近一次成功巡检的时间（空表示还没跑过）
	LastInspectAt string `json:"lastInspectAt,omitempty"`
	// Inspecting 表示此刻是否有巡检在进行
	Inspecting bool `json:"inspecting"`
	// Paused 表示巡检未启动，前端据此提示而不是静默无提醒
	Paused bool `json:"paused"`
	// IntervalMinutes 是后台巡检周期（分钟），前端据此说明「多久自动检查一次」
	IntervalMinutes int `json:"intervalMinutes"`
}

// feedSummary 是通告流的汇总数字。
type feedSummary struct {
	// Total 是快照里的举报总数
	Total int `json:"total"`
	// Accepted 是已被认定（最严重）的数量
	Accepted int `json:"accepted"`
	// InReview 是审核中的数量
	InReview int `json:"inReview"`
	// Recent30 是 30 天内的数量，首页最该关心的数字
	Recent30 int `json:"recent30"`
	// NewToday 是「今天发生的举报」数量，按举报发生时间（created）算。
	//
	// 为什么不用「今天第一次发现」：
	// 首次全量落库会把所有存量举报的 first_seen_at 都写成当天，
	// 那个口径下数字等于总数，毫无信息量。
	// 「今天发生」才是用户真正想知道的——今天有没有人投诉我。
	//
	// 「今天」按服务所在机器的本地时区的自然日计算（00:00 起），
	// 不是滚动 24 小时：用户看日历，不是看秒表。
	NewToday int `json:"newToday"`
	// Today 是计算用的日期（YYYY-MM-DD，本地时区），
	// 让前端能确认统计的是哪一天，避免跨时区误解。
	Today string `json:"today"`
	// AccountCount 是有举报的账户数
	AccountCount int `json:"accountCount"`
}

// handleAbuseFeed 返回跨账户的举报通告流。
//
// 支持：
//
//	?limit=N       recent 与 watching 的明细条数上限（默认 100，上限 300）
//	?include=all   额外返回 archive 层的明细（默认不返回，避免无谓的数据量）
func (s *Server) handleAbuseFeed(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, convErr := strconv.Atoi(raw)
		if convErr != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "limit 必须是正整数")
			return
		}
		limit = n
		if limit > 300 {
			limit = 300
		}
	}
	// 历史层默认不展开明细：它只是「旧账有多少」的记账，
	// 没有必要为它传几百条数据到前端。
	includeArchive := strings.TrimSpace(r.URL.Query().Get("include")) == "all"

	hub := s.alertHub()

	rows, err := s.Store.LoadAbuseSnapshotsFlat()
	if err != nil {
		// 快照读不到不是致命错误：说明还没巡检过或数据库暂时不可用。
		// 返回空结构 + 说明，比 500 更有用。
		if s.Log != nil {
			s.Log.Warn("读取举报快照失败", "错误", err)
		}
		writeJSON(w, http.StatusOK, feedResponse{
			Recent:          feedLayer{Items: []feedItem{}},
			Watching:        feedLayer{Items: []feedItem{}},
			Archive:         feedLayer{Items: []feedItem{}},
			// 即使没有数据也要给出「今天」是哪天，
			// 前端据此刻画「今天 0 条」，而不是显示一个空日期。
			Summary:         feedSummary{Today: localDateString()},
			Inspecting:      hub.isInspecting(),
			Paused:          !hub.enabled(),
			IntervalMinutes: int(alertInterval / time.Minute),
		})
		return
	}

	now := time.Now().UTC()

	// 「今天」的边界按本地时区的自然日算，不是滚动 24 小时。
	// 用户看的是日历：凌晨 1 点看页面时，「今天」应当只有 1 小时的数据，
	// 而不是把昨天下午的也算进来。
	localNow := time.Now()
	todayStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(),
		0, 0, 0, 0, localNow.Location())
	todayEnd := todayStart.AddDate(0, 0, 1)

	summary := feedSummary{
		Total: len(rows),
		Today: todayStart.Format("2006-01-02"),
	}
	accountSet := map[string]struct{}{}
	var recent, watching, archive []feedItem

	for _, r := range rows {
		accountSet[r.AccountName] = struct{}{}
		switch r.Status {
		case "accepted":
			summary.Accepted++
		case "in_review":
			summary.InReview++
		}

		// 时间未知的记录归入 archive：无法判断它有多新时，
		// 宁可放在折叠区，也不要让它污染「最近」的视图。
		ageDays := -1
		layer := &archive
		if t, ok := parseFlexibleTime(r.Created); ok {
			ageDays = int(now.Sub(t).Hours() / 24)
			switch {
			case ageDays <= feedRecentDays:
				layer = &recent
				summary.Recent30++
			case ageDays <= feedWatchingDays:
				layer = &watching
			}

			// 「今天发生」的判定用举报时间，转成本地时区后比较。
			// 用 UTC 时间直接比会差 8 小时（本机 UTC+8），
			// 导致早上 8 点前发生的举报被算到「昨天」。
			lt := t.In(todayStart.Location())
			if !lt.Before(todayStart) && lt.Before(todayEnd) {
				summary.NewToday++
			}
		}

		level, _ := abuseLevel(abuseBrief{Type: r.Type, Status: r.Status})
		*layer = append(*layer, feedItem{
			Account:     r.AccountName,
			ReportID:    r.ReportID,
			Domain:      r.Domain,
			Type:        r.Type,
			TypeLabel:   abuseTypeLabel(r.Type),
			Status:      r.Status,
			StatusLabel: feedStatusLabel(r.Status),
			Level:       level,
			Created:     r.Created,
			FirstSeenAt: r.FirstSeenAt,
			SeenAt:      r.SeenAt,
			AgeDays:     ageDays,
		})
	}
	summary.AccountCount = len(accountSet)

	// 每层内部排序：先按紧急程度，再按时间倒序。
	// 「已认定」排最前，因为它通常意味着已经有处置动作。
	sortFeed := func(items []feedItem) {
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].Level != items[j].Level {
				return items[i].Level == severityCritical
			}
			return items[i].Created > items[j].Created
		})
	}
	sortFeed(recent)
	sortFeed(watching)
	sortFeed(archive)

	resp := feedResponse{
		Recent:          buildLayer(recent, limit),
		Watching:        buildLayer(watching, limit),
		Archive:         buildLayer(archive, 0), // 0 = 不返回明细
		Summary:         summary,
		Inspecting:      hub.isInspecting(),
		Paused:          !hub.enabled(),
		LastInspectAt:   hub.lastInspectTime(),
		IntervalMinutes: int(alertInterval / time.Minute),
	}
	if includeArchive {
		resp.Archive = buildLayer(archive, limit)
	}

	writeJSON(w, http.StatusOK, resp)
}

// buildLayer 把一个层的明细打包成响应结构。
//
// maxItems <= 0 表示不返回明细（只给计数），用于默认折叠的历史层。
func buildLayer(items []feedItem, maxItems int) feedLayer {
	layer := feedLayer{Count: len(items), Items: []feedItem{}}
	for _, it := range items {
		if it.Status == "accepted" {
			layer.Accepted++
		}
	}
	if maxItems <= 0 {
		return layer
	}
	if len(items) > maxItems {
		layer.Items = items[:maxItems]
		layer.Truncated = true
		return layer
	}
	// 无数据时保持空数组：直接赋 items（可能是 nil）会序列化成 null，
	// 前端就得为「空」多写一层判空。
	if len(items) > 0 {
		layer.Items = items
	}
	return layer
}

// feedStatusLabel 把举报状态转成中文。
//
// 与 AbusePanel 里的 statusLabel 保持一致，但后端也提供一份：
// 通告流是「一眼看懂」的场景，不该把英文代码丢给前端拼。
func feedStatusLabel(status string) string {
	switch status {
	case "accepted":
		return "已认定"
	case "in_review":
		return "审核中"
	case "denied":
		return "已驳回"
	case "pending":
		return "待处理"
	default:
		return status
	}
}

// localDateString 返回本地时区今天的日期（YYYY-MM-DD）。
//
// 抽成函数是为了让「今天的边界」只有一处定义：
// 统计时用它算边界，响应里也用它告诉前端统计的是哪一天，
// 两处若各算一遍，跨零点时会不一致。
func localDateString() string {
	return time.Now().Format("2006-01-02")
}

// parseFlexibleTime 尝试解析若干种时间表示。
//
// 统一在这里处理是因为快照里的时间来自 Cloudflare（RFC3339 带小数秒），
// 而我们自己写入的 first_seen_at 是 RFC3339 无小数秒。
func parseFlexibleTime(v string) (time.Time, bool) {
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

// handleInspectNow 立即巡检全部账户，供首页「立即检查」按钮使用。
//
// 与后台巡检的区别：它不分片，一次覆盖所有账户。
// 因此会明显打更多 Cloudflare 请求，只在用户主动触发时执行。
func (s *Server) handleInspectNow(w http.ResponseWriter, r *http.Request) {
	hub := s.alertHub()
	if !hub.beginInspect() {
		// 已有巡检在进行，不叠加
		writeError(w, http.StatusConflict, "已有巡检正在进行，请稍候")
		return
	}
	defer hub.endInspect()

	list, err := s.Store.Load()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取账户列表失败："+err.Error())
		return
	}

	// 与后台巡检用同一套差分逻辑，保证告警口径一致。
	prevAbuse, _ := s.Store.LoadAbuseSnapshots()

	probes := make([]accountProbe, 0, len(list))
	checked, failed := 0, 0
	for _, acc := range list {
		if r.Context().Err() != nil {
			break
		}
		probe := s.probeAccount(r.Context(), acc)
		probes = append(probes, probe)
		if probe.Reachable {
			checked++
		} else {
			failed++
		}
		s.persistSummary(acc, probe.toSummaryView(), TriggerRefreshManual)
		// 失联或查询失败时不写快照，否则会清空基线导致恢复后误报
		if probe.Reachable && probe.ReportsErr == "" {
			s.persistAbuseSnapshot(acc.AccountID, acc.Name, probe.Reports, prevAbuse[acc.AccountID])
		}
	}

	// 邮件通知：与后台巡检同一套判定。
	//
	// 必须在 applyWithBaseline 之前收集——它会更新差分状态。
	// prevAbuse 是循环前读的库快照，不受本轮写入影响，
	// 因此这里判断的仍然是「相对上一轮是否新出现」。
	mailItems := collectMailWorthy(probes, prevAbuse)

	// 走与后台巡检相同的告警判定，用户手点也能拿到新告警
	hub.applyWithBaseline(probes, prevAbuse)

	// 手工巡检同样发信：用户点「立即巡检」通常正是因为
	// 怀疑出了问题，此时有新举报却没收到邮件会更令人困惑。
	s.notifyByMail(mailItems)

	writeJSON(w, http.StatusOK, map[string]any{
		"total":   len(list),
		"checked": checked,
		"failed":  failed,
	})
}
