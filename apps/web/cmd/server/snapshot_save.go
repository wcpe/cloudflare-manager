package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// CLI `--save` 的账户快照采集与持久化。
//
// 为什么这里有一份独立的采集逻辑，而不是复用 httpapi 的 summarizeAccount：
//   - 依赖方向是 cfapi → accounts，accounts 不能反向依赖 cfapi，
//     所以采集逻辑放不进 accounts 包；
//   - httpapi 那套采集深度耦合包级 ttlCache、accountProbe 与告警类型，
//     完整提升到中立包是一次大重构，超出本次范围。
//
// 因此这里直接组合现成的导出接口（cfapi.Client.Do + Store.Save*），
// 产出与 accountSummaryView 相同 JSON 形状的快照。
//
// 一致性约定（重要）：
//   本文件的 payload 字段形状必须与 internal/httpapi/handlers_summary.go 的
//   accountSummaryView 保持一致——cf_mgr_snapshot_summary / cf_find_account /
//   cf_mgr_abuse_timeline 这些读快照的工具不关心数据是 serve 巡检写的还是
//   CLI --save 写的，字段一旦漂移，同一份快照在两种来源下会长得不一样。
//   cmd/server/snapshot_save_test.go 里有形状一致性测试兜底。

// summaryZonePreviewLimit 与 httpapi 的 sidebarZonePreviewLimit 保持一致：
// 快照里只放前若干个域名做缩略，其余只给计数。
const summaryZonePreviewLimit = 6

