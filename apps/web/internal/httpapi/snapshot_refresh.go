package httpapi

import (
	"net/http"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// 快照刷新与历史记录。
//
// 三个概念要分清：
//   - 内存缓存（ttlCache）：避免短时间内重复打 Cloudflare，秒级
//   - 最新快照（account_summaries）：一份，供界面毫秒级渲染，持久化
//   - 快照历史（account_snapshot_history）：每次抓取追加一条，用于对比
//
// 刷新 = 强制打一次 Cloudflare + 更新最新快照 + 追加历史。
// 刷新**不清内存缓存**，否则会丢掉对比基线，且下一次请求又要重打一遍。

// 快照触发来源，与 accounts 包中的常量对应。
const (
	TriggerRefreshManual  = accounts.TriggerManual
	TriggerRefreshAuto    = accounts.TriggerAuto
	TriggerRefreshInitial = accounts.TriggerInitial
)

// 每个账户保留的历史快照条数。
//
// 取 200：按每天刷新几次算，够回看一两个月；
// 再多会让对比查询变慢，而实际很少翻那么久以前的数据。
const snapshotHistoryLimit = 200

// refreshResult 是一次刷新的结果，供接口回报。
type refreshResult struct {
	FetchedAt string
	OK        bool
}

// refreshAccountSnapshot 强制重新采集某账户的摘要，并写入最新快照与历史。
//
// 内存缓存也会被这次结果覆盖：summarizeAccount 内部走缓存，
// 因此先失效该账户的派生缓存，保证拿到的是实时数据。
func (s *Server) refreshAccountSnapshot(r *http.Request, acc accounts.Account, trigger string) refreshResult {
	// 失效该账户的缓存，强制 summarizeAccount 去打 Cloudflare。
	// 注意这里失效的是「资源缓存」，不是快照——快照马上会被新数据覆盖。
	invalidateAccountCaches(acc.Name)

	view := s.summarizeAccount(r, acc)
	at := s.persistSummary(acc, view, trigger)

	return refreshResult{FetchedAt: at, OK: summaryComplete(view)}
}

// summaryComplete 判断一份摘要是否所有数据源都成功。
func summaryComplete(view accountSummaryView) bool {
	return view.Reachable &&
		view.ZoneError == "" && view.TunnelError == "" && view.AbuseError == ""
}

// accountByName 从列表中按名称查找账户。
// 找不到时返回零值，调用方需先确认存在。
func accountByName(list []accounts.Account, name string) accounts.Account {
	for _, a := range list {
		if strings.EqualFold(a.Name, name) {
			return a
		}
	}
	return accounts.Account{}
}
