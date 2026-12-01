package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// 输出上限，避免一次列表把上下文撑爆。
const maxOutput = 24000

// outputLimit 是工具输出的字符上限。
const outputLimit = maxOutput

// accountsMask 返回脱敏后的 token。
// 复用 accounts 包的实现，避免两处逻辑漂移。
func accountsMask(token string) string {
	return accounts.MaskToken(token)
}

// accountParam 是各工具共用的账户参数描述。
var accountParam = map[string]any{
	"type":        "string",
	"description": "账户名称（或 account_id）。配置了多个账户时必填；只有一个账户时可省略。",
}

var zoneParam = map[string]any{
	"type":        "string",
	"description": "域名（如 example.com）或 zone_id。",
}

// tools 返回全部工具定义。
func (s *Server) tools() []toolDefinition {
	list := s.remoteTools()
	// 管理器本地快照工具的共性（只读本地、不打 API）放在 mgrTools 里集中描述
	return append(list, s.mgrTools()...)
}

// remoteTools 返回直连 Cloudflare API 的工具定义。
func (s *Server) remoteTools() []toolDefinition {
	return []toolDefinition{
		{
			Name:        "cf_accounts",
			Description: "列出本机配置的所有 Cloudflare 账户（名称、脱敏 token、account_id、备注）。用于确认当前可操作哪些账户，以及账户名该怎么写。不返回完整 token。",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "cf_request",
			Description: "对 Cloudflare REST API 发起任意请求，可跨账户切换。先调 GET 探索，再用 POST/PATCH/PUT/DELETE 修改。path 使用 /client/v4 之后的部分，例如 \"/accounts/{account_id}/cfd_tunnel\"（占位符自动替换）。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"account": accountParam,
					"method": map[string]any{
						"type":        "string",
						"enum":        []string{"GET", "POST", "PUT", "PATCH", "DELETE"},
						"description": "HTTP 方法，默认 GET。",
					},
					"path": map[string]any{
						"type":        "string",
						"description": "API 路径，不含 /client/v4，例如 \"/accounts/{account_id}/tokens/verify\"。",
					},
					"query": map[string]any{"type": "object", "description": "查询参数对象，可选。"},
					"body":  map[string]any{"type": "object", "description": "请求体对象（POST/PUT/PATCH 时使用），可选。"},
				},
				"required": []string{"path"},
			},
		},
		{
			Name:        "cf_tunnels",
			Description: "列出指定账户下的 Cloudflare Tunnel（含 id、名称、状态、类型、连接数）。status 可用于判断连接健康度。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"account": accountParam,
					"status": map[string]any{
						"type":        "string",
						"enum":        []string{"healthy", "degraded", "down", "inactive"},
						"description": "按状态过滤，可选。",
					},
					"name": map[string]any{"type": "string", "description": "按名称过滤，可选。"},
				},
			},
		},
		{
			Name:        "cf_tunnel_config",
			Description: "读取某个 Tunnel 的 ingress 配置（公网主机名 → 本地服务的映射规则）。注意：只有 config_src 为 cloudflare（远程管理）的 Tunnel 才有服务端配置；local 模式的配置在机器本地的 config.yml 里。参数 tunnel 可传名称或 UUID。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"account": accountParam,
					"tunnel":  map[string]any{"type": "string", "description": "Tunnel 名称或 UUID。"},
				},
				"required": []string{"tunnel"},
			},
		},
		{
			Name:        "cf_dns_list",
			Description: "列出某个域名下的 DNS 记录，可按名称或类型过滤。zone 可传域名或 zone_id。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"account": accountParam,
					"zone":    zoneParam,
					"name":    map[string]any{"type": "string", "description": "按记录名精确过滤，可选。"},
					"type":    map[string]any{"type": "string", "description": "按类型过滤，可选，如 A、AAAA、CNAME、TXT。"},
				},
				"required": []string{"zone"},
			},
		},
		// DNS 写入定义单独放在 dns_write.go：它是唯一会改动线上资源的工具，
		// 描述里的风险提示需要与实现同处一文件才好同步维护
		dnsWriteTool(),
		{
			Name:        "cf_abuse_reports",
			Description: "查询 Cloudflare 滥用举报。默认查「别人举报我」的记录，包含单号、域名、类型（PHISH/DMCA/THREAT 等）、状态、处置摘要。action=submitted 改为查「我提交的举报」。reports 为 null 表示当前没有生效中的举报，不是查询失败。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"account": accountParam,
					"action": map[string]any{
						"type":        "string",
						"enum":        []string{"received", "submitted"},
						"description": "received（默认）查针对本账户的举报；submitted 查本账户提交的举报。",
					},
					"status": map[string]any{
						"type":        "string",
						"enum":        []string{"accepted", "in_review"},
						"description": "received 时可按状态过滤，可选。",
					},
					"type": map[string]any{
						"type":        "string",
						"enum":        []string{"PHISH", "GEN", "THREAT", "DMCA", "EMER", "TM", "REG_WHO", "NCSEI", "NETWORK"},
						"description": "received 时可按举报类型过滤，可选。",
					},
				},
			},
		},
		{
			Name:        "cf_search",
			Description: "按关键词检索 Cloudflare API 端点，返回方法、路径、摘要与所需权限。支持中文（如「缓存」「证书」）与英文（如 dns、tunnel）。找到后用 cf_request 执行。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"keyword": map[string]any{
						"type":        "string",
						"description": "关键词，匹配路径与摘要。多词用空格分隔，全部命中才返回。留空列出全部。",
					},
					"method": map[string]any{
						"type":        "string",
						"enum":        []string{"GET", "POST", "PUT", "PATCH", "DELETE"},
						"description": "只返回指定方法，可选。",
					},
					"scope": map[string]any{
						"type":        "string",
						"enum":        []string{"accounts", "zones", "user", "global"},
						"description": "只看某一作用域，可选。",
					},
					"limit": map[string]any{
						"type":        "number",
						"description": "最多返回条数，默认 30，上限 200。",
					},
				},
			},
		},
	}
}

