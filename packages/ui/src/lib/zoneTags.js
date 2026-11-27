// 侧边栏账户卡片的展示逻辑。
//
// 抽成纯函数是为了让这些边界规则可被单独验证：
// 侧边栏空间极窄，"最多两个域名 tag" 这类规则一旦算错，
// 会直接撑破布局或让用户以为某个域名不存在。

// 最多显示几个域名 tag。超出的部分不列名字，只用 +N 提示。
export const MAX_ZONE_TAGS = 2

// zoneTags 计算侧边栏应展示的域名标签。
//
// 规则：
//   - 最多显示 MAX_ZONE_TAGS 个，按接口返回顺序（即域名列表的原始顺序）
//   - 超出的数量放在 overflow 里，由调用方渲染成 +N
//   - 若根本不超，overflow 为 0，不渲染 +N
//
// 为什么不显示全部：卡片高度必须稳定。域名多的账户（如 10 个）
// 若全部铺开，会把其他账户挤出视野，反而更难用。
export function zoneTags(zones, zoneCount) {
  const list = Array.isArray(zones) ? zones.filter(Boolean) : []
  const total = Number.isFinite(zoneCount) && zoneCount > list.length
    ? zoneCount
    : list.length

  const shown = list.slice(0, MAX_ZONE_TAGS)
  const hidden = Math.max(0, total - shown.length)

  return {
    shown,
    // overflow 是「没有显示出来的数量」，用于渲染 +N
    overflow: hidden,
  }
}

// hiddenZoneTitle 生成 +N 标签的悬停提示，列出未显示的部分。
//
// 需要额外提示是因为 tag 只给名字、不给数量，
// 用户想知道「还有哪些」时得有个地方能看全。
//
// 注意：后端为了控制体积只返回前 6 个域名（zonesMore 表示其余数量）。
// 因此存在「拿到 2 个名字但总数 10」的情况：
// 此时只知道还有 8 个，但不知道名字，提示要如实说明这一点，
// 而不是假装没有更多信息。
export function hiddenZoneTitle(zones, zoneCount) {
  const list = Array.isArray(zones) ? zones.filter(Boolean) : []
  const rest = list.slice(MAX_ZONE_TAGS)
  const total = Number.isFinite(zoneCount) && zoneCount > list.length
    ? zoneCount
    : list.length

  const overflow = total - MAX_ZONE_TAGS
  if (overflow <= 0) return ''

  if (rest.length > 0) {
    const unknown = total - list.length
    return unknown > 0
      ? `${rest.join('、')} 等 ${total} 个`
      : rest.join('、')
  }

  // 名字都没拿到，只能告知数量
  return `另有 ${overflow} 个域名未加载`
}
