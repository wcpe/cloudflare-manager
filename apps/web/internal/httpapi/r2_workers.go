package httpapi

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// parseI64 把 Cloudflare 用字符串返回的数字转成 int64。
// 解析失败返回 0——用量是辅助信息，不值得为此让整个请求失败。
func parseI64(s string) int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// R2 与 Workers 的资源浏览。
//
// 能力边界（实测结论，不是假设）：
//   - R2 需要在 Cloudflare 后台显式开通。未开通时接口返回
//     10042 "Please enable R2 through the Cloudflare Dashboard"。
//     这不是错误而是账户状态，界面必须区分「未开通」与「查询失败」。
//   - Workers 的 /workers/scripts 对所有账户可用，未部署脚本时返回空数组。
//   - Workers 路由（routes）按 zone 维度返回，这里聚合到脚本上展示。

// r2Bucket 是 R2 桶的展示形态。
type r2Bucket struct {
	Name         string `json:"name"`
	CreationDate string `json:"creationDate,omitempty"`
	Location     string `json:"location,omitempty"`
	StorageClass string `json:"storageClass,omitempty"`
	Jurisdiction string `json:"jurisdiction,omitempty"`

	// 用量。需要额外一次请求，失败时留零值并由 UsageError 说明。
	ObjectCount int64  `json:"objectCount"`
	PayloadSize int64  `json:"payloadSize"`
	MetadataSize int64 `json:"metadataSize"`
	UsageError  string `json:"usageError,omitempty"`
}

// r2BucketsResponse 是桶列表接口的响应。
type r2BucketsResponse struct {
	Buckets []r2Bucket `json:"buckets"`
	// Enabled 表示该账户是否已开通 R2。
	// 未开通时 Enabled=false 且 Reason 给出 Cloudflare 的原话，
	// 前端据此显示「去后台开通」而不是报错。
	Enabled bool   `json:"enabled"`
	Reason  string `json:"reason,omitempty"`
	// Endpoint 是 S3 兼容端点，便于直接拿去配 S3 客户端
	Endpoint string `json:"endpoint,omitempty"`
}

// handleR2Buckets 列出某账户的 R2 桶。
func (s *Server) handleR2Buckets(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	accountID, err := s.CF.ResolveAccountID(r.Context(), acc)
	if err != nil {
		s.fail(w, err)
		return
	}

	resp := r2BucketsResponse{
		Buckets: []r2Bucket{},
		// S3 端点按 Cloudflare 的固定格式给出，用户可直接复制使用
		Endpoint: "https://" + accountID + ".r2.cloudflarestorage.com",
	}

	raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   "/accounts/" + accountID + "/r2/buckets",
	})
	if err != nil {
		// 10042 表示账户未开通 R2，属于正常状态而非故障
		if isR2NotEnabled(err) {
			resp.Enabled = false
			resp.Reason = "该账户尚未开通 R2。请到 Cloudflare 后台 R2 页面启用后再回来。"
			writeJSON(w, http.StatusOK, resp)
			return
		}
		s.fail(w, err)
		return
	}
	resp.Enabled = true

	var payload struct {
		Buckets []struct {
			Name         string `json:"name"`
			CreationDate string `json:"creation_date"`
		} `json:"buckets"`
	}
	if err := decode(raw, &payload); err != nil {
		writeError(w, http.StatusBadGateway, "解析 R2 桶列表失败："+err.Error())
		return
	}

	for _, b := range payload.Buckets {
		bucket := r2Bucket{Name: b.Name, CreationDate: b.CreationDate}
		// 桶详情（地域、存储类别）与用量都要单独请求。
		// 这里逐个拉：桶数量通常很少，且信息对判断成本很关键。
		s.enrichR2Bucket(r, acc, accountID, &bucket)
		resp.Buckets = append(resp.Buckets, bucket)
	}

	writeJSON(w, http.StatusOK, resp)
}

