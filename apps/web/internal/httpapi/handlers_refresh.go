package httpapi

import (
	"net/http"
	"strings"
)

// handleRefresh 强制从 Cloudflare 重新拉取并写入快照。
//
// 语义上与「清缓存」不同，这点很关键：
//   - 清缓存只是让下一次请求重新拉，本身不产生数据，也不留痕迹
//   - 刷新是主动抓一次最新数据，追加到快照历史，可供日后对比
//
// 因此这里**不清缓存**，而是标记为强制刷新后重新采集：
// 缓存里的旧值会被新结果覆盖，历史表则多出一条记录。
// 用户点「刷新」的意图是「我想看看现在什么样、和之前比有什么变化」，
// 清掉缓存反而会丢掉对比所需的基线。
//
// 支持两种粒度：
//   - 不带参数：刷新全部账户
//   - ?account=名称：只刷新该账户
func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	account := strings.TrimSpace(r.URL.Query().Get("account"))

	list, err := s.Store.Load()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if account != "" {
		// 确认账户存在，避免用户误以为刷新了一个不存在的账户
		found := false
		for _, a := range list {
			if a.Name == account {
				found = true
				break
			}
		}
		if !found {
			writeError(w, http.StatusNotFound, "账户不存在："+account)
			return
		}

		result := s.refreshAccountSnapshot(r, accountByName(list, account), TriggerRefreshManual)
		writeJSON(w, http.StatusOK, map[string]any{
			"refreshed":   true,
			"scope":       account,
			"refreshedAt": result.FetchedAt,
			"ok":          result.OK,
		})
		return
	}

	// 全部账户逐个刷新。顺序执行而非并发：
	// 每个账户要打 4 次 Cloudflare API，并发容易触发限流，
	// 而用户点一次刷新等上一两秒是可以接受的。
	results := make([]map[string]any, 0, len(list))
	for _, acc := range list {
		if r.Context().Err() != nil {
			break
		}
		res := s.refreshAccountSnapshot(r, acc, TriggerRefreshManual)
		results = append(results, map[string]any{
			"name":        acc.Name,
			"refreshedAt": res.FetchedAt,
			"ok":          res.OK,
		})
	}

	if s.Log != nil {
		s.Log.Info("已刷新账户快照", "数量", len(results), "来源", s.clientIP(r))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"refreshed": true,
		"scope":     "all",
		"results":   results,
	})
}
