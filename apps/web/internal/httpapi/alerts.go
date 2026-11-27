package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// 主动巡检告警。
//
// 通知中心原本只记录「用户刚做了什么」，回答不了「有没有新举报」「Tunnel 是不是掉线了」
// 这类用户真正关心的问题——它们不会因为用户点了一下就产生通知。
//
// 这里做后台巡检：定期拉每个账户的举报与 Tunnel 状态，与上一次快照做差集，
// 只把「变化」变成告警。这样既不会重复刷屏，也能在用户不在电脑前时留下记录。
//
// 关键约束：
//   - 只读。巡检不创建、不修改、不删除任何 Cloudflare 资源。
//   - 首次巡检只建立基线，不发告警。否则每次重启都会把存量举报全部报一遍。
//   - 告警只存在内存里。它们是运行期事件而非业务数据，重启后重建基线是合理的。

const (
	// alertRetention 保留的告警条数上限，超过后丢弃最旧的。
	alertRetention = 300
	// alertInterval 巡检间隔。
	//
	// 从 1 分钟拉长到 15 分钟的依据：举报的审核流程以天为单位，
	// Cloudflare 侧的状态不会在一分钟内变化，1 分钟轮询纯属浪费配额。
	// 需要更快的反馈时用「立即巡检」或账户级刷新，那两条路径是即时的。
	alertInterval = 15 * time.Minute
	// alertBatchSize 是每轮巡检处理的账户数上限。
	//
	// 0 表示不限，即每轮覆盖全部账户——这是配合 15 分钟间隔的必要选择：
	// 若仍然每轮只查 3 个，9 个账户就要 3 轮才能覆盖一遍，
	// 「15 分钟巡检周期」实际会变成「单个账户 45 分钟才被查一次」，
	// 间隔这个数字就失去意义了。
	//
	// 全量覆盖的代价可控：每个账户约 4 次调用，9 个账户约 36 次，
	// 在令牌桶 3/秒的限制下约 12 秒跑完，远小于 15 分钟间隔。
	alertBatchSize = 0
)

// AlertInterval 返回后台巡检周期。
//
// 导出是为了让启动日志等处引用同一来源。
// 曾经在 main.go 里把间隔硬编码成「1 分钟」，
// 调整常量后日志仍显示旧值，会让人误判巡检是否生效。
func AlertInterval() time.Duration {
	return alertInterval
}

// 告警级别，决定前端的视觉强度。
const (
	// severityCritical 需要立刻处理：举报被认定、账户失联
	severityCritical = "critical"
	// severityWarning 需要关注但不紧急：新举报、Tunnel 掉线
	severityWarning = "warning"
	// severityInfo 恢复正常或中性信息
	severityInfo = "info"
)

// 告警类型，前端据此选择图标与跳转目标。
const (
	alertAbuseNew      = "abuse_new"
	alertAbuseAccepted = "abuse_accepted"
	alertTunnelDown    = "tunnel_down"
	alertTunnelUp      = "tunnel_up"
	alertReachDown     = "account_unreachable"
	alertReachUp       = "account_reachable"
)

// alertItem 是推送给前端的一条告警。
type alertItem struct {
	ID      int64  `json:"id"`
	At      int64  `json:"at"`
	Account string `json:"account"`
	Kind    string `json:"kind"`
	Level   string `json:"level"`
	Title   string `json:"title"`
	Detail  string `json:"detail,omitempty"`
	// Subject 是被影响的对象名（域名或 Tunnel 名），便于前端跳转
	Subject string `json:"subject,omitempty"`
}

// accountSnapshot 是单账户一次巡检的结果，用于下次比对。
//
// Reports 与 Tunnels 的基线来自数据库（举报快照表）与本轮内存，
// 见 apply 的说明。Reachable 只在内存里保留：
// 「上一轮不可达」这件事本身不值得跨重启延续，
// 重启后重新判定一次是准确的。
type accountSnapshot struct {
	Reachable bool
	// Tunnels 记录 Tunnel 名 -> 是否健康
	Tunnels map[string]bool
}