// enrichR2Bucket 为单个桶补充详情与用量。
//
// 两类失败都只写进字段、不中断整体：
// 用量接口需要额外的分析权限，没有时不该让整个列表打不开。
func (s *Server) enrichR2Bucket(r *http.Request, acc accounts.Account, accountID string, bucket *r2Bucket) {
	base := "/accounts/" + accountID + "/r2/buckets/" + url.PathEscape(bucket.Name)

	if raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   base,
	}); err == nil {
		var detail struct {
			Location     string `json:"location"`
			StorageClass string `json:"storage_class"`
			Jurisdiction string `json:"jurisdiction"`
			CreationDate string `json:"creation_date"`
		}
		if decode(raw, &detail) == nil {
			bucket.Location = detail.Location
			bucket.StorageClass = detail.StorageClass
			bucket.Jurisdiction = detail.Jurisdiction
			// 列表接口给的时间可能有，没有就用详情的
			if bucket.CreationDate == "" {
				bucket.CreationDate = detail.CreationDate
			}
		}
	}

	if raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   base + "/usage",
	}); err == nil {
		var usage struct {
			ObjectCount  string `json:"objectCount"`
			PayloadSize  string `json:"payloadSize"`
			MetadataSize string `json:"metadataSize"`
		}
		if decode(raw, &usage) == nil {
			// 用量字段是字符串形式的数字，解析失败就保持 0
			bucket.ObjectCount = parseI64(usage.ObjectCount)
			bucket.PayloadSize = parseI64(usage.PayloadSize)
			bucket.MetadataSize = parseI64(usage.MetadataSize)
		}
	} else {
		bucket.UsageError = err.Error()
	}
}

// workerScript 是 Workers 脚本的展示形态。
type workerScript struct {
	ID          string   `json:"id"`
	CreatedOn   string   `json:"createdOn,omitempty"`
	ModifiedOn  string   `json:"modifiedOn,omitempty"`
	UsageModel  string   `json:"usageModel,omitempty"`
	Handlers    []string `json:"handlers"`
	HasModules  bool     `json:"hasModules"`
	DeployedVia string   `json:"deployedVia,omitempty"`
	// Routes 是绑定到该脚本的域名路由
	Routes []string `json:"routes"`
}

// handleWorkerScripts 列出某账户的 Workers 脚本及其路由。
func (s *Server) handleWorkerScripts(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	accountID, err := s.CF.ResolveAccountID(r.Context(), acc)
	if err != nil {
		s.fail(w, err)
		return
	}

	raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   "/accounts/" + accountID + "/workers/scripts",
	})
	if err != nil {
		s.fail(w, err)
		return
	}

	var payload []struct {
		ID          string   `json:"id"`
		CreatedOn   string   `json:"created_on"`
		ModifiedOn  string   `json:"modified_on"`
		UsageModel  string   `json:"usage_model"`
		Handlers    []string `json:"handlers"`
		HasModules  bool     `json:"has_modules"`
		DeployedVia string   `json:"last_deployed_from"`
		Routes      []struct {
			Pattern string `json:"pattern"`
		} `json:"routes"`
	}
	if err := decode(raw, &payload); err != nil {
		writeError(w, http.StatusBadGateway, "解析 Workers 列表失败："+err.Error())
		return
	}

	list := make([]workerScript, 0, len(payload))
	for _, w := range payload {
		item := workerScript{
			ID: w.ID, CreatedOn: w.CreatedOn, ModifiedOn: w.ModifiedOn,
			UsageModel: w.UsageModel, HasModules: w.HasModules,
			DeployedVia: w.DeployedVia,
			Handlers:    w.Handlers,
			Routes:      []string{},
		}
		if item.Handlers == nil {
			item.Handlers = []string{}
		}
		for _, rt := range w.Routes {
			if strings.TrimSpace(rt.Pattern) != "" {
				item.Routes = append(item.Routes, rt.Pattern)
			}
		}
		list = append(list, item)
	}

	writeJSON(w, http.StatusOK, map[string]any{"scripts": list, "total": len(list)})
}

// isR2NotEnabled 判断错误是否为「R2 未开通」。
//
// Cloudflare 用 10042 表达这个状态。它与 token 失效、权限不足不同：
// 属于账户配置缺失，用户去后台点一下就能解决，因此不该按错误对待。
func isR2NotEnabled(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "10042") ||
		strings.Contains(strings.ToLower(msg), "enable r2")
}
