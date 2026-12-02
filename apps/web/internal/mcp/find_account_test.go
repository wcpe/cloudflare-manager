package mcp

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// cf_find_account 的测试。
//
// 重点覆盖两件事：
//  1. 打分分级是否符合设计（域名精确 100 > 账户名/account_id 精确 90 > …）；
//  2. 空关键词与无匹配时的行为（列出全部 / 人性化说明而不是空数组）。

// 打分权重必须与设计一致：用常量断言，防止有人调数字改坏排序语义
func TestFindAccountScoreWeights(t *testing.T) {
	if scoreZoneExact != 100 {
		t.Errorf("域名精确应为 100，实际 %d", scoreZoneExact)
	}
	if scoreNameExact != 90 || scoreIDExact != 90 {
		t.Errorf("账户名/account_id 精确应为 90，实际 %d / %d", scoreNameExact, scoreIDExact)
	}
	if scoreZoneSuffix != 70 {
		t.Errorf("域名后缀应为 70，实际 %d", scoreZoneSuffix)
	}
	if scoreNamePartial != 50 {
		t.Errorf("账户名包含应为 50，实际 %d", scoreNamePartial)
	}
	if scoreZonePartial != 40 {
		t.Errorf("域名包含应为 40，实际 %d", scoreZonePartial)
	}
	if scoreIDPrefix != 30 {
		t.Errorf("account_id 前缀应为 30，实际 %d", scoreIDPrefix)
	}
	if scoreNotePartial != 20 {
		t.Errorf("备注包含应为 20，实际 %d", scoreNotePartial)
	}
	// 分级必须严格递减，否则「精确匹配优先」这个承诺就不成立
	ordered := []int{
		scoreZoneExact, scoreNameExact, scoreZoneSuffix,
		scoreNamePartial, scoreZonePartial, scoreIDPrefix, scoreNotePartial,
	}
	for i := 1; i < len(ordered); i++ {
		if ordered[i] >= ordered[i-1] {
			t.Errorf("权重未严格递减：位置 %d 的 %d >= %d", i, ordered[i], ordered[i-1])
		}
	}
}

// fixtureAccountCount 是 newFindAccountServer 写入的账户总数。
//
// 独立常量而非散落的魔法数字：增减 fixture 时只改一处，
// 避免多个测试的期望值不同步。
const fixtureAccountCount = 6

