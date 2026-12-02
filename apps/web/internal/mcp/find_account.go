package mcp

import (
	"fmt"
	"sort"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// 本地账户搜索（cf_find_account）。
//
// 解决的问题：「example.com 这个域名属于哪个账户？」
// 没有这个工具时只能逐个账户调 cf_tunnels / cf_request 去试探，
// 10 个账户就是 10 次网络往返；而摘要快照里已经缓存了每个账户的域名列表，
// 查本地库就能秒回，且不消耗任何 Cloudflare 配额。
//
// 数据来源是 accounts 表 + account_summaries 表：
//   accounts          提供权威账户清单（含备注），刚新增、还没巡检也能被搜到
//   account_summaries 提供缓存的域名概况
//
// 两者在内存里做 LEFT JOIN 式的关联，而不是手写 SQL：
// 复用 accounts.Store.Load() 与 SnapshotStore.LoadSummaries()，
// 列名、迁移、老库兼容等细节都留在 accounts 包里，MCP 只消费结构体。
// 这样 Web 端改了表结构时，这里不会悄悄失效。

// 账户搜索的打分权重。
//
// 分级而不是一律子串匹配，是因为搜索目的通常是「定位某个域名」：
// 搜 example.com 应当精确命中持有它的账户，搜 cc 则应当命中所有 .cc 域名。
// 数字大小关系表达的是置信度：域名精确 > 账户名精确 > 域名后缀 > ……
const (
	// scoreZoneExact 域名与关键词完全一致
	scoreZoneExact = 100
	// scoreNameExact 账户名与关键词完全一致
	scoreNameExact = 90
	// scoreIDExact account_id 与关键词完全一致
	scoreIDExact = 90
	// scoreZoneSuffix 域名以 .关键词 结尾（子域名归属）
	scoreZoneSuffix = 70
	// scoreNamePartial 账户名包含关键词
	scoreNamePartial = 50
	// scoreZonePartial 域名包含关键词
	scoreZonePartial = 40
	// scoreIDPrefix account_id 以关键词开头（要求够长，否则前缀匹配毫无区分度）
	scoreIDPrefix = 30
	// scoreNotePartial 备注或说明包含关键词
	scoreNotePartial = 20
)

// idPrefixMinLen 是 account_id 前缀匹配的最短关键词长度。
//
// 取 6：account_id 是 32 位十六进制，前缀太短（如 "a"）会命中大量账户，
// 那种结果没有信息量，反而挤掉了真正的精确匹配。
const idPrefixMinLen = 6

// 搜索结果的条数约束。
const (
	findAccountDefaultLimit = 20
	findAccountMaxLimit     = 100
)

// findAccountResult 是单个命中账户。
type findAccountResult struct {
	Name      string `json:"name"`
	AccountID string `json:"accountId,omitempty"`
	// Score 是匹配得分，0 表示无关键词时列出全部
	Score int `json:"score"`
	// Reasons 是得分来源的中文说明，便于模型解释「为什么它是候选」
	Reasons []string `json:"reasons,omitempty"`
	// MatchedZones 是命中关键词的域名（最多几条），直接回答「哪个域名属于它」
	MatchedZones []string `json:"matchedZones,omitempty"`

	Note   string `json:"note,omitempty"`
	Remark string `json:"remark,omitempty"`

	// HasSnapshot 为 false 表示该账户还没有摘要快照，域名信息为空
	HasSnapshot bool   `json:"hasSnapshot"`
	SnapshotAt  string `json:"snapshotAt,omitempty"`

	ZoneCount        int      `json:"zoneCount"`
	Zones            []string `json:"zones,omitempty"`
	TunnelCount      int      `json:"tunnelCount"`
	HealthyTunnels   int      `json:"healthyTunnels"`
	AbuseReportCount int      `json:"abuseReportCount"`
	Reachable        bool     `json:"reachable"`
}

// findAccountResponse 是工具的完整响应。
type findAccountResponse struct {
	Source string `json:"source"`
	// Keyword 是归一化（小写去空白）后的关键词，空串表示列出全部
	Keyword string `json:"keyword"`
	// Total 是本地库里的账户总数，Matched 是命中数，Returned 是本次返回数
	Total    int                 `json:"total"`
	Matched  int                 `json:"matched"`
	Returned int                 `json:"returned"`
	Results  []findAccountResult `json:"results"`
	Note     string              `json:"note,omitempty"`
}

// toolFindAccount 在本地快照里按关键词搜索账户。
//
// 失败一律降级为「空结果 + 说明」而不是报错：
// 搜索是辅助能力，它坏掉（库读不出、payload 损坏）不该让调用方整个流程失败。
// 调用方仍能从 note 里看出「这是搜索不可用」还是「确实没匹配」。
func (s *Server) toolFindAccount(args map[string]any) toolCallResult {
	keyword := strings.ToLower(strings.TrimSpace(argString(args, "keyword")))
	limit := argInt(args, "limit", findAccountDefaultLimit)
	if limit <= 0 {
		limit = findAccountDefaultLimit
	}
	if limit > findAccountMaxLimit {
		limit = findAccountMaxLimit
	}

	accountsOut, total, note, err := s.loadAccountsForSearch()
	if err != nil {
		// 降级：把原因说清楚，但不当成调用失败
		return textResult(fmt.Sprintf(
			"账户搜索当前不可用：%v\n（这是本地快照读取问题，不影响其它工具）", err))
	}
	if total == 0 {
		return textResult("账户数据库中没有任何账户。")
	}

	// 关键词为空：返回全部账户，便于概览。
	// 按名称排序（loadAccountsForSearch 已保证），得分恒为 0。
	if keyword == "" {
		results := accountsOut
		if len(results) > limit {
			results = results[:limit]
		}
		return marshalFindAccount(findAccountResponse{
			Source:   "管理器本地快照（非实时 API）",
			Keyword:  "",
			Total:    total,
			Matched:  total,
			Returned: len(results),
			Results:  results,
			Note:     note + "未提供 keyword，按名称列出全部账户。",
		})
	}

	// 打分：只保留得分 > 0 的账户
	scored := make([]findAccountResult, 0, len(accountsOut))
	for _, acc := range accountsOut {
		score, reasons, matchedZones := scoreAccountMatch(acc, keyword)
		if score == 0 {
			continue
		}
		acc.Score = score
		acc.Reasons = reasons
		acc.MatchedZones = matchedZones
		scored = append(scored, acc)
	}

	if len(scored) == 0 {
		return textResult(fmt.Sprintf(
			"本地快照里没有匹配「%s」的账户。\n"+
				"已搜索 %d 个账户的名称、account_id、备注与前几个域名。\n"+
				"若该域名属于某个账户但刚加入、尚未巡检，请先在 Web 面板刷新该账户的摘要。",
			keyword, total))
	}

	// 分数降序，同分按名称升序
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].Score != scored[j].Score {
			return scored[i].Score > scored[j].Score
		}
		return strings.ToLower(scored[i].Name) < strings.ToLower(scored[j].Name)
	})

	matched := len(scored)
	if len(scored) > limit {
		scored = scored[:limit]
	}

	return marshalFindAccount(findAccountResponse{
		Source:   "管理器本地快照（非实时 API）",
		Keyword:  keyword,
		Total:    total,
		Matched:  matched,
		Returned: len(scored),
		Results:  scored,
		Note:     note,
	})
}

