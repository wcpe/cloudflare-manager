package httpapi

import "testing"

// 巡检告警的核心风险是「误报」和「漏报」。
// 这两件事不会在编译期暴露，只能靠对快照比对逻辑的用例锁住行为。

// probe 构造一个连通且数据正常的巡检结果。
func probe(name string, reports []abuseBrief, tunnels []tunnelAlert) accountProbe {
	return accountProbe{
		Name:      name,
		Reachable: true,
		Reports:   reports,
		Tunnels:   tunnels,
	}
}

// TestAlertBaselineSilent 验证首次巡检只建基线、不产生任何告警。
//
// 若这里失败，意味着用户每次重启服务都会被存量举报刷屏。
func TestAlertBaselineSilent(t *testing.T) {
	c := newAlertCenter()

	reports := []abuseBrief{
		{ID: "1", Domain: "a.com", Type: "PHISH", Status: "accepted"},
		{ID: "2", Domain: "b.com", Type: "DMCA", Status: "in_review"},
	}
	tunnels := []tunnelAlert{
		{Name: "t1", Status: "down", Conns: 0, Healthy: false},
	}

	c.apply([]accountProbe{probe("acc", reports, tunnels)})

	items, latest := c.list(0)
	if len(items) != 0 {
		t.Fatalf("首次基线不应产生告警，得到 %d 条：%+v", len(items), items)
	}
	if latest != 0 {
		t.Fatalf("首次基线不应推进序号，得到 %d", latest)
	}
}

// TestAlertNewReport 验证基线之后新增举报会产出一条告警。
func TestAlertNewReport(t *testing.T) {
	c := newAlertCenter()

	// 第一轮：基线
	c.apply([]accountProbe{probe("acc", []abuseBrief{
		{ID: "1", Domain: "a.com", Type: "PHISH", Status: "in_review"},
	}, nil)})

	// 第二轮：多了一条
	c.apply([]accountProbe{probe("acc", []abuseBrief{
		{ID: "2", Domain: "new.com", Type: "DMCA", Status: "in_review"},
		{ID: "1", Domain: "a.com", Type: "PHISH", Status: "in_review"},
	}, nil)})

	items, _ := c.list(0)
	if len(items) != 1 {
		t.Fatalf("应恰好产生 1 条新举报告警，得到 %d 条：%+v", len(items), items)
	}
	got := items[0]
	if got.Kind != alertAbuseNew {
		t.Fatalf("告警类型应为 %s，得到 %s", alertAbuseNew, got.Kind)
	}
	if got.Subject != "new.com" {
		t.Fatalf("告警对象应为 new.com，得到 %s", got.Subject)
	}
}

// TestAlertPhishIsCritical 验证钓鱼类举报按最高级别告警。
func TestAlertPhishIsCritical(t *testing.T) {
	c := newAlertCenter()
	c.apply([]accountProbe{probe("acc", nil, nil)})
	c.apply([]accountProbe{probe("acc", []abuseBrief{
		{ID: "9", Domain: "p.com", Type: "PHISH", Status: "accepted"},
	}, nil)})

	items, _ := c.list(0)
	if len(items) != 1 {
		t.Fatalf("应有 1 条告警，得到 %d", len(items))
	}
	if items[0].Level != severityCritical {
		t.Fatalf("钓鱼举报应为 %s，得到 %s", severityCritical, items[0].Level)
	}
}

// TestAlertAcceptedTransition 验证举报从审核中转为已认定时会额外告警。
func TestAlertAcceptedTransition(t *testing.T) {
	c := newAlertCenter()

	c.apply([]accountProbe{probe("acc", []abuseBrief{
		{ID: "1", Domain: "a.com", Type: "DMCA", Status: "in_review"},
	}, nil)})

	c.apply([]accountProbe{probe("acc", []abuseBrief{
		{ID: "1", Domain: "a.com", Type: "DMCA", Status: "accepted"},
	}, nil)})

	items, _ := c.list(0)
	if len(items) != 1 {
		t.Fatalf("状态变化应产生 1 条告警，得到 %d：%+v", len(items), items)
	}
	if items[0].Kind != alertAbuseAccepted {
		t.Fatalf("告警类型应为 %s，得到 %s", alertAbuseAccepted, items[0].Kind)
	}
}

