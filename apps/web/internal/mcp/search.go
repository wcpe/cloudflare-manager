package mcp

import (
	"fmt"
	"strings"
)

// endpoint 是内置索引中的单个 API 端点。
type endpoint struct {
	Method  string
	Path    string
	Summary string
	Perm    string // 所需权限，空表示无需特定权限
}

// endpoints 是内置的 Cloudflare API 端点索引。
//
// 设计取舍：不打包完整 OpenAPI 规范（28 MB），只保留
// 「方法 + 路径 + 摘要 + 权限」，覆盖日常会用到的范围。
// 与 apps/mcp/src/openapi-index.js 保持同步。
var endpoints = []endpoint{
	// 账户
	{"GET", "/accounts", "列出所有账户，可用于探测 account_id", "Account Settings:Read"},
	{"GET", "/accounts/{account_id}", "账户详情", "Account Settings:Read"},
	{"GET", "/accounts/{account_id}/tokens", "列出账户级 API Token", "Account API Tokens:Read"},
	{"GET", "/accounts/{account_id}/tokens/verify", "校验账户级 token 是否有效", ""},
	{"GET", "/user/tokens/verify", "校验用户级 token 是否有效", ""},
	{"GET", "/accounts/{account_id}/audit_logs", "查询账户审计日志", "Audit Logs:Read"},

	// 域名 / Zone
	{"GET", "/zones", "列出域名；用 name 参数可按域名精确查询", ""},
	{"GET", "/zones/{zone_id}", "域名详情", ""},
	{"PATCH", "/zones/{zone_id}", "修改域名设置（如暂停、开发模式）", ""},
	{"GET", "/zones/{zone_id}/settings", "列出域名全部设置项", ""},
	{"PATCH", "/zones/{zone_id}/settings/{setting}", "修改单个域名设置", ""},

	// DNS
	{"GET", "/zones/{zone_id}/dns_records", "列出 DNS 记录，支持 name/type/content 过滤", ""},
	{"POST", "/zones/{zone_id}/dns_records", "创建 DNS 记录", "DNS:Edit"},
	{"GET", "/zones/{zone_id}/dns_records/{dns_record_id}", "单条 DNS 记录详情", ""},
	{"PATCH", "/zones/{zone_id}/dns_records/{dns_record_id}", "修改 DNS 记录（部分字段）", "DNS:Edit"},
	{"PUT", "/zones/{zone_id}/dns_records/{dns_record_id}", "覆盖 DNS 记录（全量字段）", "DNS:Edit"},
	{"DELETE", "/zones/{zone_id}/dns_records/{dns_record_id}", "删除 DNS 记录", "DNS:Edit"},
	{"POST", "/zones/{zone_id}/dns_records/batch", "批量增删改 DNS 记录", "DNS:Edit"},
	{"GET", "/zones/{zone_id}/dns_records/export", "导出 DNS 记录为 BIND 格式", ""},
	{"POST", "/zones/{zone_id}/dns_records/import", "导入 BIND 格式的 DNS 记录", "DNS:Edit"},

	// Tunnel
	{"GET", "/accounts/{account_id}/cfd_tunnel", "列出 Tunnel，可按 name/status/is_deleted 过滤", "Cloudflare Tunnel:Read"},
	{"POST", "/accounts/{account_id}/cfd_tunnel", "创建 Tunnel", "Cloudflare Tunnel:Edit"},
	{"GET", "/accounts/{account_id}/cfd_tunnel/{tunnel_id}", "Tunnel 详情", ""},
	{"PATCH", "/accounts/{account_id}/cfd_tunnel/{tunnel_id}", "修改 Tunnel 名称或配置来源", "Cloudflare Tunnel:Edit"},
	{"DELETE", "/accounts/{account_id}/cfd_tunnel/{tunnel_id}", "删除 Tunnel（须无活跃连接）", "Cloudflare Tunnel:Edit"},
	{"GET", "/accounts/{account_id}/cfd_tunnel/{tunnel_id}/configurations", "读取 Tunnel 的 ingress 配置", ""},
	{"PUT", "/accounts/{account_id}/cfd_tunnel/{tunnel_id}/configurations", "更新 ingress 配置（仅 cloudflare 模式）", "Cloudflare Tunnel:Edit"},
	{"GET", "/accounts/{account_id}/cfd_tunnel/{tunnel_id}/connections", "列出 Tunnel 的活动连接", ""},
	{"GET", "/accounts/{account_id}/cfd_tunnel/{tunnel_id}/token", "获取 cloudflared 连接 token", ""},
	{"GET", "/accounts/{account_id}/tunnels/{tunnel_id}/hostnames", "列出 Tunnel 绑定的主机名", ""},
	{"POST", "/accounts/{account_id}/tunnels/{tunnel_id}/hostnames", "为 Tunnel 添加主机名", "Cloudflare Tunnel:Edit"},

	// 滥用举报
	{"GET", "/accounts/{account_id}/abuse-reports", "查询针对本账户的滥用举报", "Account Abuse Protection:Read"},
	{"GET", "/accounts/{account_id}/abuse-reports/submitted", "查询本账户提交的举报", ""},

	// R2
	{"GET", "/accounts/{account_id}/r2/buckets", "列出 R2 存储桶", "Workers R2 Storage:Read"},
	{"POST", "/accounts/{account_id}/r2/buckets", "创建 R2 存储桶", "Workers R2 Storage:Write"},
	{"GET", "/accounts/{account_id}/r2/buckets/{bucket_name}", "存储桶详情", ""},
	{"DELETE", "/accounts/{account_id}/r2/buckets/{bucket_name}", "删除 R2 存储桶", "Workers R2 Storage:Write"},

	// Workers
	{"GET", "/accounts/{account_id}/workers/scripts", "列出 Workers 脚本", "Workers Scripts:Read"},
	{"PUT", "/accounts/{account_id}/workers/scripts/{script_name}", "上传或更新 Worker 脚本", "Workers Scripts:Write"},
	{"DELETE", "/accounts/{account_id}/workers/scripts/{script_name}", "删除 Worker 脚本", "Workers Scripts:Write"},
	{"GET", "/accounts/{account_id}/workers/routes", "列出 Worker 路由", ""},
	{"POST", "/accounts/{account_id}/workers/routes", "创建 Worker 路由", "Workers Routes:Write"},

	// KV
	{"GET", "/accounts/{account_id}/storage/kv/namespaces", "列出 KV 命名空间", "Workers KV Storage:Read"},
	{"POST", "/accounts/{account_id}/storage/kv/namespaces", "创建 KV 命名空间", "Workers KV Storage:Write"},
	{"GET", "/accounts/{account_id}/storage/kv/namespaces/{namespace_id}/keys", "列出命名空间内的键", ""},

	// Pages
	{"GET", "/accounts/{account_id}/pages/projects", "列出 Pages 项目", "Pages:Read"},
	{"GET", "/accounts/{account_id}/pages/projects/{project_name}/deployments", "列出项目部署记录", ""},

	// Zero Trust
	{"GET", "/accounts/{account_id}/access/apps", "列出 Access 应用", "Access: Apps and Policies:Read"},
	{"POST", "/accounts/{account_id}/access/apps", "创建 Access 应用", "Access: Apps and Policies:Edit"},
	{"GET", "/accounts/{account_id}/access/policies", "列出 Access 策略", ""},
	{"GET", "/accounts/{account_id}/access/groups", "列出 Access 组", ""},

	// 安全 / WAF
	{"GET", "/zones/{zone_id}/rulesets", "列出域名规则集", "Zone WAF:Read"},
	{"GET", "/accounts/{account_id}/rulesets", "列出账户级规则集", ""},
	{"GET", "/zones/{zone_id}/firewall/rules", "列出防火墙规则", ""},
	{"GET", "/zones/{zone_id}/security/events", "查询安全事件", ""},

	// 缓存
	{"POST", "/zones/{zone_id}/purge_cache", "清除缓存（可指定 URL、标签或全量）", "Cache Purge"},
	{"GET", "/zones/{zone_id}/cache_level", "查询缓存级别设置", ""},

	// SSL
	{"GET", "/zones/{zone_id}/ssl/certificate_packs", "列出证书包", "SSL and Certificates:Read"},
	{"GET", "/zones/{zone_id}/ssl", "查询 SSL 设置", ""},

	// Analytics
	{"POST", "/graphql", "GraphQL 分析接口，查询流量、请求、威胁等统计数据", "Analytics:Read"},

	// Turnstile
	{"GET", "/accounts/{account_id}/challenges/widgets", "列出 Turnstile 组件", "Turnstile Sites:Read"},
}