// marshalFindAccount 把响应序列化成工具文本结果。
func marshalFindAccount(resp findAccountResponse) toolCallResult {
	text, err := marshalContent(resp)
	if err != nil {
		return errorResult(err)
	}
	return textResult(truncate(text, maxOutput))
}

// loadAccountsForSearch 组装搜索用的账户集合。
//
// 相当于参考实现里的 accounts LEFT JOIN account_summaries：
// 账户清单来自 accounts（权威），域名等概况来自摘要快照（可能缺失）。
// 返回的 note 会说明快照覆盖情况，让调用方知道「搜不到」是不是因为没快照。
//
// 降级规则：只有「账户清单读不出来」才算致命（没有可搜的对象）。
// 快照不可用（存储不支持、读失败、payload 损坏）时降级为「全部账户都没域名」——
// 名称、account_id、备注三项仍然可搜，这才是 LEFT JOIN 应有的语义。
func (s *Server) loadAccountsForSearch() ([]findAccountResult, int, string, error) {
	list, err := s.Accounts.Load()
	if err != nil {
		return nil, 0, "", fmt.Errorf("读取账户失败：%w", err)
	}
	if len(list) == 0 {
		return nil, 0, "", nil
	}

	// 快照读不到不是致命错误：搜索仍然能在名称/ID/备注上工作
	var summaries map[string]accounts.SummarySnapshot
	snapshotNote := ""
	store, snapErr := s.snapshots()
	if snapErr != nil {
		snapshotNote = "当前存储无法提供摘要快照，因此按域名搜索不可用（名称、account_id、备注仍可搜）。"
	} else if loaded, lErr := store.LoadSummaries(); lErr != nil {
		snapshotNote = fmt.Sprintf("读取摘要快照失败（%v），本次只能按名称、account_id、备注搜索。", lErr)
	} else {
		summaries = loaded
	}

	out := make([]findAccountResult, 0, len(list))
	withSnapshot := 0
	for _, acc := range list {
		item := findAccountResult{
			Name:      acc.Name,
			AccountID: acc.AccountID,
			Note:      acc.Note,
			Remark:    acc.Remark,
		}

		if summaries != nil {
			if snap, ok := mgrFindSummary(summaries, acc); ok {
				withSnapshot++
				payload := mgrParseSummaryPayload(snap.Payload)
				item.HasSnapshot = true
				item.SnapshotAt = snap.FetchedAt
				item.ZoneCount = payload.ZoneCount
				item.Zones = payload.Zones
				item.TunnelCount = payload.TunnelCount
				item.HealthyTunnels = payload.HealthyTunnels
				item.AbuseReportCount = payload.AbuseReportCount
				item.Reachable = payload.Reachable
			}
		}
		out = append(out, item)
	}

	note := snapshotNote
	if summaries != nil && withSnapshot < len(out) {
		note += fmt.Sprintf(
			"注意：%d 个账户中有 %d 个还没有摘要快照（域名信息为空），"+
				"它们的域名无法被搜索到，需在 Web 面板刷新后才能命中。",
			len(out), len(out)-withSnapshot)
	}
	// 摘要里的 zones 只保留前若干条（侧边栏展示用），域名很多的账户
	// 会有部分域名搜不到。这是数据本身的限制，如实说明而不是假装搜全了。
	if summaries != nil {
		note += "另：摘要快照只保留每个账户的前几个域名（用于侧边栏展示），" +
			"域名很多的账户其后的域名不在快照里。"
	}

	return out, len(out), note, nil
}