// accountProbe 是单账户一轮巡检采集到的原始事实。
type accountProbe struct {
	Name      string
	Reachable bool
	// ReachErr 连通性失败原因
	ReachErr string
	// Reports 本轮举报明细。ReportsErr 非空时 Reports 不可信（不是「没有举报」）。
	Reports    []abuseBrief
	ReportsErr string
	// Tunnels 本轮 Tunnel 明细。TunnelsErr 非空时 Tunnels 不可信。
	Tunnels    []tunnelAlert
	TunnelsErr string
	// Zones 本轮域名列表（已截断到侧边栏需要的条数）。
	// 用于顺手刷新摘要快照，避免为了摘要再打一次 API。
	Zones      []string
	ZoneCount  int
	ZoneErr    string
}

// toSummaryView 把巡检采集到的事实转成侧边栏摘要。
//
// 巡检本来就会为每个账户打这几个接口，因此这里不产生额外请求，
// 只是把已有数据换一种形状存进快照。
func (p accountProbe) toSummaryView() accountSummaryView {
	view := accountSummaryView{
		Name:      p.Name,
		Reachable: p.Reachable,
		ReachErr:  p.ReachErr,
		Zones:     p.Zones,
		ZoneCount: p.ZoneCount,
		ZoneError: p.ZoneErr,
	}
	if view.Zones == nil {
		view.Zones = []string{}
	}

	view.TunnelCount = len(p.Tunnels)
	for _, t := range p.Tunnels {
		if t.Healthy {
			view.HealthyTunnels++
		}
	}
	view.TunnelError = p.TunnelsErr

	view.AbuseReportCount = len(p.Reports)
	for _, r := range p.Reports {
		if r.Status == "accepted" {
			view.AbuseHasPending = true
			break
		}
	}
	view.AbuseError = p.ReportsErr

	return view
}

// alertCenter 持有告警列表与上一轮快照。
type alertCenter struct {
	mu       sync.Mutex
	seq      int64
	items    []alertItem
	snapshot map[string]*accountSnapshot
	// started 表示已完成首次基线采集，此后才允许产生告警
	started bool
	// paused 表示巡检未启动，前端据此提示而不是静默无提醒
	paused bool
	// cursor 是轮转分片的游标，记录下一轮从第几个账户开始
	cursor int
	// lastAbuse 是「无持久化基线」路径用的内存快照。
	// 生产路径从数据库读基线，这里只是让 apply 的单参数形式仍可用
	// （测试与降级场景）。
	lastAbuse map[string][]accounts.AbuseSnapshot
	// inspecting 表示此刻是否有巡检正在进行。
	// 首页据此显示「检查中」，也用来防止手工巡检与后台巡检叠加。
	inspecting bool
	// lastInspect 是最近一次巡检完成的时间（空表示还没跑过）。
	// 通告流用它告诉用户「这份数据有多新」。
	lastInspect time.Time
}

// beginInspect 尝试开始一次巡检。已有巡检在进行时返回 false。
//
// 手工巡检与后台巡检共用这个闸门：
// 两者若同时跑，同一账户会被并发探测，既浪费配额也让限流器更容易触发 429。
func (c *alertCenter) beginInspect() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inspecting {
		return false
	}
	c.inspecting = true
	return true
}

// endInspect 结束巡检并记录完成时间。
func (c *alertCenter) endInspect() {
	c.mu.Lock()
	c.inspecting = false
	c.lastInspect = time.Now()
	c.mu.Unlock()
}

// markInspected 只更新「最近巡检时间」，不改变进行中状态。
func (c *alertCenter) markInspected() {
	c.mu.Lock()
	c.lastInspect = time.Now()
	c.mu.Unlock()
}

// isInspecting 报告此刻是否有巡检在进行。
func (c *alertCenter) isInspecting() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inspecting
}

// lastInspectTime 返回最近一次巡检完成的 RFC3339 时间，没有则返回空串。
func (c *alertCenter) lastInspectTime() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastInspect.IsZero() {
		return ""
	}
	return c.lastInspect.UTC().Format(time.RFC3339)
}