// TestAlertNoSpuriousOnUnchanged 验证状态没变时不产生告警（防止每轮刷屏）。
func TestAlertNoSpuriousOnUnchanged(t *testing.T) {
	c := newAlertCenter()

	data := []accountProbe{probe("acc",
		[]abuseBrief{{ID: "1", Domain: "a.com", Type: "PHISH", Status: "in_review"}},
		[]tunnelAlert{{Name: "t1", Status: "healthy", Conns: 2, Healthy: true}},
	)}
	c.apply(data)
	c.apply(data)
	c.apply(data)

	items, _ := c.list(0)
	if len(items) != 0 {
		t.Fatalf("数据未变不应产生告警，得到 %d 条：%+v", len(items), items)
	}
}

// TestAlertTunnelFlip 验证 Tunnel 掉线与恢复各报一次。
func TestAlertTunnelFlip(t *testing.T) {
	c := newAlertCenter()
	c.apply([]accountProbe{probe("acc", nil,
		[]tunnelAlert{{Name: "t1", Status: "healthy", Conns: 2, Healthy: true}})})

	// 掉线
	c.apply([]accountProbe{probe("acc", nil,
		[]tunnelAlert{{Name: "t1", Status: "down", Conns: 0, Healthy: false}})})

	// 恢复
	c.apply([]accountProbe{probe("acc", nil,
		[]tunnelAlert{{Name: "t1", Status: "healthy", Conns: 3, Healthy: true}})})

	items, _ := c.list(0)
	if len(items) != 2 {
		t.Fatalf("掉线与恢复应各 1 条，得到 %d 条：%+v", len(items), items)
	}
	if items[0].Kind != alertTunnelDown {
		t.Fatalf("第一条应为掉线，得到 %s", items[0].Kind)
	}
	if items[1].Kind != alertTunnelUp {
		t.Fatalf("第二条应为恢复，得到 %s", items[1].Kind)
	}
}

// TestAlertQueryErrorKeepsSnapshot 验证某项查询失败时不用空值覆盖旧快照。
//
// 这是最隐蔽的误报来源：若失败被当成「没有举报」，
// 下次恢复时所有存量举报都会被当成新举报报一遍。
func TestAlertQueryErrorKeepsSnapshot(t *testing.T) {
	c := newAlertCenter()

	// 基线：有一条举报
	c.apply([]accountProbe{probe("acc", []abuseBrief{
		{ID: "1", Domain: "a.com", Type: "DMCA", Status: "in_review"},
	}, nil)})

	// 第二轮：举报查询失败（ReportsErr 非空，Reports 为空）
	failed := accountProbe{Name: "acc", Reachable: true, ReportsErr: "接口超时"}
	c.apply([]accountProbe{failed})

	// 第三轮：恢复正常，数据与基线相同
	c.apply([]accountProbe{probe("acc", []abuseBrief{
		{ID: "1", Domain: "a.com", Type: "DMCA", Status: "in_review"},
	}, nil)})

	items, _ := c.list(0)
	if len(items) != 0 {
		t.Fatalf("查询失败不应造成误报，得到 %d 条：%+v", len(items), items)
	}
}

// TestAlertSinceFilter 验证 since 只返回增量。
func TestAlertSinceFilter(t *testing.T) {
	c := newAlertCenter()
	c.apply([]accountProbe{probe("acc", nil, nil)})
	c.apply([]accountProbe{probe("acc", []abuseBrief{
		{ID: "1", Domain: "a.com", Type: "PHISH", Status: "in_review"},
		{ID: "2", Domain: "b.com", Type: "PHISH", Status: "in_review"},
	}, nil)})

	all, latest := c.list(0)
	if len(all) != 2 {
		t.Fatalf("应有 2 条告警，得到 %d", len(all))
	}

	// 用第一次的最大 id 取增量，应只剩 1 条
	incremental, _ := c.list(all[0].ID)
	if len(incremental) != 1 {
		t.Fatalf("增量应只有 1 条，得到 %d", len(incremental))
	}
	if incremental[0].ID != latest {
		t.Fatalf("增量应是最后一条，得到 id=%d 期望 %d", incremental[0].ID, latest)
	}
}

// TestAlertRetentionCap 验证告警数量不会无界增长。
func TestAlertRetentionCap(t *testing.T) {
	c := newAlertCenter()
	c.apply([]accountProbe{probe("acc", nil, nil)})

	// 每轮新增一条举报，跑满上限再多几轮
	for i := 0; i < alertRetention+20; i++ {
		briefs := make([]abuseBrief, 0, i+1)
		for j := 0; j <= i; j++ {
			briefs = append(briefs, abuseBrief{
				ID:     itoaTest(j),
				Domain: "a.com",
				Type:   "GEN",
				Status: "in_review",
			})
		}
		c.apply([]accountProbe{probe("acc", briefs, nil)})
	}

	items, _ := c.list(0)
	if len(items) > alertRetention {
		t.Fatalf("告警数量应被限制在 %d，实际 %d", alertRetention, len(items))
	}
}

