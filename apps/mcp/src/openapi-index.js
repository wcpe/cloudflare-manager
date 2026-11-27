// 内置的 Cloudflare API 端点索引。
//
// 设计取舍：不把完整 OpenAPI 规范（约 28 MB）打包进来，而是只保留
// 「方法 + 路径 + 摘要 + 权限」四项，覆盖日常会用到的产品范围。
// 完整规范可以随时从 api.cloudflare.com 拉取，但作为检索用的索引，
// 这个体积（几十 KB）对启动速度和上下文都友好得多。
//
// 每项格式：[方法, 路径, 摘要, 所需权限（可选）]

export const ENDPOINTS = [
  // ── 账户 ──────────────────────────────────────────────
  ['GET', '/accounts', '列出所有账户，可用于探测 account_id', 'Account Settings:Read'],
  ['GET', '/accounts/{account_id}', '账户详情', 'Account Settings:Read'],
  ['GET', '/accounts/{account_id}/tokens', '列出账户级 API Token', 'Account API Tokens:Read'],
  ['GET', '/accounts/{account_id}/tokens/verify', '校验账户级 token 是否有效', '—'],
  ['GET', '/user/tokens/verify', '校验用户级 token 是否有效', '—'],
  ['GET', '/accounts/{account_id}/audit_logs', '查询账户审计日志', 'Audit Logs:Read'],

  // ── 域名 / Zone ───────────────────────────────────────
  ['GET', '/zones', '列出域名；用 name 参数可按域名精确查询'],
  ['GET', '/zones/{zone_id}', '域名详情'],
  ['PATCH', '/zones/{zone_id}', '修改域名设置（如暂停、开发模式）'],
  ['GET', '/zones/{zone_id}/settings', '列出域名全部设置项'],
  ['PATCH', '/zones/{zone_id}/settings/{setting}', '修改单个域名设置'],

  // ── DNS 记录 ──────────────────────────────────────────
  ['GET', '/zones/{zone_id}/dns_records', '列出 DNS 记录，支持 name/type/content 过滤'],
  ['POST', '/zones/{zone_id}/dns_records', '创建 DNS 记录', 'DNS:Edit'],
  ['GET', '/zones/{zone_id}/dns_records/{dns_record_id}', '单条 DNS 记录详情'],
  ['PATCH', '/zones/{zone_id}/dns_records/{dns_record_id}', '修改 DNS 记录（部分字段）', 'DNS:Edit'],
  ['PUT', '/zones/{zone_id}/dns_records/{dns_record_id}', '覆盖 DNS 记录（全量字段）', 'DNS:Edit'],
  ['DELETE', '/zones/{zone_id}/dns_records/{dns_record_id}', '删除 DNS 记录', 'DNS:Edit'],
  ['POST', '/zones/{zone_id}/dns_records/batch', '批量增删改 DNS 记录', 'DNS:Edit'],
  ['GET', '/zones/{zone_id}/dns_records/export', '导出 DNS 记录为 BIND 格式'],
  ['POST', '/zones/{zone_id}/dns_records/import', '导入 BIND 格式的 DNS 记录', 'DNS:Edit'],

  // ── Cloudflare Tunnel ─────────────────────────────────
  ['GET', '/accounts/{account_id}/cfd_tunnel', '列出 Tunnel，可按 name/status/is_deleted 过滤', 'Cloudflare Tunnel:Read'],
  ['POST', '/accounts/{account_id}/cfd_tunnel', '创建 Tunnel', 'Cloudflare Tunnel:Edit'],
  ['GET', '/accounts/{account_id}/cfd_tunnel/{tunnel_id}', 'Tunnel 详情'],
  ['PATCH', '/accounts/{account_id}/cfd_tunnel/{tunnel_id}', '修改 Tunnel 名称或配置来源', 'Cloudflare Tunnel:Edit'],
  ['DELETE', '/accounts/{account_id}/cfd_tunnel/{tunnel_id}', '删除 Tunnel（须无活跃连接）', 'Cloudflare Tunnel:Edit'],
  ['GET', '/accounts/{account_id}/cfd_tunnel/{tunnel_id}/configurations', '读取 Tunnel 的 ingress 配置'],
  ['PUT', '/accounts/{account_id}/cfd_tunnel/{tunnel_id}/configurations', '更新 ingress 配置（仅 cloudflare 模式）', 'Cloudflare Tunnel:Edit'],
  ['GET', '/accounts/{account_id}/cfd_tunnel/{tunnel_id}/connections', '列出 Tunnel 的活动连接'],
  ['GET', '/accounts/{account_id}/cfd_tunnel/{tunnel_id}/token', '获取 cloudflared 连接 token'],
  ['GET', '/accounts/{account_id}/tunnels/{tunnel_id}/hostnames', '列出 Tunnel 绑定的主机名'],
  ['POST', '/accounts/{account_id}/tunnels/{tunnel_id}/hostnames', '为 Tunnel 添加主机名', 'Cloudflare Tunnel:Edit'],

  // ── 滥用举报 ──────────────────────────────────────────
  ['GET', '/accounts/{account_id}/abuse-reports', '查询针对本账户的滥用举报', 'Account Abuse Protection:Read'],
  ['GET', '/accounts/{account_id}/abuse-reports/submitted', '查询本账户提交的举报'],

  // ── R2 对象存储 ───────────────────────────────────────
  ['GET', '/accounts/{account_id}/r2/buckets', '列出 R2 存储桶', 'Workers R2 Storage:Read'],
  ['POST', '/accounts/{account_id}/r2/buckets', '创建 R2 存储桶', 'Workers R2 Storage:Write'],
  ['GET', '/accounts/{account_id}/r2/buckets/{bucket_name}', '存储桶详情'],
  ['DELETE', '/accounts/{account_id}/r2/buckets/{bucket_name}', '删除 R2 存储桶', 'Workers R2 Storage:Write'],

  // ── Workers ───────────────────────────────────────────
  ['GET', '/accounts/{account_id}/workers/scripts', '列出 Workers 脚本', 'Workers Scripts:Read'],
  ['PUT', '/accounts/{account_id}/workers/scripts/{script_name}', '上传或更新 Worker 脚本', 'Workers Scripts:Write'],
  ['DELETE', '/accounts/{account_id}/workers/scripts/{script_name}', '删除 Worker 脚本', 'Workers Scripts:Write'],
  ['GET', '/accounts/{account_id}/workers/routes', '列出 Worker 路由'],
  ['POST', '/accounts/{account_id}/workers/routes', '创建 Worker 路由', 'Workers Routes:Write'],

  // ── KV ────────────────────────────────────────────────
  ['GET', '/accounts/{account_id}/storage/kv/namespaces', '列出 KV 命名空间', 'Workers KV Storage:Read'],
  ['POST', '/accounts/{account_id}/storage/kv/namespaces', '创建 KV 命名空间', 'Workers KV Storage:Write'],
  ['GET', '/accounts/{account_id}/storage/kv/namespaces/{namespace_id}/keys', '列出命名空间内的键'],

  // ── 页面 / Pages ──────────────────────────────────────
  ['GET', '/accounts/{account_id}/pages/projects', '列出 Pages 项目', 'Pages:Read'],
  ['GET', '/accounts/{account_id}/pages/projects/{project_name}/deployments', '列出项目部署记录'],

  // ── Zero Trust / Access ───────────────────────────────
  ['GET', '/accounts/{account_id}/access/apps', '列出 Access 应用', 'Access: Apps and Policies:Read'],
  ['POST', '/accounts/{account_id}/access/apps', '创建 Access 应用', 'Access: Apps and Policies:Edit'],
  ['GET', '/accounts/{account_id}/access/policies', '列出 Access 策略'],
  ['GET', '/accounts/{account_id}/access/groups', '列出 Access 组'],

  // ── 安全 / WAF ────────────────────────────────────────
  ['GET', '/zones/{zone_id}/rulesets', '列出域名规则集', 'Zone WAF:Read'],
  ['GET', '/accounts/{account_id}/rulesets', '列出账户级规则集'],
  ['GET', '/zones/{zone_id}/firewall/rules', '列出防火墙规则'],
  ['GET', '/zones/{zone_id}/security/events', '查询安全事件'],

  // ── 缓存 ──────────────────────────────────────────────
  ['POST', '/zones/{zone_id}/purge_cache', '清除缓存（可指定 URL、标签或全量）', 'Cache Purge'],
  ['GET', '/zones/{zone_id}/cache_level', '查询缓存级别设置'],

  // ── SSL / 证书 ────────────────────────────────────────
  ['GET', '/zones/{zone_id}/ssl/certificate_packs', '列出证书包', 'SSL and Certificates:Read'],
  ['GET', '/zones/{zone_id}/ssl', '查询 SSL 设置'],

  // ── Analytics ─────────────────────────────────────────
  ['POST', '/graphql', 'GraphQL 分析接口，查询流量、请求、威胁等统计数据', 'Analytics:Read'],

  // ── Turnstile ─────────────────────────────────────────
  ['GET', '/accounts/{account_id}/challenges/widgets', '列出 Turnstile 组件', 'Turnstile Sites:Read'],
]

// 按域名入口区分：账户级与 Zone 级
export const SCOPE_HINT = {
  '/accounts/': '账户级（需要 account_id）',
  '/zones/': '域名级（需要 zone_id）',
  '/user/': '用户级（不需要 account_id）',
  '/graphql': '全局（不需要 account_id）',
}

// 从路径推断作用域说明，用于检索结果展示
export function scopeOf(path) {
  for (const [prefix, label] of Object.entries(SCOPE_HINT)) {
    if (path.startsWith(prefix)) return label
  }
  return '全局'
}
