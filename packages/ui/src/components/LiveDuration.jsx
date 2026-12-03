import { useEffect, useState } from 'react'

// 实时时长显示。
//
// 用纯前端的定时器每秒重算时间差，不发起任何请求 —— 服务端只在
// 列表接口里给了时间戳，客户端自己算就够了。
//
// 秒级刷新只为「刚刚连接」的场景有意义；超过 1 小时后逐秒跳动
// 反而干扰阅读，因此按量级调整刷新频率：
//   < 1 分钟   每 1 秒
//   < 1 小时   每 5 秒
//   >= 1 小时  每 30 秒
export function LiveDuration({ since, endedAt, className = '', prefix = '' }) {
  const [, tick] = useState(0)

  const end = endedAt ? new Date(endedAt).getTime() : null
  const elapsedMs = since ? Math.max(0, (end ?? Date.now()) - new Date(since).getTime()) : 0

  // 根据已持续的时长决定刷新间隔
  const interval =
    end !== null ? null : elapsedMs < 60_000 ? 1000 : elapsedMs < 3_600_000 ? 5000 : 30_000

  useEffect(() => {
    if (interval === null) return undefined
    const timer = setInterval(() => tick((n) => n + 1), interval)
    return () => clearInterval(timer)
  }, [interval])

  if (!since) {
    return <span className={className}>—</span>
  }

  return (
    <span
      className={`tabular-nums ${className}`}
      title={new Date(since).toLocaleString('zh-CN')}
    >
      {prefix}
      {formatDuration(elapsedMs)}
      {end !== null ? '（已断开）' : ''}
    </span>
  )
}

// formatDuration 把毫秒转成人类可读的时长。
// 只取两个最大单位，避免「1 天 3 小时 12 分 5 秒」这种噪音。
export function formatDuration(ms) {
  if (!ms || ms < 0) return '0 秒'

  const sec = Math.floor(ms / 1000)
  const day = Math.floor(sec / 86400)
  const hour = Math.floor((sec % 86400) / 3600)
  const min = Math.floor((sec % 3600) / 60)
  const s = sec % 60

  if (day > 0) return hour > 0 ? `${day} 天 ${hour} 小时` : `${day} 天`
  if (hour > 0) return min > 0 ? `${hour} 小时 ${min} 分` : `${hour} 小时`
  if (min > 0) return s > 0 ? `${min} 分 ${s} 秒` : `${min} 分`
  return `${s} 秒`
}
