// 侧边栏排序与分组的本地副本。
//
// 需求是「后端记录 + 前端也记录」，两者分工：
//   - 后端（SQLite）是权威数据源，跨设备、跨浏览器一致；
//   - 前端 localStorage 是**渲染缓存**，解决两个具体问题：
//       1. 首屏在 /api/accounts 返回前就能按正确顺序渲染，
//          不会出现「先按字母序闪一下，再跳成自定义顺序」；
//       2. 拖拽后的乐观更新需要一个地方暂存，刷新页面后
//          即使网络慢也能先按上次看到的样子渲染。
//
// 一致性策略：本地缓存永远不覆盖服务端数据，只在服务端数据到达前
// 作为占位；服务端返回后立即以服务端为准并回写缓存。

const STORAGE_KEY = 'cfm:layout-v1'

// readLayout 读取本地记录的布局。
//
// 返回 { order: {name: position}, groups: {name: groupId} }。
// 任何解析失败都返回空对象——布局只是加速手段，
// 坏掉的缓存不该让侧边栏报错或空白。
export function readLayout() {
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY)
    if (!raw) return { order: {}, groups: {} }
    const parsed = JSON.parse(raw)
    return {
      order: parsed?.order && typeof parsed.order === 'object' ? parsed.order : {},
      groups: parsed?.groups && typeof parsed.groups === 'object' ? parsed.groups : {},
    }
  } catch {
    return { order: {}, groups: {} }
  }
}

// writeLayout 把当前布局写入本地缓存。
//
// 只存排序与分组归属这类布局信息，**不存任何账户内容或凭据**：
// localStorage 是同源可读的，放敏感数据等于把 token 摊开给任何脚本。
export function writeLayout(accounts) {
  try {
    const order = {}
    const groups = {}
    for (const a of accounts) {
      if (!a?.name) continue
      order[a.name] = a.position ?? 0
      groups[a.name] = a.groupId ?? 0
    }
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify({ order, groups }))
  } catch {
    // 隐私模式或配额满时写入会失败，静默忽略即可
  }
}

// applyLayout 用本地缓存给账户列表补上排序与分组。
//
// 只在服务端数据明显缺失时兜底：如果后端已经给了 position/groupId，
// 就以它为准，避免本地缓存把刚在别处改过的结果盖回去。
export function applyLayout(accounts) {
  const { order, groups } = readLayout()
  if (Object.keys(order).length === 0 && Object.keys(groups).length === 0) {
    return accounts
  }

  return accounts.map((a) => {
    if (!a?.name) return a
    const hasServerOrder = (a.position ?? 0) > 0
    const hasServerGroup = (a.groupId ?? 0) > 0
    return {
      ...a,
      // 服务端有值就用服务端的；没有才用本地缓存
      position: hasServerOrder ? a.position : (order[a.name] ?? 0),
      groupId: hasServerGroup ? a.groupId : (groups[a.name] ?? 0),
    }
  })
}

// clearLayout 清空本地布局缓存。登出时调用，避免下一个用户看到上一个的排布。
export function clearLayout() {
  try {
    window.localStorage.removeItem(STORAGE_KEY)
  } catch {
    // 忽略
  }
}