// takeCursor 返回本轮巡检的起始下标，并把游标推进到下一批。
//
// 取模是为了在账户增删后自动收敛：
// 游标可能暂时超过列表长度，取模后仍落在合法范围。
func (c *alertCenter) takeCursor(total int) int {
	if total <= 0 {
		return 0
	}
	// 全量覆盖时没有「下一个起点」的概念，游标保持 0
	if alertBatchSize <= 0 {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	start := c.cursor % total
	c.cursor = (c.cursor + alertBatchSize) % total
	return start
}

func newAlertCenter() *alertCenter {
	return &alertCenter{snapshot: map[string]*accountSnapshot{}, paused: true}
}

// setRunning 标记巡检是否在运行。
func (c *alertCenter) setRunning(on bool) {
	c.mu.Lock()
	c.paused = !on
	c.mu.Unlock()
}

// enabled 报告巡检是否在运行。
func (c *alertCenter) enabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.paused
}

// add 追加一条告警。调用方需已持有锁。
func (c *alertCenter) add(acc, kind, level, title, detail, subject string) {
	c.seq++
	c.items = append(c.items, alertItem{
		ID:      c.seq,
		At:      time.Now().UnixMilli(),
		Account: acc,
		Kind:    kind,
		Level:   level,
		Title:   title,
		Detail:  detail,
		Subject: subject,
	})
	if len(c.items) > alertRetention {
		c.items = c.items[len(c.items)-alertRetention:]
	}
}

// list 返回 id 大于 since 的告警，以及当前最大 id。
func (c *alertCenter) list(since int64) ([]alertItem, int64) {
	c.mu.Lock()
	defer c.mu.Unlock()

	out := make([]alertItem, 0, len(c.items))
	for _, it := range c.items {
		if it.ID > since {
			out = append(out, it)
		}
	}
	return out, c.seq
}

// handleAlerts 返回巡检产生的告警。
//
// since 为上次拿到的最大 id，只返回更新的部分，避免重复推送。
// 不带 since 时返回全部留存告警，前端首次加载据此建立基线，
// 不要把存量当成「刚发生」弹 toast——它们可能已经是几天前的事。
func (s *Server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	var since int64
	if raw := strings.TrimSpace(r.URL.Query().Get("since")); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "since 必须是非负整数")
			return
		}
		since = n
	}

	items, latest := s.alertHub().list(since)
	writeJSON(w, http.StatusOK, map[string]any{
		"alerts": items,
		"latest": latest,
		"paused": !s.alertHub().enabled(),
	})
}

