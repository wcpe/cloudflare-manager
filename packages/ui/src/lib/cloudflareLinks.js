// Cloudflare Dashboard 的 token 创建入口。
//
// 用的是官方支持的「模板 URL」：把所需权限预先编码进查询参数，
// 用户点开就停在已勾选好权限的创建页，只需登录 → 确认 → 复制。
// 我们全程不接触用户的账号密码。
//
// 参考：https://developers.cloudflare.com/fundamentals/api/how-to/account-owned-token-template/

// 本平台各功能所需的最小权限集合。
//
// 权限键用的是 Cloudflare 的短键（short key），用户级 token 模板
// 只接受短键；账户级模板虽然也支持权限组 ID，但短键更直观。
const PERMISSION_SETS = {
  // 只读：域名、DNS、Tunnel、举报都能看，但改不了任何东西。
  readonly: {
    label: '只读',
    hint: '可以查看域名、DNS、Tunnel、举报，但无法修改',
    permissions: [
      { key: 'zone', type: 'read' },
      { key: 'dns', type: 'read' },
      { key: 'tunnel', type: 'read' },
      { key: 'account_settings', type: 'read' },
      { key: 'account_analytics', type: 'read' },
    ],
  },
  // 完整：本平台全部功能可用，含 DNS 增删改、Tunnel 创建删除与配置编辑。
  full: {
    label: '完整（推荐）',
    hint: 'DNS 记录增删改、Tunnel 创建与配置编辑、举报复议',
    permissions: [
      { key: 'zone', type: 'read' },
      { key: 'dns', type: 'edit' },
      { key: 'tunnel', type: 'edit' },
      { key: 'account_settings', type: 'read' },
      { key: 'account_analytics', type: 'read' },
    ],
  },
}

// buildUserTokenURL 生成用户级 token 的创建链接。
//
// accountId=* 表示对该用户可访问的全部账户生效；zoneId=all 表示全部域名。
// 如果用户只想授权单个账户，可以自己在下拉框里改。
export function buildUserTokenURL(preset = 'full', tokenName = 'Cloudflare 多账户管理') {
  const set = PERMISSION_SETS[preset] ?? PERMISSION_SETS.full
  const encoded = encodeURIComponent(JSON.stringify(set.permissions))
  const name = encodeURIComponent(tokenName)
  return (
    'https://dash.cloudflare.com/profile/api-tokens' +
    `?permissionGroupKeys=${encoded}&accountId=%2A&zoneId=all&name=${name}`
  )
}

// buildAccountTokenURL 生成账户级 token（cfat_ 前缀）的创建链接。
//
// 账户级 token 的模板 URL 不使用 accountId / zoneId 参数，
// 资源范围在创建页里由用户选择。
export function buildAccountTokenURL(preset = 'full', tokenName = 'Cloudflare 多账户管理') {
  const set = PERMISSION_SETS[preset] ?? PERMISSION_SETS.full
  const encoded = encodeURIComponent(JSON.stringify(set.permissions))
  const name = encodeURIComponent(tokenName)
  return (
    'https://dash.cloudflare.com/?to=/:account/api-tokens' +
    `&permissionGroupKeys=${encoded}&name=${name}`
  )
}

// 直接跳到该账户的 API Token 列表（不预填权限）。
// 用户已有 token 想复用时用这个。
export function buildTokenListURL() {
  return 'https://dash.cloudflare.com/?to=/:account/api-tokens'
}

// 该账户的 account_id 在 Dashboard 首页可查
export function buildAccountHomeURL() {
  return 'https://dash.cloudflare.com/'
}

export { PERMISSION_SETS }
