package httpapi

import (
	"net/http"
	"runtime"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// 设置页数据接口。
//
// 这里集中返回「用户需要确认的运行环境信息」：数据库位置、限流参数、
// 版本与数据规模。之所以单独做一个接口，是因为这些信息既不随账户变化、
// 也不该出现在侧边栏这种高频渲染位置——它只在用户主动打开设置时才需要。

// settingsRates 是限流器的可观测状态。
type settingsRates struct {
	// PerSecond 是当前生效的速率，429 降速后会低于配置值。
	PerSecond float64 `json:"perSecond"`
	// ConfiguredPerSecond 是启动配置值，用于对比判断是否已降速。
	ConfiguredPerSecond float64 `json:"configuredPerSecond"`
	// Inflight 是当前在飞请求数。
	Inflight int `json:"inflight"`
	// Burst 是突发上限，MaxConcurrent 是并发上限。
	Burst         int `json:"burst"`
	MaxConcurrent int `json:"maxConcurrent"`
}

// handleSettings 汇总运行环境信息。
//
// 限流状态仅在 CF 客户端支持该能力时才返回：
// 测试中常用替身实现，不应因为缺少可选能力而让整个设置页 500。
func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	// 账户数量顺带统计，用于让用户确认「服务读到的数据规模对不对」
	count := 0
	if list, err := s.Store.Load(); err == nil {
		count = len(list)
	}

	payload := map[string]any{
		// 数据库绝对路径。侧边栏原来直接展示它，现在移到设置页。
		"databasePath": s.Store.Path(),
		"version":      s.Version,
		"goVersion":    runtime.Version(),
		"platform":     runtime.GOOS + "/" + runtime.GOARCH,
		"accountCount": count,
		// 服务器当前时间，便于判断界面上的时间戳是否可信
		"serverTime": time.Now().Format(time.RFC3339),
	}

	// 限流状态。用能力断言而非改接口，避免所有测试替身都得实现它。
	if provider, ok := s.CF.(interface {
		RateLimitStats() cfapi.RateLimitStats
	}); ok {
		st := provider.RateLimitStats()
		payload["rateLimit"] = settingsRates{
			PerSecond:           st.PerSecond,
			ConfiguredPerSecond: st.ConfiguredPerSecond,
			Inflight:            st.Inflight,
			Burst:               st.ConfiguredBurst,
			MaxConcurrent:       st.MaxConcurrent,
		}
	}

	writeJSON(w, http.StatusOK, payload)
}