// inspectOnce 执行一轮巡检。
//
// 采用**轮转分片**而不是每轮全量：
// 账户变多后，每轮都遍历全部账户会让请求量随账户数线性增长
// （每个账户 4 次调用，10 个账户就是每轮 40 次）。
// 改成每轮只查一批，用游标轮转，几轮之后仍能覆盖全部账户，
// 但单轮压力恒定，不会因为加了几个账户就突然翻倍。
//
// 代价是单个账户的检测延迟被拉长到「轮转一圈的时间」。
// 对举报（审核以天计）和 Tunnel 掉线（分钟级容忍）来说完全够用。
func (s *Server) inspectOnce(ctx context.Context) {
	// 与手工巡检互斥：同时跑会让同一账户被并发探测，
	// 既浪费配额也让限流器更容易触发 429。
	hub := s.alertHub()
	if !hub.beginInspect() {
		return
	}
	defer hub.endInspect()

	list, err := s.Store.Load()
	if err != nil {
		s.Log.Warn("巡检无法读取账户列表", "错误", err)
		return
	}
	if len(list) == 0 {
		return
	}

	// 每轮处理的账户数：账户少时全查，账户多时按上限切片
	// 每轮处理的账户数。alertBatchSize 为 0 表示不限（全量覆盖）。
	batch := len(list)
	if alertBatchSize > 0 && batch > alertBatchSize {
		batch = alertBatchSize
	}

	// 用游标轮转，保证分批时每轮覆盖的账户不同；
	// 全量覆盖时游标恒为 0，行为等价于「每次都从第一个开始」。
	start := s.alertHub().takeCursor(len(list))
	selected := make([]accounts.Account, 0, batch)
	for i := 0; i < batch; i++ {
		selected = append(selected, list[(start+i)%len(list)])
	}

	// 读上一轮落库的举报快照作为差分基线。
	// 读不到就退化成「以本轮为新基线」——库坏了不该让巡检停止工作。
	prevAbuse, err := s.Store.LoadAbuseSnapshots()
	if err != nil {
		if s.Log != nil {
			s.Log.Warn("读取举报快照基线失败，本轮按首次运行处理", "错误", err)
		}
		prevAbuse = nil
	}

	probes := make([]accountProbe, 0, len(selected))
	names := make([]string, 0, len(selected))
	for _, acc := range selected {
		if ctx.Err() != nil {
			return
		}
		names = append(names, acc.Name)
		probe := s.probeAccount(ctx, acc)
		probes = append(probes, probe)

		// 巡检已经把该账户的数据都拉到手了，顺手更新摘要快照，
		// 让侧边栏的「多久之前」随时间自然前进。
		// 这里不额外发请求：probeAccount 用的是同一批带缓存的调用。
		s.persistSummary(acc, probe.toSummaryView(), TriggerRefreshAuto)

		// 举报快照落库。两个前提缺一不可：
		//   1. 账户可达——失联时 probeAccount 提前返回，Reports 是空的，
		//      但它不代表「没有举报」。此时写入会把基线清空，
		//      恢复后所有存量举报都会被当成新增再报一遍。
		//   2. 举报查询成功——同理，接口报错不能当成「零举报」。
		if probe.Reachable && probe.ReportsErr == "" {
			s.persistAbuseSnapshot(acc.AccountID, acc.Name, probe.Reports, prevAbuse[acc.AccountID])
		}
	}

	// 记录本轮实际巡检了哪些账户。
	// 分片巡检的行为（每轮只查 alertBatchSize 个、游标轮转）
	// 从外部不可见，日志是唯一能确认它按预期工作的方式。
	if s.Log != nil {
		s.Log.Info("巡检本轮账户",
			"数量", len(selected), "总数", len(list),
			"起始下标", start, "账户", strings.Join(names, ","))
	}

	// 邮件通知：挑出本轮「新出现且值得通知」的举报。
	//
	// 必须在 applyWithBaseline 之前收集：它会更新内存里的差分状态，
	// 之后再判断就拿不到「相对上一轮是新的」这个结论了。
	//
	// 首次巡检（库里没有任何该账户记录）时 collectMailWorthy 返回空，
	// 因此不会把几个月的历史举报当成新发现发出去。
	mailItems := collectMailWorthy(probes, prevAbuse)

	s.alertHub().applyWithBaseline(probes, prevAbuse)

	// 发信放在告警判定之后、且失败不影响巡检结果：
	// 巡检的职责是发现变化，SMTP 故障不该让整轮检查被判失败。
	// notifyByMail 内部会处理「未启用/配置不全/超日限/发送失败」四种情况。
	s.notifyByMail(mailItems)
}

// persistAbuseSnapshot 把本轮举报写入快照表。
//
// 保留 prior 里已存在的 first_seen_at：那是「第一次被我们看到」的时间，
// 首页据此区分「新出现的举报」与「一直存在的老举报」。
// 若每轮都重置成当前时间，所有举报看起来都会是新的。
func (s *Server) persistAbuseSnapshot(accountID, accountName string, reports []abuseBrief, prior []accounts.AbuseSnapshot) {
	firstSeen := make(map[string]string, len(prior))
	for _, p := range prior {
		if p.FirstSeenAt != "" {
			firstSeen[p.ReportID] = p.FirstSeenAt
		}
	}

	now := time.Now().UTC().Format(time.RFC3339)
	rows := make([]accounts.AbuseSnapshot, 0, len(reports))
	for _, r := range reports {
		first := firstSeen[r.ID]
		if first == "" {
			first = now
		}
		rows = append(rows, accounts.AbuseSnapshot{
			AccountName: accountName,
			ReportID:    r.ID,
			Domain:      r.Domain,
			Type:        r.Type,
			Status:      r.Status,
			Created:     r.Created,
			SeenAt:      now,
			FirstSeenAt: first,
		})
	}

	if err := s.Store.SaveAbuseSnapshots(accountID, accountName, rows); err != nil && s.Log != nil {
		s.Log.Warn("保存举报快照失败", "账户", accountName, "account_id", accountID, "错误", err)
	}
}