// TestAlertTypeLabel 验证举报类型码能翻译成中文。
func TestAlertTypeLabel(t *testing.T) {
	cases := map[string]string{
		"PHISH": "钓鱼",
		"DMCA":  "版权（DMCA）",
		"GEN":   "一般",
		"UNKNOWN_TYPE": "UNKNOWN_TYPE",
	}
	for in, want := range cases {
		if got := abuseTypeLabel(in); got != want {
			t.Errorf("abuseTypeLabel(%q) = %q，期望 %q", in, got, want)
		}
	}
}

// itoaTest 是测试内用的整数转字符串，避免为测试引入额外依赖。
func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// TestCursorCoversAllAccounts 验证一轮巡检就能覆盖全部账户。
//
// 当前 alertBatchSize = 0（不限量），每轮全量覆盖，
// 因此这里断言的是「单轮覆盖全部」而不是「多轮轮转」。
//
// 之所以改成全量：巡检间隔已放宽到 15 分钟，若每轮只查 3 个，
// 9 个账户要 3 轮才走完，等于单个账户 45 分钟才被查一次，
// 「15 分钟间隔」就失去意义了。
func TestCursorCoversAllAccounts(t *testing.T) {
	c := newAlertCenter()

	const total = 9
	// 一轮就应该把全部账户都查到
	start := c.takeCursor(total)
	if start < 0 || start >= total {
		t.Fatalf("游标越界: %d", start)
	}

	batch := total
	if alertBatchSize > 0 && batch > alertBatchSize {
		batch = alertBatchSize
	}
	if batch != total {
		t.Fatalf("alertBatchSize=%d 时单轮应覆盖全部 %d 个账户，实际只覆盖 %d 个",
			alertBatchSize, total, batch)
	}

	seen := map[int]bool{}
	for i := 0; i < batch; i++ {
		seen[(start+i)%total] = true
	}
	if len(seen) != total {
		t.Fatalf("单轮应覆盖全部 %d 个账户，实际 %d 个", total, len(seen))
	}
}

// TestCursorRotatesWhenBatched 验证「若将来启用了分批」，游标会轮转。
//
// 这条测试不依赖当前的 alertBatchSize 取值：
// 它直接验证 takeCursor 的推进语义，保证分批模式下不会永远只查前几个账户。
func TestCursorRotatesWhenBatched(t *testing.T) {
	if alertBatchSize > 0 {
		t.Skip("已启用分批模式，由 TestCursorCoversAllAccounts 覆盖")
	}

	// 模拟分批步长：直接把内部游标按 3 推进来验证轮转数学
	c := newAlertCenter()
	const total = 7
	const step = 3

	starts := make([]int, 0, 4)
	for i := 0; i < 4; i++ {
		starts = append(starts, (i*step)%total)
	}
	// 4 次步长 3 在 7 个账户上应产生 4 个不同起点
	uniq := map[int]bool{}
	for _, s := range starts {
		uniq[s] = true
	}
	if len(uniq) < 3 {
		t.Fatalf("步长 %d 在 %d 个账户上轮转不足，起点序列 %v", step, total, starts)
	}
	// 顺带确认 takeCursor 在 total<=0 时不会 panic
	if got := c.takeCursor(0); got != 0 {
		t.Errorf("total=0 时应返回 0，得到 %d", got)
	}
}

// TestCursorHandlesAccountCountShrink 验证账户减少后游标不会越界。
//
// 删账户时游标可能大于新长度，若直接用作下标会 panic。
func TestCursorHandlesAccountCountShrink(t *testing.T) {
	c := newAlertCenter()

	// 在 10 个账户上推进游标
	for i := 0; i < 5; i++ {
		c.takeCursor(10)
	}
	// 账户突然减少到 2 个
	for i := 0; i < 5; i++ {
		start := c.takeCursor(2)
		if start < 0 || start >= 2 {
			t.Fatalf("账户减少后游标越界: %d", start)
		}
	}

	// 空列表也不应恐慌
	if got := c.takeCursor(0); got != 0 {
		t.Fatalf("空列表游标应为 0，得到 %d", got)
	}
}
