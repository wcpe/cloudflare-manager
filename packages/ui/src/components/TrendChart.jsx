import { useMemo, useState } from 'react'

// 轻量趋势图。
//
// 没有引入 recharts / chart.js：这些库单个就 100KB+，而这里只需要
// 「一条折线 + 面积填充 + 悬停读数」。手写 SVG 约 100 行，包体零增量。
//
// 支持双指标切换（请求量 / 流量 / 威胁），用真实的点数决定坐标。
export function TrendChart({ points, className = '' }) {
  // 可切换的指标
  const METRICS = [
    { key: 'requests', label: '请求量', format: (v) => v.toLocaleString('zh-CN') },
    { key: 'bytes', label: '流量', format: formatBytes },
    { key: 'threats', label: '威胁', format: (v) => v.toLocaleString('zh-CN') },
  ]

  const [metric, setMetric] = useState('requests')
  // 悬停索引，null 表示没悬停
  const [hover, setHover] = useState(null)

  const active = METRICS.find((m) => m.key === metric) ?? METRICS[0]

  // 图表坐标系。用固定 viewBox 配合 preserveAspectRatio 自适应宽度。
  const W = 720
  const H = 180
  const PAD = { top: 16, right: 12, bottom: 28, left: 52 }
  const innerW = W - PAD.left - PAD.right
  const innerH = H - PAD.top - PAD.bottom

  const { path, area, max, xOf } = useMemo(() => {
    if (!points || points.length === 0) {
      return { path: '', area: '', max: 0, xOf: () => 0 }
    }

    const values = points.map((p) => Number(p[metric]) || 0)
    // 全 0 时给一个 1 的底线，避免除以 0 且折线贴顶
    const maxV = Math.max(1, ...values)

    const stepX = points.length > 1 ? innerW / (points.length - 1) : 0
    const xAt = (i) => PAD.left + i * stepX
    const yAt = (v) => PAD.top + innerH - (v / maxV) * innerH

    const d = points
      .map((p, i) => {
        const v = Number(p[metric]) || 0
        return `${i === 0 ? 'M' : 'L'}${xAt(i).toFixed(1)},${yAt(v).toFixed(1)}`
      })
      .join(' ')

    // 面积填充：折线末尾垂直接到底部再回到起点
    const areaD =
      d +
      ` L${xAt(points.length - 1).toFixed(1)},${(PAD.top + innerH).toFixed(1)}` +
      ` L${PAD.left.toFixed(1)},${(PAD.top + innerH).toFixed(1)} Z`

    return { path: d, area: areaD, max: maxV, xOf: xAt }
  }, [points, metric, innerW, innerH, PAD.left, PAD.top])

  if (!points || points.length === 0) {
    return (
      <div className={`flex h-44 items-center justify-center rounded-md border border-dashed text-xs text-muted-foreground ${className}`}>
        该时间范围内没有流量数据
      </div>
    )
  }

  const last = points[points.length - 1]
  const sum = points.reduce((acc, p) => acc + (Number(p[metric]) || 0), 0)
  const hovered = hover !== null ? points[hover] : null

  return (
    <div className={className}>
      {/* 指标切换与汇总 */}
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <div className="flex gap-1">
          {METRICS.map((m) => (
            <button
              key={m.key}
              type="button"
              onClick={() => {
                setMetric(m.key)
                setHover(null)
              }}
              className={`rounded px-2 py-0.5 text-xs transition-colors ${
                metric === m.key
                  ? 'bg-primary text-primary-foreground'
                  : 'text-muted-foreground hover:bg-muted'
              }`}
            >
              {m.label}
            </button>
          ))}
        </div>
        <span className="ml-auto text-[11px] text-muted-foreground">
          合计 {active.format(sum)}
          {hovered ? ` · ${hovered.date.slice(0, 10)}: ${active.format(Number(hovered[metric]) || 0)}` : ''}
        </span>
      </div>

      {/* 折线图 */}
      <svg
        viewBox={`0 0 ${W} ${H}`}
        className="w-full"
        style={{ height: 180 }}
        preserveAspectRatio="none"
        onMouseLeave={() => setHover(null)}
        role="img"
        aria-label={`${active.label}趋势图`}
      >
        {/* 水平网格线与 Y 轴刻度 */}
        {[0, 0.5, 1].map((ratio) => {
          const y = PAD.top + innerH * (1 - ratio)
          return (
            <g key={ratio}>
              <line
                x1={PAD.left}
                y1={y}
                x2={W - PAD.right}
                y2={y}
                stroke="currentColor"
                className="text-border"
                strokeDasharray={ratio === 0 ? undefined : '3 3'}
                strokeWidth="1"
              />
              <text
                x={PAD.left - 6}
                y={y + 3}
                textAnchor="end"
                className="fill-muted-foreground"
                fontSize="9"
              >
                {active.format(Math.round(max * ratio))}
              </text>
            </g>
          )
        })}

        {/* 面积填充 + 折线 */}
        <path d={area} className="fill-primary/10" />
        <path
          d={path}
          fill="none"
          className="stroke-primary"
          strokeWidth="1.8"
          strokeLinejoin="round"
          strokeLinecap="round"
        />

        {/* 悬停竖线与数据点 */}
        {hover !== null ? (
          <>
            <line
              x1={xOf(hover)}
              y1={PAD.top}
              x2={xOf(hover)}
              y2={PAD.top + innerH}
              stroke="currentColor"
              className="text-primary"
              strokeDasharray="2 2"
              strokeWidth="1"
            />
            <circle
              cx={xOf(hover)}
              cy={
                PAD.top +
                innerH -
                ((Number(points[hover][metric]) || 0) / max) * innerH
              }
              r="3"
              className="fill-primary stroke-background"
              strokeWidth="1.5"
            />
          </>
        ) : null}

        {/* 透明热区：每个数据点一个矩形，用于捕获鼠标 */}
        {points.map((p, i) => {
          const w = innerW / Math.max(1, points.length - 1 || 1)
          return (
            <rect
              key={`hit-${i}`}
              x={xOf(i) - w / 2}
              y={PAD.top}
              width={w}
              height={innerH}
              fill="transparent"
              onMouseEnter={() => setHover(i)}
            />
          )
        })}

        {/* X 轴首尾日期 */}
        <text
          x={PAD.left}
          y={H - 8}
          textAnchor="start"
          className="fill-muted-foreground"
          fontSize="9"
        >
          {points[0].date.slice(0, 10)}
        </text>
        {points.length > 1 ? (
          <text
            x={W - PAD.right}
            y={H - 8}
            textAnchor="end"
            className="fill-muted-foreground"
            fontSize="9"
          >
            {last.date.slice(0, 10)}
          </text>
        ) : null}
      </svg>
    </div>
  )
}

// formatBytes 把字节数转成人类可读的大小。
function formatBytes(bytes) {
  if (!bytes || bytes < 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let v = bytes
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v < 10 ? v.toFixed(1) : Math.round(v)} ${units[i]}`
}

export { formatBytes }