// saveAccountSnapshot 实时采集一个账户的摘要并写入快照库。
//
// 采集 = 强制打 Cloudflare（zone/tunnel/abuse 三类）+ 更新最新快照 + 追加历史
// + 覆盖举报快照。与 serve 巡检写库用的是同一批 Store 方法，
// 因此 cf_mgr_* 工具读到的字段、口径与巡检写入的完全一致。
//
// 返回 fetchedAt（RFC3339）供调用方回显。任一数据源失败不中断整体：
// 与 httpapi 一致，降级为 payload 里的错误字段，仍写库（标记为不完整），
// 这样「部分可用」的状态也能被 cf_mgr_* 看到，而不是整次消失。
func saveAccountSnapshot(ctx context.Context, store *accounts.Store, cf *cfapi.Client, acc accounts.Account) (string, error) {
	if cf == nil {
		cf = cfapi.New()
	}

	// payload 用 map 组装，字段名严格对齐 accountSummaryView 的 json tag。
	payload := map[string]any{
		"name":      acc.Name,
		"accountId": acc.AccountID,
		"zones":     []string{},
	}
	if acc.Remark != "" {
		payload["remark"] = acc.Remark
	}
	if acc.CreatedAt != "" {
		payload["createdAt"] = acc.CreatedAt
	}
	if acc.UpdatedAt != "" {
		payload["updatedAt"] = acc.UpdatedAt
	}
	if acc.LastUsedAt != "" {
		payload["lastUsedAt"] = acc.LastUsedAt
	}
	if email := cliEmailFromAccountName(acc.Name); email != "" {
		payload["email"] = email
	}

	// 解析 accountID：cfat 账户级 token 通常已预置；用户级 token 需现解析。
	accountID := strings.TrimSpace(acc.AccountID)
	if accountID == "" {
		if resolved, err := cf.ResolveAccountID(ctx, acc); err == nil {
			accountID = resolved
		}
	}
	payload["accountId"] = accountID

	// 可达性：以账户信息接口为准。token 失效时后续查询大概率也失败。
	reachable := true
	if accountID != "" {
		if _, _, err := cf.Do(ctx, acc, cfapi.Request{
			Method: http.MethodGet,
			Path:   "/accounts/" + accountID,
		}); err != nil {
			reachable = false
			payload["reachable"] = false
			payload["reachErr"] = err.Error()
		}
	}
	if reachable {
		payload["reachable"] = true
	}

	// 域名列表。
	zoneCount := 0
	zones := []string{}
	zonesMore := 0
	if raw, _, err := cf.Do(ctx, acc, cfapi.Request{Method: http.MethodGet, Path: "/zones"}); err != nil {
		payload["zoneError"] = err.Error()
	} else {
		var zlist []struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &zlist); err != nil {
			payload["zoneError"] = "解析域名列表失败：" + err.Error()
		} else {
			zoneCount = len(zlist)
			for i, z := range zlist {
				if i >= summaryZonePreviewLimit {
					break
				}
				zones = append(zones, z.Name)
			}
			if len(zlist) > summaryZonePreviewLimit {
				zonesMore = len(zlist) - summaryZonePreviewLimit
			}
		}
	}
	payload["zoneCount"] = zoneCount
	payload["zones"] = zones
	payload["zonesMore"] = zonesMore

	// Tunnel：总数 + 健康数。健康口径与 httpapi 一致：status=healthy 且有连接。
	tunnelCount := 0
	healthyTunnels := 0
	if accountID != "" {
		if raw, _, err := cf.Do(ctx, acc, cfapi.Request{
			Method: http.MethodGet,
			Path:   "/accounts/" + accountID + "/cfd_tunnel",
			Query:  url.Values{"is_deleted": []string{"false"}},
		}); err != nil {
			payload["tunnelError"] = err.Error()
		} else {
			var tunnels []struct {
				Status      string `json:"status"`
				Connections []struct {
					ID string `json:"id"`
				} `json:"connections"`
			}
			if err := json.Unmarshal(raw, &tunnels); err != nil {
				payload["tunnelError"] = "解析 Tunnel 列表失败：" + err.Error()
			} else {
				tunnelCount = len(tunnels)
				for _, t := range tunnels {
					if t.Status == "healthy" && len(t.Connections) > 0 {
						healthyTunnels++
					}
				}
			}
		}
	}
	payload["tunnelCount"] = tunnelCount
	payload["healthyTunnels"] = healthyTunnels

	// 举报：总数 + 是否有待处理 + 明细（明细同时写 abuse_snapshots 表）。
	abuseCount := 0
	abuseHasPending := false
	abuseRows := []accounts.AbuseSnapshot{}
	if accountID != "" {
		if raw, _, err := cf.Do(ctx, acc, cfapi.Request{
			Method: http.MethodGet,
			Path:   "/accounts/" + accountID + "/abuse-reports",
		}); err != nil {
			payload["abuseError"] = err.Error()
		} else {
			var apayload struct {
				Reports []struct {
					ID               string `json:"id"`
					Domain           string `json:"domain"`
					Type             string `json:"type"`
					Status           string `json:"status"`
					Cdate            string `json:"cdate"`
					HasPendingNotice bool   `json:"has_pending_notice"`
				} `json:"reports"`
			}
			if err := json.Unmarshal(raw, &apayload); err != nil {
				payload["abuseError"] = "解析举报列表失败：" + err.Error()
			} else {
				abuseCount = len(apayload.Reports)
				for _, rep := range apayload.Reports {
					if rep.Status == "accepted" || rep.HasPendingNotice {
						abuseHasPending = true
					}
					abuseRows = append(abuseRows, accounts.AbuseSnapshot{
						AccountName: acc.Name,
						ReportID:    rep.ID,
						Domain:      rep.Domain,
						Type:        rep.Type,
						Status:      rep.Status,
						Created:     rep.Cdate,
					})
				}
			}
		}
	}
	payload["abuseReportCount"] = abuseCount
	payload["abuseHasPending"] = abuseHasPending

	// 序列化 payload，落最新快照 + 历史 + 举报快照。
	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("序列化快照失败：%w", err)
	}
	at := time.Now().UTC().Format(time.RFC3339)
	complete := reachable &&
		payload["zoneError"] == nil && payload["tunnelError"] == nil && payload["abuseError"] == nil

	if err := store.SaveSummary(accounts.SummarySnapshot{
		AccountID: accountID,
		Name:      acc.Name,
		Payload:   body,
		FetchedAt: at,
		OK:        complete,
	}); err != nil {
		return "", err
	}

	// 历史与举报快照的失败不阻断主流程：最新快照已可用，
	// 丢掉一次历史只是少一个对比点，不该让整个 --save 被判失败。
	_ = store.AppendSnapshotHistory(accounts.HistorySnapshot{
		AccountID: accountID,
		Name:      acc.Name,
		Payload:   body,
		FetchedAt: at,
		OK:        complete,
		Trigger:   accounts.TriggerManual,
	}, 200)

	if accountID != "" {
		_ = store.SaveAbuseSnapshots(accountID, acc.Name, abuseRows)
	}

	return at, nil
}

// cliEmailFromAccountName 从账户名推断邮箱，逻辑对齐 httpapi 的 emailFromAccountName。
//
// 复制而非复用：原函数是 httpapi 的未导出函数，且依赖 parseEmail。
// 这里只需要「本地账户名是否形如邮箱」这一条退化路径，量小，重写比提升更干净。
func cliEmailFromAccountName(fallback string) string {
	name := strings.TrimSpace(fallback)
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