// scopeLabel 返回路径所属作用域的中文说明。
func scopeLabel(path string) string {
	switch {
	case strings.HasPrefix(path, "/accounts/"):
		return "账户级（需要 account_id）"
	case strings.HasPrefix(path, "/zones/"):
		return "域名级（需要 zone_id）"
	case strings.HasPrefix(path, "/user/"):
		return "用户级（不需要 account_id）"
	default:
		return "全局"
	}
}

// toolSearch 按关键词检索端点。
func (s *Server) toolSearch(args map[string]any) toolCallResult {
	keyword := strings.ToLower(argString(args, "keyword"))
	method := strings.ToUpper(argString(args, "method"))
	scope := argString(args, "scope")
	limit := argInt(args, "limit", 30)
	if limit < 1 {
		limit = 30
	}
	if limit > 200 {
		limit = 200
	}

	// 多词全部命中才算匹配
	var keywords []string
	for _, kw := range strings.Split(keyword, " ") {
		if kw = strings.TrimSpace(kw); kw != "" {
			keywords = append(keywords, kw)
		}
	}

	scopePrefixes := map[string]string{
		"accounts": "/accounts/",
		"zones":    "/zones/",
		"user":     "/user/",
	}

	var matched []endpoint
	for _, ep := range endpoints {
		if method != "" && ep.Method != method {
			continue
		}

		// global 表示不属于 accounts/zones/user 三类
		if scope == "global" {
			if strings.HasPrefix(ep.Path, "/accounts/") ||
				strings.HasPrefix(ep.Path, "/zones/") ||
				strings.HasPrefix(ep.Path, "/user/") {
				continue
			}
		} else if prefix, ok := scopePrefixes[scope]; ok {
			if !strings.HasPrefix(ep.Path, prefix) {
				continue
			}
		}

		if len(keywords) > 0 {
			haystack := strings.ToLower(ep.Method + " " + ep.Path + " " + ep.Summary + " " + ep.Perm)
			allMatch := true
			for _, kw := range keywords {
				if !strings.Contains(haystack, kw) {
					allMatch = false
					break
				}
			}
			if !allMatch {
				continue
			}
		}
		matched = append(matched, ep)
	}

	if len(matched) == 0 {
		return textResult(fmt.Sprintf(
			"没有匹配「%s」的端点。\n可尝试更短的关键词，或去掉 method/scope 过滤。也可用 cf_request 直接尝试已知路径。",
			argString(args, "keyword")))
	}

	shown := matched
	if len(shown) > limit {
		shown = shown[:limit]
	}

	var b strings.Builder
	for i, ep := range shown {
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "%s %s\n", padRight(ep.Method, 6), ep.Path)
		fmt.Fprintf(&b, "       %s\n", ep.Summary)
		fmt.Fprintf(&b, "       作用域：%s\n", scopeLabel(ep.Path))
		if ep.Perm != "" {
			fmt.Fprintf(&b, "       权限：%s\n", ep.Perm)
		}
	}

	if len(matched) > len(shown) {
		fmt.Fprintf(&b, "\n\n共 %d 条匹配，已显示前 %d 条。可缩小关键词或提高 limit。", len(matched), len(shown))
	} else {
		fmt.Fprintf(&b, "\n\n共 %d 条匹配。", len(matched))
	}

	return textResult(truncate(b.String(), outputLimit))
}

// padRight 右侧补空格到指定宽度，用于对齐输出。
func padRight(s string, width int) string {
	if len(s) >= width {
		return s
	}
	return s + strings.Repeat(" ", width-len(s))
}