// probeAccount 采集单个账户的可比对事实。
//
// 各数据源相互独立：某一项失败时只标记该项不可信，
// 不要用空值覆盖旧快照，否则恢复后会误报一堆「新增」。
func (s *Server) probeAccount(ctx context.Context, acc accounts.Account) accountProbe {
	probe := accountProbe{Name: acc.Name}

	if _, err := s.cachedAccountInfo(ctx, acc); err != nil {
		probe.Reachable = false
		probe.ReachErr = err.Error()
		// 账户信息拿不到时，后续查询大概率也失败，不必再打
		return probe
	}
	probe.Reachable = true

	accountID := strings.TrimSpace(acc.AccountID)
	if accountID == "" {
		if resolved, err := s.CF.ResolveAccountID(ctx, acc); err == nil {
			accountID = resolved
		}
	}

	if tunnels, err := s.cachedTunnels(ctx, acc, accountID); err != nil {
		probe.TunnelsErr = err.Error()
	} else {
		probe.Tunnels = tunnels.Items
	}

	// 域名：巡检本身不需要它判断告警，但顺手采集能省掉
	// 「为了刷新摘要再打一次 API」。对应用户要求的「轮询到了就刷新」。
	if zones, err := s.cachedZones(ctx, acc); err != nil {
		probe.ZoneErr = err.Error()
	} else {
		probe.ZoneCount = len(zones.Zones)
		for i, z := range zones.Zones {
			if i >= sidebarZonePreviewLimit {
				break
			}
			probe.Zones = append(probe.Zones, z.Name)
		}
	}

	if accountID != "" {
		if abuse, err := s.cachedAbuse(ctx, acc, accountID); err != nil {
			probe.ReportsErr = err.Error()
		} else {
			probe.Reports = abuse.Reports
		}
	} else {
		probe.ReportsErr = "账户缺少 account_id，无法查询举报"
	}

	return probe
}

// apply 用本轮结果更新快照并产出告警，基线取中心内部记录的一份。
//
// 这是给测试与「无持久化」路径用的简化入口：它把上一轮结果留在内存里当基线。
// 生产路径用 applyWithBaseline，基线来自数据库，跨重启延续。
func (c *alertCenter) apply(probes []accountProbe) {
	c.mu.Lock()
	prev := c.lastAbuse
	c.mu.Unlock()

	c.applyWithBaseline(probes, prev)

	// 本轮结果成为下一轮的基线。失联或查询失败的账户不更新，
	// 否则会把「查不到」误当成「没有举报」，恢复后全部误报为新增。
	c.mu.Lock()
	next := make(map[string][]accounts.AbuseSnapshot, len(c.lastAbuse))
	for k, v := range c.lastAbuse {
		next[k] = v
	}
	for _, p := range probes {
		if !p.Reachable || p.ReportsErr != "" {
			continue
		}
		rows := make([]accounts.AbuseSnapshot, 0, len(p.Reports))
		for _, r := range p.Reports {
			rows = append(rows, accounts.AbuseSnapshot{
				AccountName: p.Name,
				ReportID:    r.ID,
				Domain:      r.Domain,
				Type:        r.Type,
				Status:      r.Status,
				Created:     r.Created,
			})
		}
		next[p.Name] = rows
	}
	c.lastAbuse = next
	c.mu.Unlock()
}

