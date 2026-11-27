package httpapi

import (
	"context"
	"testing"
)

// cachedAbuse 的字段映射测试。
//
// 这里锁住一个曾经静默失效的映射：Cloudflare 的举报时间字段是 cdate，
// 早期代码按 created 解析，于是 Created 永远是空。
// 表现是界面上「举报时间」整列显示 —，看起来像接口本来就不给时间，
// 因此不会有人报 bug——只能靠这条测试盯住。

// TestCachedAbuseParsesCdate 验证举报时间从 cdate 字段取到。
func TestCachedAbuseParsesCdate(t *testing.T) {
	stub := alertStub(
		`[]`,
		`{"reports":[
			{"id":"r1","domain":"a.example","type":"PHISH","status":"accepted",
			 "cdate":"2026-10-12T11:42:01.035705Z","has_pending_notice":false},
			{"id":"r2","domain":"b.example","type":"TM","status":"in_review",
			 "cdate":"2026-10-01T10:52:02.691783Z","has_pending_notice":true}
		]}`,
	)
	s, _ := newAlertTestServer(t, stub)

	// 缓存是包级变量，清掉避免串用例
	clearAllCaches()
	t.Cleanup(clearAllCaches)

	acc, ok, err := s.Store.Get("巡检账户")
	if err != nil || !ok {
		t.Fatalf("读取账户失败: ok=%v err=%v", ok, err)
	}

	res, err := s.cachedAbuse(context.Background(), acc, "accid1")
	if err != nil {
		t.Fatalf("查询举报失败: %v", err)
	}
	if len(res.Reports) != 2 {
		t.Fatalf("应有 2 条举报，得到 %d", len(res.Reports))
	}

	if res.Reports[0].Created == "" {
		t.Fatalf("举报时间未解析：cdate 字段可能又被错写成 created，得到空值")
	}
	if res.Reports[0].Created != "2026-10-12T11:42:01.035705Z" {
		t.Errorf("举报时间不对：%q", res.Reports[0].Created)
	}
	if res.Reports[1].Created == "" {
		t.Errorf("第二条举报时间也为空")
	}

	// has_pending_notice 为 true 时应标记待处理
	if !res.HasPending {
		t.Error("存在 has_pending_notice=true 的举报，HasPending 应为 true")
	}
}

// TestCachedAbuseStatusStillParsed 验证修复 cdate 的同时没有破坏状态映射。
func TestCachedAbuseStatusStillParsed(t *testing.T) {
	stub := alertStub(
		`[]`,
		`{"reports":[{"id":"r1","domain":"a.example","type":"PHISH",
			"status":"accepted","cdate":"2026-10-12T11:42:01Z"}]}`,
	)
	s, _ := newAlertTestServer(t, stub)

	clearAllCaches()
	t.Cleanup(clearAllCaches)

	acc, _, _ := s.Store.Get("巡检账户")
	res, err := s.cachedAbuse(context.Background(), acc, "accid1")
	if err != nil {
		t.Fatalf("查询举报失败: %v", err)
	}
	if res.Reports[0].Status != "accepted" {
		t.Errorf("状态应为 accepted，得到 %q", res.Reports[0].Status)
	}
	if !res.HasPending {
		t.Error("accepted 应使 HasPending 为 true")
	}
}
