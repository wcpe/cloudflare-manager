// Package cfapi 是 Cloudflare REST API 的客户端。
// 移植自 Node 版的 src/api.js，核心不变：
// 身份完全由每次请求的 Authorization 头决定，因此可在同一进程内按账户切换。
package cfapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// APIBase 是 Cloudflare API 的根地址，测试时可替换。
const APIBase = "https://api.cloudflare.com/client/v4"

// 请求超时与重试参数。
const (
	defaultTimeout = 30 * time.Second
	maxGetAttempts = 3
)

// Error 是 Cloudflare API 返回的结构化错误。
type Error struct {
	Status  int
	Path    string
	Message string
	// Errors 保留 Cloudflare 原始的 errors 数组，便于排查权限问题
	Errors []APIError
}

func (e *Error) Error() string {
	if e.Status == 0 {
		return e.Message
	}
	return fmt.Sprintf("%s（HTTP %d）：%s", e.Path, e.Status, e.Message)
}

// APIError 对应 Cloudflare 错误数组的单个条目。
type APIError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// apiResponse 是 Cloudflare 统一响应信封。
type apiResponse struct {
	Result     json.RawMessage `json:"result"`
	ResultInfo *ResultInfo     `json:"result_info"`
	Success    bool            `json:"success"`
	Errors     []APIError      `json:"errors"`
}

// ResultInfo 是分页信息。
type ResultInfo struct {
	Count      int `json:"count"`
	Page       int `json:"page"`
	PerPage    int `json:"per_page"`
	TotalCount int `json:"total_count"`
}

// Request 描述一次 API 调用。
type Request struct {
	Method string
	Path   string // 不含 /client/v4 前缀，例如 /zones
	Query  url.Values
	Body   any
}

// Client 执行 Cloudflare API 请求。可安全并发使用。
type Client struct {
	HTTP    *http.Client
	BaseURL string

	// 缓存 account_id 与 zone_id，避免每次调用都额外打一次请求。
	mu         sync.RWMutex
	accountIDs map[string]string // token -> account_id
	zoneIDs    map[string]string // token + 域名 -> zone_id

	// limiter 是全局限流器：所有出站请求都要先过它。
	// 放在客户端内部而不是各调用点，是为了让新增的调用路径自动受控。
	limiter *rateLimiter
}

// New 创建一个使用默认超时的客户端。
//
// 这里刻意**不设置自定义 Transport**：http.Client 的 Transport 留空时会使用
// http.DefaultTransport，而它由标准库自动读取 HTTP_PROXY / HTTPS_PROXY /
// NO_PROXY，从而支持企业网络与本地代理（如 Clash 的 127.0.0.1:7890）。
//
// 因此「本工具支持 HTTP 代理」不是额外实现的功能，而是继承来的行为。
// 若将来确有需要自定义 Transport（连接池、TLS 参数等），必须显式复用
// http.DefaultTransport 的 Proxy 字段（或直接调 http.ProxyFromEnvironment），
// 否则会**静默**让用户的代理配置失效——那种失效只表现为「连不上 Cloudflare」，
// 极难联想到是这里改坏的。
func New() *Client {
	return &Client{
		HTTP:       &http.Client{Timeout: defaultTimeout},
		BaseURL:    APIBase,
		accountIDs: make(map[string]string),
		zoneIDs:    make(map[string]string),
		limiter:    newRateLimiter(rateLimitPerSecond, rateLimitBurst, maxConcurrent),
	}
}

// limiterOrInit 返回限流器，零值 Client（测试中常见）时按默认参数初始化。
func (c *Client) limiterOrInit() *rateLimiter {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.limiter == nil {
		c.limiter = newRateLimiter(rateLimitPerSecond, rateLimitBurst, maxConcurrent)
	}
	return c.limiter
}