// newFindAccountServer 构造一个覆盖各种匹配场景的测试库。
func newFindAccountServer(t *testing.T) *Server {
	t.Helper()

	path := filepath.Join(t.TempDir(), "find.db")
	store, err := accounts.Open(path)
	if err != nil {
		t.Fatalf("打开临时数据库失败：%v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	type fixture struct {
		acc    accounts.Account
		zones  []string
		zoneCt int
	}
	items := []fixture{
		{
			// 域名精确匹配场景：搜 example.com 应得 100
			acc:    accounts.Account{Name: "AlphaAccount", Token: "cfat_11111111111111111111", AccountID: "11111111111111111111111111111111", Remark: "主账号 example.com（sample 备份）"},
			zones:  []string{"example.com", "www.example.com", "other.net"},
			zoneCt: 3,
		},
		{
			// 域名后缀匹配场景：搜 example.com 时 www.example.com 命中 70；
			// 同时名称精确匹配场景：搜 Sample2026 得 90
			acc:    accounts.Account{Name: "Sample2026", Token: "cfat_22222222222222222222", AccountID: "22222222222222222222222222222222", Note: "sample.org 主站"},
			zones:  []string{"sample.org"},
			zoneCt: 1,
		},
		{
			// 备注匹配场景：搜 "备用" 只命中备注
			acc:    accounts.Account{Name: "Backup2026", Token: "cfat_33333333333333333333", AccountID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Remark: "备用账户，勿动"},
			zones:  []string{"backup.top"},
			zoneCt: 1,
		},
		{
			// account_id 前缀匹配场景（长度 ≥ 6 才生效）
			acc:    accounts.Account{Name: "PrefixTest", Token: "cfat_44444444444444444444", AccountID: "abcdef0123456789abcdef0123456789"},
			zones:  []string{"prefix.dev"},
			zoneCt: 1,
		},
		{
			// 域名后缀匹配场景：持有 blog.example.com 的另一个账户。
			// 必须由「不同账户」承担后缀匹配，否则它与 example.com 同属一个账户时
			// 只会在账户内取最高档（100），体现不出 70 这一档的排序意义。
			acc:    accounts.Account{Name: "SubdomainOwner", Token: "cfat_66666666666666666666", AccountID: "dddddddddddddddddddddddddddddddd"},
			zones:  []string{"blog.example.com"},
			zoneCt: 1,
		},
		{
			// 无快照账户：仍应能被名称搜到（LEFT JOIN 语义）
			acc: accounts.Account{Name: "NoSnapshot", Token: "cfat_55555555555555555555", AccountID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
		},
	}

	for _, it := range items {
		if _, err := store.Create(it.acc); err != nil {
			t.Fatalf("创建账户 %s 失败：%v", it.acc.Name, err)
		}
		if it.zoneCt == 0 {
			continue // 故意不写快照，验证 LEFT JOIN 降级
		}
		payload, mErr := json.Marshal(map[string]any{
			"zoneCount":        it.zoneCt,
			"zones":            it.zones,
			"tunnelCount":      1,
			"healthyTunnels":   1,
			"abuseReportCount": 0,
			"reachable":        true,
		})
		if mErr != nil {
			t.Fatalf("序列化 payload 失败：%v", mErr)
		}
		if err := store.SaveSummary(accounts.SummarySnapshot{
			AccountID: it.acc.AccountID,
			Name:      it.acc.Name,
			Payload:   payload,
			FetchedAt: time.Now().UTC().Format(time.RFC3339),
			OK:        true,
		}); err != nil {
			t.Fatalf("写入摘要失败：%v", err)
		}
	}

	return New(store, &stubCF{}, "test")
}

// findAccount 调用工具并解析响应；返回原始文本便于断言降级说明。
func findAccount(t *testing.T, s *Server, args map[string]any) (findAccountResponse, string) {
	t.Helper()
	text, isErr := callTool(t, s, "cf_find_account", args)
	if isErr {
		t.Fatalf("搜索不应失败：%s", text)
	}
	var resp findAccountResponse
	if err := json.Unmarshal([]byte(text), &resp); err != nil {
		// 无匹配时工具返回的是说明文本，不是 JSON——交给调用方判断
		return findAccountResponse{}, text
	}
	return resp, text
}

// ─── 打分分级 ───────────────────────────────────────────

// 域名精确匹配应得满分（并与其他维度累加）且排在首位
func TestFindAccountZoneExact(t *testing.T) {
	s := newFindAccountServer(t)
	resp, text := findAccount(t, s, map[string]any{"keyword": "example.com"})

	if len(resp.Results) == 0 {
		t.Fatalf("应命中账户：%s", text)
	}
	top := resp.Results[0]
	if top.Name != "AlphaAccount" {
		t.Errorf("域名精确匹配应排首位，实际 %s", top.Name)
	}
	// 域名精确 100 + 备注 "主账号 example.com" 含关键词 20
	want := scoreZoneExact + scoreNotePartial
	if top.Score != want {
		t.Errorf("应为 %d 分（域名 100 + 备注 20），实际 %d", want, top.Score)
	}
	if !containsSubstring(top.Reasons, "域名精确匹配") {
		t.Errorf("原因应说明是精确匹配：%v", top.Reasons)
	}
	if !containsSubstring(top.MatchedZones, "example.com") {
		t.Errorf("应列出命中的域名：%v", top.MatchedZones)
	}
}

// 单个账户内多个域名命中时只按最高档计分，不重复累加
func TestFindAccountZoneScoresOncePerAccount(t *testing.T) {
	s := newFindAccountServer(t)
	// AlphaAccount 同时持有 example.com（精确）与 www.example.com（后缀），
	// 域名维度只应计最高档 100 一次，而不是 100+70
	resp, _ := findAccount(t, s, map[string]any{"keyword": "example.com"})
	for _, r := range resp.Results {
		if r.Name != "AlphaAccount" {
			continue
		}
		zoneReasonCount := 0
		for _, reason := range r.Reasons {
			if strings.Contains(reason, "域名") {
				zoneReasonCount++
			}
		}
		if zoneReasonCount != 1 {
			t.Errorf("域名维度应只记一次原因，实际 %d 条：%v", zoneReasonCount, r.Reasons)
		}
		// 两个域名都命中，明细里应都列出（便于用户看清是哪个域名）
		if len(r.MatchedZones) < 2 {
			t.Errorf("命中多个域名时应全部列出：%v", r.MatchedZones)
		}
		return
	}
	t.Error("未命中 AlphaAccount")
}

// 得分必须严格降序，且精确匹配在包含匹配之前
func TestFindAccountScoreOrdering(t *testing.T) {
	s := newFindAccountServer(t)
	resp, text := findAccount(t, s, map[string]any{"keyword": "example.com"})
	if len(resp.Results) < 2 {
		t.Fatalf("example.com 应同时命中精确与后缀两类账户：%s", text)
	}

	// 第一位：AlphaAccount 域名精确 100 + 备注 "主账号 example.com" 20 = 120
	if resp.Results[0].Name != "AlphaAccount" {
		t.Errorf("精确匹配应排首位，实际 %s", resp.Results[0].Name)
	}
	// 第二位：SubdomainOwner 只有 blog.example.com 后缀命中 = 70
	if resp.Results[1].Name != "SubdomainOwner" {
		t.Errorf("后缀匹配应排第二，实际 %s", resp.Results[1].Name)
	}
	if resp.Results[1].Score != scoreZoneSuffix {
		t.Errorf("后缀匹配应为 %d 分，实际 %d", scoreZoneSuffix, resp.Results[1].Score)
	}
	// 整体降序
	for i := 1; i < len(resp.Results); i++ {
		if resp.Results[i].Score > resp.Results[i-1].Score {
			t.Errorf("结果未按分数降序：%d > %d", resp.Results[i].Score, resp.Results[i-1].Score)
		}
	}
}

// 域名包含（非精确非后缀）得 40；若同时命中其他维度会累加
func TestFindAccountZonePartial(t *testing.T) {
	s := newFindAccountServer(t)
	// "xample.co" 不是任何域名的后缀，但包含在 example.com / www.example.com 里
	resp, text := findAccount(t, s, map[string]any{"keyword": "xample.co"})
	if len(resp.Results) == 0 {
		t.Fatalf("应命中包含 xample.co 的域名：%s", text)
	}
	found := false
	for _, r := range resp.Results {
		if r.Name != "AlphaAccount" {
			continue
		}
		found = true
		// 域名维度 40；该账户的 remark "主账号 example.com" 也含 xample.co → 备注 20
		want := scoreZonePartial + scoreNotePartial
		if r.Score != want {
			t.Errorf("域名包含 40 + 备注 20 应为 %d 分，实际 %d（reasons=%v）",
				want, r.Score, r.Reasons)
		}
		if !containsSubstring(r.Reasons, "域名包含关键词") {
			t.Errorf("原因应包含域名维度：%v", r.Reasons)
		}
	}
	if !found {
		t.Error("未命中 AlphaAccount")
	}
}

// 账户名精确匹配应得 90
func TestFindAccountNameExact(t *testing.T) {
	s := newFindAccountServer(t)
	resp, text := findAccount(t, s, map[string]any{"keyword": "Sample2026"})
	if len(resp.Results) == 0 {
		t.Fatalf("应命中账户：%s", text)
	}
	top := resp.Results[0]
	if top.Name != "Sample2026" {
		t.Errorf("首个结果应为 Sample2026，实际 %s", top.Name)
	}
	if top.Score != scoreNameExact {
		t.Errorf("账户名精确应为 %d 分，实际 %d", scoreNameExact, top.Score)
	}
	if !containsSubstring(top.Reasons, "账户名精确匹配") {
		t.Errorf("原因不符：%v", top.Reasons)
	}
}

// 账户名包含得 50；"sample" 同时命中账户名、域名与备注，各维度累加
func TestFindAccountNamePartial(t *testing.T) {
	s := newFindAccountServer(t)
	resp, text := findAccount(t, s, map[string]any{"keyword": "sample"})
	if len(resp.Results) < 2 {
		t.Fatalf("sample 应命中多个账户：%s", text)
	}

	// Sample2026：名称包含 50 + 域名 sample.org 包含 40 + 备注 "sample.org 主站" 20 = 110
	var found *findAccountResult
	for i := range resp.Results {
		if resp.Results[i].Name == "Sample2026" {
			found = &resp.Results[i]
			break
		}
	}
	if found == nil {
		t.Fatal("未命中 Sample2026")
	}
	want := scoreNamePartial + scoreZonePartial + scoreNotePartial
	if found.Score != want {
		t.Errorf("名称 50 + 域名 40 + 备注 20 应为 %d 分，实际 %d（reasons=%v）",
			want, found.Score, found.Reasons)
	}
	// 全部命中维度都应在原因里出现
	for _, dim := range []string{"账户名包含", "域名包含", "备注包含"} {
		if !containsSubstring(found.Reasons, dim) {
			t.Errorf("原因应包含 %q：%v", dim, found.Reasons)
		}
	}
}

// account_id 精确匹配应得 90
func TestFindAccountIDExact(t *testing.T) {
	s := newFindAccountServer(t)
	const id = "11111111111111111111111111111111"
	resp, text := findAccount(t, s, map[string]any{"keyword": id})
	if len(resp.Results) == 0 {
		t.Fatalf("应命中账户：%s", text)
	}
	top := resp.Results[0]
	if top.Name != "AlphaAccount" {
		t.Errorf("应按 account_id 精确定位到 AlphaAccount，实际 %s", top.Name)
	}
	if top.Score != scoreIDExact {
		t.Errorf("account_id 精确应为 %d 分，实际 %d", scoreIDExact, top.Score)
	}
}

// account_id 前缀匹配：≥6 字符生效得 30
func TestFindAccountIDPrefix(t *testing.T) {
	s := newFindAccountServer(t)
	resp, text := findAccount(t, s, map[string]any{"keyword": "abcdef"})
	if len(resp.Results) == 0 {
		t.Fatalf("6 字符前缀应命中：%s", text)
	}
	top := resp.Results[0]
	if top.Name != "PrefixTest" {
		t.Errorf("应命中 PrefixTest，实际 %s", top.Name)
	}
	if top.Score != scoreIDPrefix {
		t.Errorf("account_id 前缀应为 %d 分，实际 %d", scoreIDPrefix, top.Score)
	}
}

// 前缀太短（<6）不应触发 account_id 匹配，避免命中一大堆
// 前缀太短（<6）不应触发 account_id 匹配，避免命中一大堆。
//
// 这里刻意用一个「除 account_id 前缀外没有任何维度能命中」的关键词，
// 并断言它确实被排除——否则若 fixture 里根本搜不到任何东西，
// 循环体一次不执行，这个测试就永远通过（vacuous）。
func TestFindAccountIDPrefixTooShort(t *testing.T) {
	s := newFindAccountServer(t)

	// "abcdef" 是 PrefixTest 的 account_id 前缀（6 字符），应命中
	okResp, okText := findAccount(t, s, map[string]any{"keyword": "abcdef"})
	if len(okResp.Results) == 0 || okResp.Results[0].Name != "PrefixTest" {
		t.Fatalf("6 字符前缀应命中 PrefixTest：%s", okText)
	}

	// "abcde" 只有 5 字符，同样只是该 account_id 的前缀，
	// 但不应触发前缀匹配——其余维度（名称/域名/备注）也都不含 abcde。
	shortResp, shortText := findAccount(t, s, map[string]any{"keyword": "abcde"})
	for _, r := range shortResp.Results {
		if r.Name == "PrefixTest" {
			t.Errorf("5 字符前缀不应命中 account_id：score=%d reasons=%v", r.Score, r.Reasons)
		}
	}
	// 关键断言：5 字符前缀必须一条都不命中。
	// 若这条为真而上面循环未执行，说明 fixture 恰好没匹配——
	// 那正是需要在这里显式失败的情形。
	if len(shortResp.Results) != 0 {
		t.Errorf("5 字符前缀不应命中任何账户，实际 %d 条：%s", len(shortResp.Results), shortText)
	}
	// 无匹配时工具应回退到说明文本，而不是空 JSON
	if !strings.Contains(shortText, "没有匹配") {
		t.Errorf("无匹配应返回说明文本：%s", shortText)
	}

	// 边界：恰好 6 字符（idPrefixMinLen）应开始生效，5 字符不生效。
	if idPrefixMinLen != 6 {
		t.Errorf("idPrefixMinLen 应保持为 6，实际 %d", idPrefixMinLen)
	}
}

// 备注包含应得 20，且与账户名/域名一起累加
func TestFindAccountNotePartial(t *testing.T) {
	s := newFindAccountServer(t)
	resp, text := findAccount(t, s, map[string]any{"keyword": "备用"})
	if len(resp.Results) == 0 {
		t.Fatalf("应命中备注：%s", text)
	}
	top := resp.Results[0]
	if top.Name != "Backup2026" {
		t.Errorf("应命中 Backup2026，实际 %s", top.Name)
	}
	if top.Score != scoreNotePartial {
		t.Errorf("备注包含应为 %d 分，实际 %d", scoreNotePartial, top.Score)
	}
	if !containsSubstring(top.Reasons, "备注包含关键词") {
		t.Errorf("原因不符：%v", top.Reasons)
	}
}

// 多维度同时命中时分数累加（参考实现的语义：各维度独立计分后相加）
func TestFindAccountScoreAccumulates(t *testing.T) {
	s := newFindAccountServer(t)

	// "sample" 对 Sample2026：名称包含(50) + 域名包含(40) + 备注(20) = 110
	resp, _ := findAccount(t, s, map[string]any{"keyword": "sample"})
	var got *findAccountResult
	for i := range resp.Results {
		if resp.Results[i].Name == "Sample2026" {
			got = &resp.Results[i]
			break
		}
	}
	if got == nil {
		t.Fatal("未命中 Sample2026")
	}
	want := scoreNamePartial + scoreZonePartial + scoreNotePartial
	if got.Score != want {
		t.Errorf("名称 50 + 域名 40 + 备注 20 应累加为 %d，实际 %d", want, got.Score)
	}
	// 三个维度都应出现在原因里，便于模型解释
	for _, dim := range []string{"账户名包含", "域名包含", "备注包含"} {
		if !containsSubstring(got.Reasons, dim) {
			t.Errorf("原因应包含 %q：%v", dim, got.Reasons)
		}
	}

	// "example.com" 对 AlphaAccount：域名精确(100) + 备注 "主账号 example.com"(20) = 120
	resp2, _ := findAccount(t, s, map[string]any{"keyword": "example.com"})
	for _, r := range resp2.Results {
		if r.Name != "AlphaAccount" {
			continue
		}
		want2 := scoreZoneExact + scoreNotePartial
		if r.Score != want2 {
			t.Errorf("域名精确 100 + 备注 20 应累加为 %d，实际 %d", want2, r.Score)
		}
		return
	}
	t.Error("未命中 AlphaAccount")
}

// ─── 空关键词与边界 ─────────────────────────────────────

// keyword 为空时列出全部账户，得分为 0
func TestFindAccountEmptyKeywordListsAll(t *testing.T) {
	s := newFindAccountServer(t)
	resp, text := findAccount(t, s, map[string]any{})

	if resp.Keyword != "" {
		t.Errorf("keyword 应为空：%q", resp.Keyword)
	}
	if resp.Total != fixtureAccountCount {
		t.Errorf("库里有 %d 个账户，实际 %d", fixtureAccountCount, resp.Total)
	}
	if resp.Matched != resp.Total {
		t.Errorf("空关键词时 matched 应等于 total：%d vs %d", resp.Matched, resp.Total)
	}
	if len(resp.Results) != fixtureAccountCount {
		t.Errorf("应列出全部 %d 个账户：%s", fixtureAccountCount, text)
	}
	for _, r := range resp.Results {
		if r.Score != 0 {
			t.Errorf("空关键词时得分应恒为 0：%s 得 %d", r.Name, r.Score)
		}
	}
	// 按名称排序
	for i := 1; i < len(resp.Results); i++ {
		if strings.ToLower(resp.Results[i].Name) < strings.ToLower(resp.Results[i-1].Name) {
			t.Errorf("空关键词结果应按名称升序：%s 在 %s 之后",
				resp.Results[i].Name, resp.Results[i-1].Name)
		}
	}
}

// limit 生效且被上限截断
func TestFindAccountLimit(t *testing.T) {
	s := newFindAccountServer(t)

	resp, _ := findAccount(t, s, map[string]any{"limit": 2})
	if len(resp.Results) != 2 {
		t.Errorf("limit=2 应只返回 2 条，实际 %d", len(resp.Results))
	}
	// Matched 仍是完整命中数，不受 limit 影响
	if resp.Matched != fixtureAccountCount {
		t.Errorf("Matched 应为 %d（不受 limit 影响），实际 %d", fixtureAccountCount, resp.Matched)
	}

	// 超过上限应被压到 100（此处库内账户数小于 100，故返回全部）
	resp2, _ := findAccount(t, s, map[string]any{"limit": 9999})
	if len(resp2.Results) != fixtureAccountCount {
		t.Errorf("上限应压到 100（库只有 %d 个），实际 %d", fixtureAccountCount, len(resp2.Results))
	}

	// 负数/0 回落到默认值 20
	resp3, _ := findAccount(t, s, map[string]any{"limit": -1})
	if len(resp3.Results) != fixtureAccountCount {
		t.Errorf("非法 limit 应用默认值，实际 %d", len(resp3.Results))
	}
}

// 无匹配时返回人性化说明而不是空 JSON 数组
func TestFindAccountNoMatch(t *testing.T) {
	s := newFindAccountServer(t)
	text, isErr := callTool(t, s, "cf_find_account", map[string]any{"keyword": "zzzznonexistent"})
	if isErr {
		t.Fatalf("无匹配不应报错：%s", text)
	}
	if !strings.Contains(text, "没有匹配") {
		t.Errorf("应给出说明文字：%s", text)
	}
	if strings.HasPrefix(strings.TrimSpace(text), "{") || strings.HasPrefix(strings.TrimSpace(text), "[") {
		t.Errorf("无匹配不应返回裸 JSON：%s", text)
	}
}

// 没有快照的账户仍应能被名称搜到（LEFT JOIN 语义）
func TestFindAccountWithoutSnapshotSearchableByName(t *testing.T) {
	s := newFindAccountServer(t)
	resp, text := findAccount(t, s, map[string]any{"keyword": "NoSnapshot"})
	if len(resp.Results) == 0 {
		t.Fatalf("无快照账户应能被名称搜到：%s", text)
	}
	top := resp.Results[0]
	if top.Name != "NoSnapshot" {
		t.Errorf("应命中 NoSnapshot，实际 %s", top.Name)
	}
	if top.HasSnapshot {
		t.Error("该账户 fixture 里没有快照，HasSnapshot 应为 false")
	}
	if top.ZoneCount != 0 {
		t.Errorf("无快照时域名数应为 0，实际 %d", top.ZoneCount)
	}
	// note 应说明有账户缺快照，提醒用户「搜不到域名可能是没刷新」
	if !strings.Contains(text, "还没有摘要快照") {
		t.Errorf("应提示部分账户缺快照：%s", text)
	}
}

// 空库应给出说明而不是报错
func TestFindAccountEmptyDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.db")
	store, err := accounts.Open(path)
	if err != nil {
		t.Fatalf("打开临时数据库失败：%v", err)
	}
	defer func() { _ = store.Close() }()

	s := New(store, &stubCF{}, "test")
	text, isErr := callTool(t, s, "cf_find_account", map[string]any{"keyword": "anything"})
	if isErr {
		t.Fatalf("空库不应报错：%s", text)
	}
	if !strings.Contains(text, "没有任何账户") {
		t.Errorf("应说明库为空：%s", text)
	}
}

// 关键词大小写不敏感
func TestFindAccountCaseInsensitive(t *testing.T) {
	s := newFindAccountServer(t)
	lower, _ := findAccount(t, s, map[string]any{"keyword": "alphaaccount"})
	upper, _ := findAccount(t, s, map[string]any{"keyword": "ALPHAACCOUNT"})

	if len(lower.Results) == 0 || len(upper.Results) == 0 {
		t.Fatal("大小写两种写法都应命中")
	}
	if lower.Results[0].Score != upper.Results[0].Score {
		t.Errorf("大小写不应影响得分：%d vs %d",
			lower.Results[0].Score, upper.Results[0].Score)
	}
	if upper.Keyword != "alphaaccount" {
		t.Errorf("响应里的 keyword 应归一化为小写：%q", upper.Keyword)
	}
}

// 搜索失败时必须降级为空结果，而不是报错（参考实现的哲学）
func TestFindAccountDegradesOnStoreFailure(t *testing.T) {
	s := New(&stubAccounts{err: errLoadFailed{}}, &stubCF{}, "test")
	text, isErr := callTool(t, s, "cf_find_account", map[string]any{"keyword": "x"})
	if isErr {
		t.Fatalf("读取失败应降级为说明文本而非报错：%s", text)
	}
	if !strings.Contains(text, "搜索当前不可用") {
		t.Errorf("应说明搜索不可用：%s", text)
	}
}

// errLoadFailed 是读取账户失败的桩错误。
type errLoadFailed struct{}

func (errLoadFailed) Error() string { return "模拟数据库不可用" }

// 不支持快照的存储：账户名仍可搜，只是没有域名
func TestFindAccountWithoutSnapshotStore(t *testing.T) {
	s := New(&stubAccounts{list: []accounts.Account{
		{Name: "SoloAccount", Token: "cfat_99999999999999999999", AccountID: "cccccccccccccccccccccccccccccccc"},
	}}, &stubCF{}, "test")

	text, isErr := callTool(t, s, "cf_find_account", map[string]any{"keyword": "SoloAccount"})
	if isErr {
		t.Fatalf("应降级而不是报错：%s", text)
	}
	if !strings.Contains(text, "SoloAccount") {
		t.Errorf("账户名仍应能命中：%s", text)
	}
}

// ─── 辅助 ───────────────────────────────────────────────

// containsSubstring 判断切片里是否有元素包含给定子串。
func containsSubstring(list []string, sub string) bool {
	for _, v := range list {
		if strings.Contains(v, sub) {
			return true
		}
	}
	return false
}