// scoreAccountMatch 计算单个账户与关键词的匹配得分。
//
// 返回得分、可读原因列表，以及命中的域名（用于直接回答「哪个域名属于它」）。
// 同一个维度只计一次分：一个账户有 5 个 .cc 域名时，
// 搜 cc 加 5 次分会让它无意义地压倒真正精确匹配的账户。
func scoreAccountMatch(acc findAccountResult, keyword string) (int, []string, []string) {
	score := 0
	var reasons []string
	var matchedZones []string

	// ---- 域名：优先级最高，因为最常见的问题是「这个域名属于谁」----
	bestZoneScore := 0
	bestZoneReason := ""
	for _, zone := range acc.Zones {
		z := strings.ToLower(strings.TrimSpace(zone))
		if z == "" {
			continue
		}
		var s int
		var reason string
		switch {
		case z == keyword:
			s, reason = scoreZoneExact, "域名精确匹配："+zone
		case strings.HasSuffix(z, "."+keyword):
			s, reason = scoreZoneSuffix, "域名后缀匹配："+zone
		case strings.Contains(z, keyword):
			s, reason = scoreZonePartial, "域名包含关键词："+zone
		default:
			continue
		}
		matchedZones = append(matchedZones, zone)
		// 只取该账户内最高的一档计分，但把命中的域名都列出来
		if s > bestZoneScore {
			bestZoneScore, bestZoneReason = s, reason
		}
	}
	if bestZoneScore > 0 {
		score += bestZoneScore
		reasons = append(reasons, bestZoneReason)
	}

	nameLower := strings.ToLower(acc.Name)
	switch {
	case nameLower == keyword:
		score += scoreNameExact
		reasons = append(reasons, "账户名精确匹配")
	case strings.Contains(nameLower, keyword):
		score += scoreNamePartial
		reasons = append(reasons, "账户名包含关键词")
	}

	idLower := strings.ToLower(strings.TrimSpace(acc.AccountID))
	if idLower != "" {
		switch {
		case idLower == keyword:
			score += scoreIDExact
			reasons = append(reasons, "account_id 精确匹配")
		case len(keyword) >= idPrefixMinLen && strings.HasPrefix(idLower, keyword):
			score += scoreIDPrefix
			reasons = append(reasons, "account_id 前缀匹配")
		}
	}

	// 备注与说明合并成一个可搜字段：两者在界面上都只是「人写的描述」，
	// 用户不会去区分自己想找的那句话记在了哪一个字段里。
	noteLower := strings.ToLower(acc.Note + " " + acc.Remark)
	if noteLower != " " && strings.Contains(noteLower, keyword) {
		score += scoreNotePartial
		reasons = append(reasons, "备注包含关键词")
	}

	return score, reasons, matchedZones
}

// findAccountTool 返回 cf_find_account 的工具定义。
func findAccountTool() toolDefinition {
	return toolDefinition{
		Name: "cf_find_account",
		Description: "按关键词在管理器本地快照里搜索账户：可匹配域名、账户名、account_id、备注。" +
			"数据来源：管理器本地快照，非实时 API，毫秒级返回且不消耗 Cloudflare 配额。" +
			"典型用途：「example.com 这个域名属于哪个账户」——不必逐个账户去试探。" +
			"匹配分级：域名精确 100 > 账户名/account_id 精确 90 > 域名后缀 70 > 账户名包含 50 > 域名包含 40 > account_id 前缀 30 > 备注包含 20。" +
			"keyword 为空时按名称列出全部账户。找不到时可能是该账户尚无摘要快照，需先在 Web 面板刷新。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"keyword": map[string]any{
					"type":        "string",
					"description": "搜索关键词：域名（example.com）、账户名片段、account_id 或其前缀、备注片段。留空列出全部账户。",
				},
				"limit": map[string]any{
					"type":        "number",
					"description": "返回条数上限，默认 20，上限 100。",
				},
			},
		},
	}
}

// 确保 accounts.Account 的字段变化时这里能被编译器提醒：
// 搜索依赖 Name / AccountID / Note / Remark 四个字段。
var _ = func(a accounts.Account) [4]string {
	return [4]string{a.Name, a.AccountID, a.Note, a.Remark}
}