// RateLimitStats 是限流器的对外可观测状态，供设置页展示。
type RateLimitStats struct {
	// PerSecond 是当前生效的平均速率（每秒请求数）。
	// 触发 429 自适应降速后它会低于配置初始值，重启才恢复。
	PerSecond float64 `json:"perSecond"`
	// Inflight 是当前正在执行的请求数。
	Inflight int `json:"inflight"`
	// ConfiguredPerSecond / ConfiguredBurst 是启动时的初始配置，
	// 与 PerSecond 对比即可看出是否发生过降速。
	ConfiguredPerSecond float64 `json:"configuredPerSecond"`
	ConfiguredBurst     int     `json:"configuredBurst"`
	// MaxConcurrent 是并发上限。
	MaxConcurrent int `json:"maxConcurrent"`
}

// RateLimitStats 返回限流器状态。零值 Client 也可安全调用。
func (c *Client) RateLimitStats() RateLimitStats {
	lim := c.limiterOrInit()
	perSec, inflight := lim.stats()
	lim.mu.Lock()
	// burst 内部是 float64（便于按比例调整），对外按整数语义展示
	burst := int(lim.burst)
	concurrent := cap(lim.sem)
	lim.mu.Unlock()
	return RateLimitStats{
		PerSecond:           perSec,
		Inflight:            inflight,
		ConfiguredPerSecond: rateLimitPerSecond,
		ConfiguredBurst:     burst,
		MaxConcurrent:       concurrent,
	}
}

// Do 对指定账户发起一次请求，返回 result 的原始 JSON。
func (c *Client) Do(ctx context.Context, acc accounts.Account, req Request) (json.RawMessage, *ResultInfo, error) {
	if acc.Token == "" {
		return nil, nil, &Error{Message: "账户缺少 token，无法调用 API"}
	}

	// 全局限流：所有出站请求先取令牌与并发槽，
	// 保证账户再多、触发点再多也不会把 Cloudflare 打出 429。
	lim := c.limiterOrInit()
	if err := lim.wait(ctx); err != nil {
		return nil, nil, &Error{Path: req.Path, Message: "等待请求配额被取消：" + err.Error()}
	}
	defer lim.release()

	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}

	endpoint := strings.TrimRight(c.baseURL(), "/") + "/" + strings.TrimPrefix(req.Path, "/")
	if len(req.Query) > 0 {
		endpoint += "?" + req.Query.Encode()
	}

	var payload []byte
	if req.Body != nil {
		encoded, err := json.Marshal(req.Body)
		if err != nil {
			return nil, nil, &Error{Path: req.Path, Message: fmt.Sprintf("请求体序列化失败：%v", err)}
		}
		payload = encoded
	}

	// 仅对 GET 重试：重放写操作可能产生意外副本
	attempts := 1
	if method == http.MethodGet {
		attempts = maxGetAttempts
	}

	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		raw, info, retryAfter, err := c.once(ctx, acc, method, endpoint, req.Path, payload)
		if err == nil {
			return raw, info, nil
		}
		lastErr = err

		// 只有限流与网络错误值得重试
		var apiErr *Error
		retryable := errors.As(err, &apiErr) && (apiErr.Status == http.StatusTooManyRequests || apiErr.Status == 0)
		if !retryable || attempt == attempts {
			break
		}

		// 被限流说明我们对形势判断有偏差，主动收敛速率。
		// 不是被动等一会儿继续按原速打——那样只会反复触发 429。
		if apiErr.Status == http.StatusTooManyRequests {
			lim.throttle()
		}

		wait := time.Duration(attempt) * 500 * time.Millisecond
		if retryAfter > 0 {
			// 服务端给了明确的 Retry-After 就照做，不要自作聪明缩短
			wait = retryAfter
		}
		select {
		case <-ctx.Done():
			return nil, nil, &Error{Path: req.Path, Message: "请求已取消"}
		case <-time.After(wait):
		}
	}
	return nil, nil, lastErr
}

