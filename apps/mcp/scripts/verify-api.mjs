// 真实 API 连通性验证：用一个非法 token 直接打 Cloudflare，确认网络可达且错误被正确解析。
// 不验证业务逻辑，只验证「请求真的发出去了、失败响应能被翻译成人话」。
// 运行：node scripts/verify-api.mjs
const res = await fetch('https://api.cloudflare.com/client/v4/user/tokens/verify', {
  headers: { Authorization: 'Bearer cfut_invalid_token_for_probe_only' },
})
const body = await res.json().catch(() => null)

console.log('HTTP 状态：', res.status)
console.log('success 字段：', body?.success)
console.log('错误信息：', body?.errors?.[0]?.message ?? '(无)')

// 401（token 被拒）与 400（token 格式非法）都说明请求真实抵达了 Cloudflare 并返回了结构化错误
const reachable = (res.status === 401 || res.status === 400) && body?.success === false
console.log(
  reachable
    ? '\n结论：网络可达，Cloudflare 返回了结构化错误响应，错误解析逻辑可用。'
    : '\n结论：响应与预期不符，需要检查网络或 API 变更。',
)
process.exitCode = reachable ? 0 : 1