// applyWithBaseline 用给定的持久化基线做差分，并产出告警。
//
// 基线来自数据库：这样服务重启后仍能准确判断「哪些是新出现的」，
// 既不会把存量重新报一遍，也不会漏掉重启期间新增的举报。
//
// prevAbuse 是按账户分组的上一轮快照。
func (c *alertCenter) applyWithBaseline(probes []accountProbe, prevAbuse map[string][]accounts.AbuseSnapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// 首次巡检只建基线：用户重启服务后不该被存量问题刷屏。
	// 有持久化基线时 canAlertNew 另有判断（见下），
	// 库里有记录就说明那些举报是「已经知道的」。
	baseline := !c.started

	for _, p := range probes {
		old := c.snapshot[p.Name]
		if old == nil {
			old = &accountSnapshot{}
			c.snapshot[p.Name] = old
		}

		// ---- 连通性 ----
		if !p.Reachable {
			// 只从「已知可达」变为「不可达」时报一次，避免每轮都刷
			if !baseline && old.Reachable {
				c.add(p.Name, alertReachDown, severityCritical,
					fmt.Sprintf("%s 账户失联", p.Name), p.ReachErr, "")
			}
			old.Reachable = false
			// 保留旧的举报/Tunnel 快照：此刻的数据不可信
			continue
		}
		if !baseline && !old.Reachable && old.Tunnels != nil {
			c.add(p.Name, alertReachUp, severityInfo,
				fmt.Sprintf("%s 账户已恢复", p.Name), "", "")
		}
		old.Reachable = true

		// ---- 举报 ----
		//
		// 判定「新举报」用数据库基线；「状态变化」也用数据库基线。
		// 库里完全没有该账户记录时（首次运行/新账户），
		// 本轮全部举报都算「已知存量」，不发告警——
		// 否则第一次启动就会被 9 个账户的历史举报刷屏。
		if p.ReportsErr == "" {
			prev := map[string]string{}
			_, known := prevAbuse[p.Name]
			for _, s := range prevAbuse[p.Name] {
				prev[s.ReportID] = s.Status
			}
			// 库里有这个账户的记录，或已完成首轮，才允许报「新增」
			canAlertNew := known || !baseline

			for _, b := range p.Reports {
				prevStatus, existed := prev[b.ID]
				if !existed {
					if !canAlertNew {
						continue
					}
					level, title := abuseLevel(b)
					c.add(p.Name, alertAbuseNew, level,
						fmt.Sprintf("%s：%s", p.Name, title),
						fmt.Sprintf("%s · %s · 举报单 %s",
							b.Domain, abuseTypeLabel(b.Type), b.ID),
						b.Domain)
					continue
				}
				// 从其他状态转为「已认定」，是最需要立刻处理的一种
				if prevStatus != b.Status && b.Status == "accepted" {
					c.add(p.Name, alertAbuseAccepted, severityCritical,
						fmt.Sprintf("%s：举报已被认定", p.Name),
						fmt.Sprintf("%s · %s · 举报单 %s",
							b.Domain, abuseTypeLabel(b.Type), b.ID),
						b.Domain)
				}
			}
		}

		// ---- Tunnel ----
		if p.TunnelsErr == "" {
			prev := old.Tunnels
			old.Tunnels = make(map[string]bool, len(p.Tunnels))
			for _, t := range p.Tunnels {
				old.Tunnels[t.Name] = t.Healthy
				if baseline || prev == nil {
					continue
				}
				wasHealthy, existed := prev[t.Name]
				if !existed {
					continue
				}
				if wasHealthy && !t.Healthy {
					c.add(p.Name, alertTunnelDown, severityWarning,
						fmt.Sprintf("%s：Tunnel %s 已离线", p.Name, t.Name),
						fmt.Sprintf("状态 %s · 连接数 %d", t.Status, t.Conns), t.Name)
				}
				if !wasHealthy && t.Healthy {
					c.add(p.Name, alertTunnelUp, severityInfo,
						fmt.Sprintf("%s：Tunnel %s 已恢复", p.Name, t.Name),
						fmt.Sprintf("连接数 %d", t.Conns), t.Name)
				}
			}
		}
	}

	c.started = true
}

// abuseLevel 按举报类型判断紧急程度。
// 钓鱼与紧急类通常伴随处置倒计时，比一般举报更需要立即处理。
func abuseLevel(b abuseBrief) (level, title string) {
	switch strings.ToUpper(b.Type) {
	case "PHISH", "EMER", "THREAT", "NCSEI":
		return severityCritical, "收到需要立即处理的举报"
	default:
		return severityWarning, "收到新的滥用举报"
	}
}

// abuseTypeLabel 把接口的举报类型码翻译成可读中文。
func abuseTypeLabel(t string) string {
	switch strings.ToUpper(t) {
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
		return t
	}
}