// once 执行单次 HTTP 往返。
func (c *Client) once(
	ctx context.Context,
	acc accounts.Account,
	method, endpoint, path string,
	payload []byte,
) (json.RawMessage, *ResultInfo, time.Duration, error) {
	var bodyReader io.Reader
	if payload != nil {
		bodyReader = bytes.NewReader(payload)
	}

	httpReq, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return nil, nil, 0, &Error{Path: path, Message: fmt.Sprintf("构造请求失败：%v", err)}
	}
	httpReq.Header.Set("Authorization", "Bearer "+acc.Token)
	httpReq.Header.Set("Accept", "application/json")
	if payload != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return nil, nil, 0, &Error{Path: path, Message: fmt.Sprintf("请求失败：%v", err)}
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, nil, 0, &Error{Status: resp.StatusCode, Path: path, Message: fmt.Sprintf("读取响应失败：%v", err)}
	}

	// 429 的 Retry-After 需要单独取，不参与信封解析
	var retryAfter time.Duration
	if resp.StatusCode == http.StatusTooManyRequests {
		if v := resp.Header.Get("Retry-After"); v != "" {
			if secs, convErr := parseSeconds(v); convErr == nil {
				retryAfter = time.Duration(secs) * time.Second
			}
		}
	}

	var envelope apiResponse
	if len(bytes.TrimSpace(raw)) > 0 {
		if unmarshalErr := json.Unmarshal(raw, &envelope); unmarshalErr != nil {
			// 非 JSON 响应（例如网关错误页），保留片段便于排查
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return raw, nil, 0, nil
			}
			snippet := string(raw)
			if len(snippet) > 300 {
				snippet = snippet[:300]
			}
			return nil, nil, 0, &Error{
				Status:  resp.StatusCode,
				Path:    path,
				Message: strings.TrimSpace(snippet),
			}
		}
	}

	ok := resp.StatusCode >= 200 && resp.StatusCode < 300 && envelope.Success
	if !ok {
		return nil, nil, retryAfter, &Error{
			Status:  resp.StatusCode,
			Path:    path,
			Message: summarizeErrors(envelope.Errors, resp.StatusCode),
			Errors:  envelope.Errors,
		}
	}

	return envelope.Result, envelope.ResultInfo, 0, nil
}

func (c *Client) baseURL() string {
	if c.BaseURL != "" {
		return c.BaseURL
	}
	return APIBase
}

func summarizeErrors(errs []APIError, status int) string {
	if len(errs) == 0 {
		return fmt.Sprintf("HTTP %d", status)
	}
	parts := make([]string, 0, len(errs))
	for _, e := range errs {
		if e.Code != 0 {
			parts = append(parts, fmt.Sprintf("%d: %s", e.Code, e.Message))
		} else {
			parts = append(parts, e.Message)
		}
	}
	return strings.Join(parts, "；")
}

func parseSeconds(v string) (int, error) {
	var n int
	if _, err := fmt.Sscanf(strings.TrimSpace(v), "%d", &n); err != nil {
		return 0, err
	}
	return n, nil
}

// ResolveAccountID 返回账户的 account_id。
// 优先使用配置值；账户级 token（cfat_）必须显式配置，因为它无法列举所属账户。
func (c *Client) ResolveAccountID(ctx context.Context, acc accounts.Account) (string, error) {
	if acc.AccountID != "" {
		return acc.AccountID, nil
	}

	c.mu.RLock()
	cached, ok := c.accountIDs[acc.Token]
	c.mu.RUnlock()
	if ok {
		return cached, nil
	}

	// 账户级 token 调用 /accounts 只会得到空列表，提前给出可操作提示
	if acc.IsAccountToken() {
		return "", &Error{Message: fmt.Sprintf(
			"账户「%s」使用的是账户级 token（cfat_），必须在账户文件里显式填写 account_id", acc.Name)}
	}

	result, _, err := c.Do(ctx, acc, Request{Method: http.MethodGet, Path: "/accounts"})
	if err != nil {
		return "", err
	}
	var list []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(result, &list); err != nil {
		return "", &Error{Message: fmt.Sprintf("解析账户列表失败：%v", err)}
	}

	switch len(list) {
	case 0:
		return "", &Error{Message: fmt.Sprintf(
			"账户「%s」无法自动探测 account_id：token 缺少 Account Settings: Read 权限，或不属于任何账户。请在账户文件里显式填写 account_id", acc.Name)}
	case 1:
		c.mu.Lock()
		c.accountIDs[acc.Token] = list[0].ID
		c.mu.Unlock()
		return list[0].ID, nil
	default:
		names := make([]string, 0, len(list))
		for _, a := range list {
			names = append(names, fmt.Sprintf("%s(%s)", a.Name, a.ID))
		}
		return "", &Error{Message: fmt.Sprintf(
			"账户「%s」的 token 可访问多个账户（%s），请在账户文件里显式填写 account_id",
			acc.Name, strings.Join(names, "、"))}
	}
}