// ─── 工具实现 ────────────────────────────────────────────

// toolAccounts 列出全部账户，token 脱敏。
func (s *Server) toolAccounts() toolCallResult {
	list, err := s.Accounts.Load()
	if err != nil {
		return textResult(fmt.Sprintf("账户数据库：%s\n错误：%v", s.Accounts.Path(), err))
	}
	if len(list) == 0 {
		return textResult("账户数据库中没有任何账户。")
	}

	var b strings.Builder
	fmt.Fprintf(&b, "账户数据库：%s\n\n", s.Accounts.Path())
	for i, a := range list {
		fmt.Fprintf(&b, "%d. %s\n", i+1, a.Name)
		fmt.Fprintf(&b, "   token=%s\n", accountsMask(a.Token))
		if a.AccountID != "" {
			fmt.Fprintf(&b, "   account_id=%s\n", a.AccountID)
		} else {
			b.WriteString("   account_id=（运行时探测）\n")
		}
		if a.IsAccountToken() {
			b.WriteString("   类型=账户级（cfat），仅限本账户\n")
		}
		if a.Note != "" {
			fmt.Fprintf(&b, "   备注=%s\n", a.Note)
		}
	}
	return textResult(truncate(b.String(), maxOutput))
}

// toolRequest 对任意端点发起请求。
func (s *Server) toolRequest(ctx context.Context, args map[string]any) toolCallResult {
	method := strings.ToUpper(argString(args, "method"))
	if method == "" {
		method = http.MethodGet
	}

	path := argString(args, "path")
	if path == "" {
		return errorResult(fmt.Errorf("必须提供 path"))
	}

	// 只读守卫（CF_READONLY）。
	//
	// 必须在这里拦：cf_request 能对任意端点发任意方法，是唯一可以绕过
	// cf_dns_write 守卫的通道。若只给写工具加守卫，只读模式就形同虚设。
	//
	// 位置刻意排在 requireAccount 之前：只读是配置层面的拒绝，
	// 与账户是否存在无关。若先解析账户，只读模式下仍会先报「账户不存在」，
	// 既误导用户（以为是账户配错了），也让守卫的覆盖面取决于账户解析结果。
	//
	// 判定用「非安全方法」而不是「方法等于写方法」：GET/HEAD/OPTIONS
	// 按 HTTP 语义不产生副作用，其余（POST/PUT/PATCH/DELETE 以及将来
	// 可能出现的任何方法）一律视为写操作拒绝——白名单更保守，
	// 漏判的代价是线上被改动，比误拒一个少见的安全方法严重得多。
	if s.ReadOnly && !isSafeHTTPMethod(method) {
		return errorResult(readOnlyRejection(method + " 请求"))
	}

	acc, err := s.requireAccount(argString(args, "account"))
	if err != nil {
		return errorResult(err)
	}

	// 路径中的 {account_id} 占位符自动替换
	if strings.Contains(path, "{account_id}") {
		id, err := s.CF.ResolveAccountID(ctx, acc)
		if err != nil {
			return errorResult(err)
		}
		path = strings.ReplaceAll(path, "{account_id}", id)
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	var query url.Values
	if q, ok := args["query"].(map[string]any); ok && len(q) > 0 {
		query = url.Values{}
		for k, v := range q {
			query.Set(k, fmt.Sprintf("%v", v))
		}
	}

	var body any
	if b, ok := args["body"]; ok {
		body = b
	}

	result, info, err := s.CF.Do(ctx, acc, cfapi.Request{
		Method: method, Path: path, Query: query, Body: body,
	})
	if err != nil {
		return errorResult(err)
	}

	payload := map[string]any{"result": json.RawMessage(result)}
	if info != nil {
		payload["result_info"] = info
	}
	text, err := marshalContent(payload)
	if err != nil {
		return errorResult(err)
	}
	return textResult(truncate(text, maxOutput))
}

// toolTunnels 列出 Tunnel。
func (s *Server) toolTunnels(ctx context.Context, args map[string]any) toolCallResult {
	acc, err := s.requireAccount(argString(args, "account"))
	if err != nil {
		return errorResult(err)
	}
	accountID, err := s.CF.ResolveAccountID(ctx, acc)
	if err != nil {
		return errorResult(err)
	}

	query := url.Values{}
	query.Set("is_deleted", "false")
	if st := argString(args, "status"); st != "" {
		query.Set("status", st)
	}
	if name := argString(args, "name"); name != "" {
		query.Set("name", name)
	}

	raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   fmt.Sprintf("/accounts/%s/cfd_tunnel", accountID),
		Query:  query,
	})
	if err != nil {
		return errorResult(err)
	}

	var list []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Status      string `json:"status"`
		TunType     string `json:"tun_type"`
		ConfigSrc   string `json:"config_src"`
		CreatedAt   string `json:"created_at"`
		Connections []struct {
			ID string `json:"id"`
		} `json:"connections"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return errorResult(fmt.Errorf("解析 Tunnel 列表失败：%w", err))
	}
	if len(list) == 0 {
		return textResult("（没有匹配的 Tunnel）")
	}

	rows := make([]map[string]any, 0, len(list))
	for _, t := range list {
		rows = append(rows, map[string]any{
			"id": t.ID, "name": t.Name, "status": t.Status,
			"tun_type": t.TunType, "config_src": t.ConfigSrc,
			"created_at": t.CreatedAt, "connections": len(t.Connections),
		})
	}
	text, err := marshalContent(rows)
	if err != nil {
		return errorResult(err)
	}
	return textResult(truncate(text, maxOutput))
}

// toolTunnelConfig 读取 ingress 配置。
func (s *Server) toolTunnelConfig(ctx context.Context, args map[string]any) toolCallResult {
	acc, err := s.requireAccount(argString(args, "account"))
	if err != nil {
		return errorResult(err)
	}
	accountID, err := s.CF.ResolveAccountID(ctx, acc)
	if err != nil {
		return errorResult(err)
	}
	tunnelID, err := s.resolveTunnelID(ctx, acc, accountID, argString(args, "tunnel"))
	if err != nil {
		return errorResult(err)
	}

	raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   fmt.Sprintf("/accounts/%s/cfd_tunnel/%s/configurations", accountID, tunnelID),
	})
	if err != nil {
		return errorResult(err)
	}

	var cfg struct {
		Source string          `json:"source"`
		Config json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return errorResult(fmt.Errorf("解析配置失败：%w", err))
	}
	if cfg.Source == "local" {
		return textResult("该 Tunnel 使用本地配置（config.yml），服务端无法读取其 ingress 规则。")
	}

	text, err := marshalContent(map[string]any{"source": cfg.Source, "config": cfg.Config})
	if err != nil {
		return errorResult(err)
	}
	return textResult(truncate(text, maxOutput))
}

// toolDNSList 列出 DNS 记录。
func (s *Server) toolDNSList(ctx context.Context, args map[string]any) toolCallResult {
	acc, err := s.requireAccount(argString(args, "account"))
	if err != nil {
		return errorResult(err)
	}
	zone := argString(args, "zone")
	if zone == "" {
		return errorResult(fmt.Errorf("必须提供 zone（域名或 zone_id）"))
	}
	zoneID, err := s.CF.ResolveZoneID(ctx, acc, zone)
	if err != nil {
		return errorResult(err)
	}

	query := url.Values{}
	query.Set("per_page", "100")
	if name := argString(args, "name"); name != "" {
		query.Set("name", name)
	}
	if typ := argString(args, "type"); typ != "" {
		query.Set("type", strings.ToUpper(typ))
	}

	raw, info, err := s.CF.Do(ctx, acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   fmt.Sprintf("/zones/%s/dns_records", zoneID),
		Query:  query,
	})
	if err != nil {
		return errorResult(err)
	}

	var records []struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Name     string `json:"name"`
		Content  string `json:"content"`
		Proxied  bool   `json:"proxied"`
		TTL      int    `json:"ttl"`
		Priority *int   `json:"priority"`
	}
	if err := json.Unmarshal(raw, &records); err != nil {
		return errorResult(fmt.Errorf("解析 DNS 记录失败：%w", err))
	}
	if len(records) == 0 {
		return textResult("（没有匹配的 DNS 记录）")
	}

	rows := make([]map[string]any, 0, len(records))
	for _, r := range records {
		item := map[string]any{
			"id": r.ID, "type": r.Type, "name": r.Name,
			"content": r.Content, "proxied": r.Proxied, "ttl": r.TTL,
		}
		if r.Priority != nil {
			item["priority"] = *r.Priority
		}
		rows = append(rows, item)
	}

	total := len(rows)
	if info != nil && info.TotalCount > 0 {
		total = info.TotalCount
	}
	text, err := marshalContent(map[string]any{
		"zone": zone, "total": total, "records": rows,
	})
	if err != nil {
		return errorResult(err)
	}
	return textResult(truncate(text, maxOutput))
}

// toolAbuseReports 查询滥用举报。
func (s *Server) toolAbuseReports(ctx context.Context, args map[string]any) toolCallResult {
	acc, err := s.requireAccount(argString(args, "account"))
	if err != nil {
		return errorResult(err)
	}
	accountID, err := s.CF.ResolveAccountID(ctx, acc)
	if err != nil {
		return errorResult(err)
	}

	action := argString(args, "action")
	if action == "" {
		action = "received"
	}

	if action == "submitted" {
		raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
			Method: http.MethodGet,
			Path:   fmt.Sprintf("/accounts/%s/abuse-reports/submitted", accountID),
		})
		if err != nil {
			return errorResult(err)
		}
		var payload struct {
			Reports []json.RawMessage `json:"reports"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			return errorResult(fmt.Errorf("解析举报列表失败：%w", err))
		}
		if len(payload.Reports) == 0 {
			return textResult("本账户尚未提交过任何举报。")
		}
		text, err := marshalContent(payload.Reports)
		if err != nil {
			return errorResult(err)
		}
		return textResult(truncate(text, maxOutput))
	}

	query := url.Values{}
	if st := argString(args, "status"); st != "" {
		query.Set("status", st)
	}
	if typ := strings.ToUpper(argString(args, "type")); typ != "" {
		query.Set("type", typ)
	}

	raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   fmt.Sprintf("/accounts/%s/abuse-reports", accountID),
		Query:  query,
	})
	if err != nil {
		return errorResult(err)
	}

	var payload struct {
		Reports []map[string]any `json:"reports"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return errorResult(fmt.Errorf("解析举报列表失败：%w", err))
	}

	// 接口在无举报时返回 reports: null，需要与查询失败区分
	if payload.Reports == nil {
		filter := ""
		if st := argString(args, "status"); st != "" {
			filter += "状态=" + st
		}
		if typ := argString(args, "type"); typ != "" {
			if filter != "" {
				filter += " "
			}
			filter += "类型=" + typ
		}
		if filter != "" {
			return textResult("本账户没有符合条件的生效举报（" + filter + "）。")
		}
		return textResult("本账户当前没有任何生效中的滥用举报。")
	}
	if len(payload.Reports) == 0 {
		return textResult("（举报列表为空）")
	}

	text, err := marshalContent(payload.Reports)
	if err != nil {
		return errorResult(err)
	}
	return textResult(truncate(text, maxOutput))
}

// resolveTunnelID 把名称或 UUID 转成 UUID。
func (s *Server) resolveTunnelID(ctx context.Context, acc accounts.Account, accountID, tunnel string) (string, error) {
	tunnel = strings.TrimSpace(tunnel)
	if tunnel == "" {
		return "", fmt.Errorf("必须提供 tunnel（名称或 UUID）")
	}
	// 已是 UUID 格式则直接返回
	if isUUID(tunnel) {
		return tunnel, nil
	}

	query := url.Values{}
	query.Set("name", tunnel)
	query.Set("is_deleted", "false")

	raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   fmt.Sprintf("/accounts/%s/cfd_tunnel", accountID),
		Query:  query,
	})
	if err != nil {
		return "", err
	}

	var list []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return "", fmt.Errorf("解析 Tunnel 列表失败：%w", err)
	}

	var exact []string
	for _, t := range list {
		if t.Name == tunnel {
			exact = append(exact, t.ID)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(exact) > 1 {
		return "", fmt.Errorf("找到多个名为「%s」的 Tunnel，请改用 UUID：%s", tunnel, strings.Join(exact, "、"))
	}
	return "", fmt.Errorf("当前账户下找不到名为「%s」的 Tunnel", tunnel)
}

// isUUID 判断是否为标准 UUID 格式。
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			isHex := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
			if !isHex {
				return false
			}
		}
	}
	return true
}
