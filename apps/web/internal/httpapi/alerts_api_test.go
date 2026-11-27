package httpapi

import (
	"testing"
)

// 巡检告警的 HTTP 层测试。
//
// 单元测试锁住了快照比对逻辑，但接口本身的参数校验、
// 增量语义与「巡检未启用」的提示仍需要单独验证——它们是最容易被
// 后续改动悄悄破坏的部分。

// TestAlertsEmptyByDefault 验证没有告警时接口返回空列表而非 null。
func TestAlertsEmptyByDefault(t *testing.T) {
	env := newTestEnv(t)
	resp, body := env.get(t, "/api/alerts")
	if resp.StatusCode != 200 {
		t.Fatalf("状态码应为 200，得到 %d", resp.StatusCode)
	}

	alerts, ok := body["alerts"].([]any)
	if !ok {
		t.Fatalf("alerts 应是数组，得到 %T", body["alerts"])
	}
	if len(alerts) != 0 {
		t.Fatalf("初始应无告警，得到 %d 条", len(alerts))
	}
	if latest, ok := body["latest"].(float64); !ok || latest != 0 {
		t.Fatalf("latest 应为 0，得到 %v", body["latest"])
	}
	// 测试环境未启动巡检协程，应明确报告 paused
	if paused, ok := body["paused"].(bool); !ok || !paused {
		t.Fatalf("未启动巡检时 paused 应为 true，得到 %v", body["paused"])
	}
}

// TestAlertsSinceValidation 验证 since 参数校验。
func TestAlertsSinceValidation(t *testing.T) {
	env := newTestEnv(t)

	for _, bad := range []string{"abc", "-1", "1.5"} {
		resp, _ := env.get(t, "/api/alerts?since="+bad)
		if resp.StatusCode != 400 {
			t.Errorf("since=%s 应返回 400，得到 %d", bad, resp.StatusCode)
		}
	}

	// 合法值应通过
	for _, good := range []string{"0", "1", "999999"} {
		resp, _ := env.get(t, "/api/alerts?since="+good)
		if resp.StatusCode != 200 {
			t.Errorf("since=%s 应返回 200，得到 %d", good, resp.StatusCode)
		}
	}
}

// TestAlertsExposeProducedItems 验证巡检产出的告警能被读到，且 since 增量生效。
func TestAlertsExposeProducedItems(t *testing.T) {
	// 直接操作告警中心比穿过完整巡检链路更可控，
	// 巡检与 Cloudflare 的交互已由 probeAccount 的调用方覆盖。
	s := &Server{Alerts: newAlertCenter()}
	s.alertHub().apply([]accountProbe{{
		Name:      "acc1",
		Reachable: true,
	}})
	// 基线之后新增一条举报
	s.alertHub().apply([]accountProbe{{
		Name:      "acc1",
		Reachable: true,
		Reports: []abuseBrief{
			{ID: "r1", Domain: "bad.com", Type: "PHISH", Status: "accepted"},
		},
	}})

	items, latest := s.alertHub().list(0)
	if len(items) != 1 {
		t.Fatalf("应读到 1 条告警，得到 %d", len(items))
	}
	if items[0].Account != "acc1" || items[0].Subject != "bad.com" {
		t.Fatalf("告警内容不对：%+v", items[0])
	}

	// 用 latest 再取应得到空增量
	next, _ := s.alertHub().list(latest)
	if len(next) != 0 {
		t.Fatalf("用最新 id 取增量应为空，得到 %d 条", len(next))
	}
}