// ResolveZoneID 把域名或 zone_id 解析成 zone_id，结果按 token+域名 缓存。
func (c *Client) ResolveZoneID(ctx context.Context, acc accounts.Account, zone string) (string, error) {
	zone = strings.TrimSpace(zone)
	if zone == "" {
		return "", &Error{Message: "必须提供 zone（域名或 zone_id）"}
	}

	// 已是 32 位十六进制则直接当作 zone_id
	if isZoneID(zone) {
		return zone, nil
	}

	key := acc.Token + "::" + strings.ToLower(zone)
	c.mu.RLock()
	cached, ok := c.zoneIDs[key]
	c.mu.RUnlock()
	if ok {
		return cached, nil
	}

	query := url.Values{}
	query.Set("name", zone)
	query.Set("per_page", "50")

	result, _, err := c.Do(ctx, acc, Request{
		Method: http.MethodGet,
		Path:   "/zones",
		Query:  query,
	})
	if err != nil {
		return "", err
	}

	var zones []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(result, &zones); err != nil {
		return "", &Error{Message: fmt.Sprintf("解析域名列表失败：%v", err)}
	}
	for _, z := range zones {
		if strings.EqualFold(z.Name, zone) {
			c.mu.Lock()
			c.zoneIDs[key] = z.ID
			c.mu.Unlock()
			return z.ID, nil
		}
	}
	return "", &Error{Message: fmt.Sprintf(
		"在当前账户下找不到域名「%s」。请确认该域名属于「%s」，或 token 具备 Zone: Read 权限", zone, acc.Name)}
}

func isZoneID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, r := range s {
		isHex := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// DoGraphQL 调用 Cloudflare 的 GraphQL 端点。
//
// 与 Do 的区别：GraphQL 的响应体是 { data, errors }，没有 REST 的
// success / result 信封，因此不能复用 Do 的解析逻辑。
// 业务错误（HTTP 200 但 errors 非空）也在这里转成 Error，便于上层统一处理。
func (c *Client) DoGraphQL(ctx context.Context, acc accounts.Account, query string, variables map[string]any) (json.RawMessage, error) {
	if acc.Token == "" {
		return nil, &Error{Message: "账户缺少 token，无法调用 API"}
	}

	// GraphQL 同样占用 Cloudflare 的请求配额，必须走同一个限流器
	lim := c.limiterOrInit()
	if err := lim.wait(ctx); err != nil {
		return nil, &Error{Message: "等待请求配额被取消：" + err.Error()}
	}
	defer lim.release()

	body := map[string]any{"query": query}
	if variables != nil {
		body["variables"] = variables
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, &Error{Message: "序列化 GraphQL 请求失败：" + err.Error()}
	}

	endpoint := strings.TrimRight(c.baseURL(), "/") + "/graphql"
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, &Error{Message: "构造 GraphQL 请求失败：" + err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+acc.Token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, &Error{Message: "调用 GraphQL 失败：" + err.Error()}
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, &Error{Message: "读取 GraphQL 响应失败：" + err.Error()}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := string(raw)
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		return nil, &Error{
			Status:  resp.StatusCode,
			Path:    "/graphql",
			Message: strings.TrimSpace(snippet),
		}
	}

	// 检查 GraphQL 层的业务错误
	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, &Error{Message: "解析 GraphQL 响应失败：" + err.Error()}
	}
	if len(envelope.Errors) > 0 {
		msgs := make([]string, 0, len(envelope.Errors))
		for _, e := range envelope.Errors {
			msgs = append(msgs, e.Message)
		}
		return nil, &Error{
			Status:  resp.StatusCode,
			Path:    "/graphql",
			Message: strings.Join(msgs, "; "),
		}
	}

	return envelope.Data, nil
}
