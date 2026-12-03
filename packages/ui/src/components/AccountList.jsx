import { useEffect, useMemo, useState } from 'react'
import { api } from '@/api'
import {
  AlertTriangleIcon,
  BellRingIcon,
  CheckCircle2Icon,
  CopyIcon,
  FolderPlusIcon,
  GlobeIcon,
  ListIcon,
  MoreHorizontalIcon,
  NetworkIcon,
  PencilIcon,
  RefreshCwIcon,
  SettingsIcon,
  Trash2Icon,
  XCircleIcon,
} from 'lucide-react'
import {
  GroupDeleteDialog,
  GroupNameDialog,
  GroupSection,
  UnsortedDropZone,
  useGroupedAccounts,
} from '@/components/AccountGroups'
import { hiddenZoneTitle, zoneTags } from '@/lib/zoneTags'
import { applyLayout, writeLayout } from '@/lib/layoutCache'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Separator } from '@/components/ui/separator'
import { notifier } from '@/components/NotificationCenter'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'

// 侧边栏账户卡片。
//
// 目标：不点进去就能判断「该切到哪个账号」。因此每张卡片展示
// 邮箱、备注、域名缩略、Tunnel/举报状态与时间标记，
// 更完整的信息（全部域名、时间戳、account_id）放进 tooltip。
export function AccountList({
  accounts,
  summaries,
  activeName,
  onSelect,
  onAdd,
  onEdit,
  onDelete,
  onRefreshAccount,
  onOpenAccounts,
  onOpenSettings,
  onOpenHome,
  onHome = false,
  onAccountMoved,
}) {
  // 账户名 -> 摘要，便于卡片内直接取
  const summaryMap = useMemo(() => {
    const map = {}
    for (const s of summaries ?? []) map[s.name] = s
    return map
  }, [summaries])

  // 分组数据与拖拽状态
  const [groups, setGroups] = useState([])
  const [dragOverGroup, setDragOverGroup] = useState(null)
  const [groupDialog, setGroupDialog] = useState(null) // { mode, group }
  // 待删除的分组。非 null 时展示确认对话框。
  const [groupToDelete, setGroupToDelete] = useState(null)

  // 分组是低频变化的数据，只在挂载与账户集合变化时拉一次
  const accountKey = accounts.map((a) => a.name).join(',')
  useEffect(() => {
    let cancelled = false
    ;(async () => {
      try {
        const data = await api.groups()
        if (!cancelled) setGroups(data.groups ?? [])
      } catch {
        // 分组拉不到不影响账户列表本身，静默降级为「全部未分组」
      }
    })()
    return () => {
      cancelled = true
    }
  }, [accountKey])

  // 拖拽后的本地归属覆盖：账户名 -> 目标 groupId。
  //
  // 为什么不只依赖父组件重新拉 accounts：
  // 拖拽是一次高频、要求即时反馈的交互，等一次网络往返再刷新
  // 会让用户觉得「拖了没反应」。这里先本地记账，界面立刻正确，
  // 父组件的刷新回来后数据一致，覆盖表自然失效。
  const [movedGroups, setMovedGroups] = useState({})

  // 把本地覆盖合并进账户列表，供分组计算使用。
  // 覆盖只在「服务端数据还没跟上」时有意义：一旦 accounts 里
  // 该账户的 groupId 已等于目标值，就按服务端为准，
  // 避免用过期的本地状态盖住后续的其它修改。
  const effectiveAccounts = useMemo(() => {
    // 先用本地布局缓存补齐排序与分组：
    // /api/accounts 返回前也能按用户自定义顺序渲染，
    // 不会出现「先按字母序闪一下再跳」。
    const withLayout = applyLayout(accounts)
    if (Object.keys(movedGroups).length === 0) return withLayout
    return withLayout.map((a) => {
      const target = movedGroups[a.name]
      if (target === undefined) return a
      // 服务端已是目标值，覆盖可退休
      if ((a.groupId ?? 0) === target) return a
      return { ...a, groupId: target }
    })
  }, [accounts, movedGroups])

  // 服务端数据已经跟上后，清理掉不再需要的覆盖项
  useEffect(() => {
    setMovedGroups((prev) => {
      const keys = Object.keys(prev)
      if (keys.length === 0) return prev
      const stale = keys.filter((name) => {
        const acc = accounts.find((a) => a.name === name)
        // 账户不存在，或服务端已是目标值，都可以移除
        return !acc || (acc.groupId ?? 0) === prev[name]
      })
      if (stale.length === 0) return prev
      const next = { ...prev }
      for (const k of stale) delete next[k]
      return next
    })
  }, [accounts])

  // 把服务端数据写回本地布局缓存，供下次首屏直接按自定义顺序渲染
  useEffect(() => {
    if (accounts.length > 0) writeLayout(accounts)
  }, [accounts])

  const { unsorted, byGroup, children, roots } = useGroupedAccounts(effectiveAccounts, groups)

  // 提交一次拖放结果。
  //
  // name       被拖动的账户
  // groupId    目标分组（0 = 顶层）
  // beforeName 要插到这个账户之前；null 表示不按 before 定位
  // afterName  要插到这个账户之后；两者都为 null 时追加到末尾
  //
  // 为什么需要 before/after：只记录「属于哪个组」不够。
  // 用户拖到两张卡片之间时，期望的落点是具体位置，
  // 而不是组末尾。这里据此重算整个受影响组的 position 序列。
  async function handleDropAccount(name, groupId, beforeName = null, afterName = null) {
    const acc = accounts.find((a) => a.name === name)
    if (!acc) return

    const targetList = (byGroup.get(groupId) ?? []).filter((a) => a.name !== name)

    // 计算新的完整顺序
    const ordered = [...targetList]
    let insertAt = ordered.length
    if (beforeName) {
      const idx = ordered.findIndex((a) => a.name === beforeName)
      if (idx >= 0) insertAt = idx
    } else if (afterName) {
      const idx = ordered.findIndex((a) => a.name === afterName)
      if (idx >= 0) insertAt = idx + 1
    }
    ordered.splice(insertAt, 0, acc)

    // 顺序没变就不必提交（例如拖回原位）
    const before = (byGroup.get(groupId) ?? []).map((a) => a.name).join('|')
    const after = ordered.map((a) => a.name).join('|')
    const sameGroup = (movedGroups[name] ?? acc.groupId ?? 0) === groupId
    if (sameGroup && before === after) return

    // 乐观更新：先本地改归属，界面立即反映
    setMovedGroups((prev) => ({ ...prev, [name]: groupId }))

    // 整组重排后统一提交，position 从 1 连续递增。
    // 只提交受影响的一组，不动其它分组，减少写入量。
    const items = ordered.map((a, i) => ({
      name: a.name,
      groupId,
      position: i + 1,
    }))

    try {
      await api.reorderAccounts(items)
      await reloadGroups()
      onAccountMoved?.()
    } catch (err) {
      notifier.error('移动账户失败', err.message)
      // 失败必须回滚本地覆盖，否则界面会停留在服务端并未保存的状态
      setMovedGroups((prev) => {
        const next = { ...prev }
        delete next[name]
        return next
      })
      await reloadGroups()
      onAccountMoved?.()
    }
  }

  async function reloadGroups() {
    try {
      const data = await api.groups()
      setGroups(data.groups ?? [])
    } catch {
      // 忽略：下一次账户变更会重试
    }
  }

  async function handleToggleGroup(group) {
    const next = !group.collapsed
    // 先本地切换，交互立即有反馈
    setGroups((prev) => prev.map((g) => (g.id === group.id ? { ...g, collapsed: next } : g)))
    try {
      await api.updateGroup(group.id, { collapsed: next })
    } catch (err) {
      // 失败则回滚
      setGroups((prev) => prev.map((g) => (g.id === group.id ? { ...g, collapsed: !next } : g)))
      notifier.error('保存折叠状态失败', err.message)
    }
  }

  async function handleCreateGroup(name, parentID = 0) {
    await api.createGroup(name, parentID)
    await reloadGroups()
    notifier.success('已创建分组', name)
  }

  async function handleRenameGroup(group, name) {
    await api.updateGroup(group.id, { name })
    await reloadGroups()
    notifier.success('已重命名分组', name)
  }

  // 移动分组的层级。
  //
  // 失败原因（层级超限、形成环）都是用户可理解的规则限制，
  // 直接展示服务端消息，不吞成「操作失败」。
  async function handleMoveGroup(id, newParentID) {
    try {
      await api.moveGroup(id, newParentID)
      await reloadGroups()
      notifier.success('已移动文件夹', newParentID === 0 ? '移到顶级' : '已移入目标文件夹')
    } catch (err) {
      notifier.error('移动失败', err.message)
    }
  }

  // 请求删除分组：先弹确认，不直接删。
  //
  // 删除分组会把组内账户移回顶层，是一次不可撤销的批量结构调整。
  // 下拉菜单和右键菜单都用这个入口，统一走确认。
  function requestDeleteGroup(group) {
    setGroupToDelete(group)
  }

  async function handleDeleteGroup(group) {
    try {
      await api.deleteGroup(group.id)
      await reloadGroups()
      onAccountMoved?.()
      notifier.success('已删除分组', `${group.name}：组内账户已移回顶层`)
    } catch (err) {
      notifier.error('删除分组失败', err.message)
    } finally {
      setGroupToDelete(null)
    }
  }

  // 拖到某张账户卡片上：与该账户组成新分组，或移入它所在的分组。
  //
  // 这是比「先建文件夹再拖入」更自然的整理方式：
  // 「把两个账户放到一起」这个动作本身就表达了分组意图。
  async function handleDropOnAccount(draggedName, targetAccount) {
    const targetGroup = targetAccount.groupId ?? 0

    // 目标已在分组里 → 直接加入那个分组，不重复建
    if (targetGroup > 0) {
      await handleDropAccount(draggedName, targetGroup)
      return
    }

    // 双方都未分组 → 新建一个分组把两者放进去。
    //
    // 组名用「未命名分组」而不是目标账户名：
    // 用账户名会让分组名和组内账户名重复，看起来像重复渲染；
    // 明确叫「未命名」能提示用户这是刚建的、值得改个名字。
    const baseName = '未命名分组'
    let group
    try {
      group = await api.createGroup(baseName)
    } catch {
      // 重名时带序号，避免直接失败打断整理动作
      let created = null
      for (let i = 2; i <= 20 && !created; i++) {
        try {
          created = await api.createGroup(`${baseName} ${i}`)
        } catch {
          // 继续尝试下一个序号
        }
      }
      if (!created) {
        notifier.error('创建分组失败', '已有太多同名分组，请先整理')
        return
      }
      group = created
    }

    const created = group.group
    if (!created?.id) {
      notifier.error('创建分组失败', '返回数据不完整')
      return
    }

    // 把两个账户一起放进去：先乐观更新，界面立即成形
    setMovedGroups((prev) => ({
      ...prev,
      [draggedName]: created.id,
      [targetAccount.name]: created.id,
    }))

    try {
      await api.reorderAccounts([
        { name: targetAccount.name, groupId: created.id, position: 0 },
        { name: draggedName, groupId: created.id, position: 1 },
      ])
      await reloadGroups()
      onAccountMoved?.()
      notifier.success(`已创建分组「${created.name}」`, '两个账户已归入该分组')
    } catch (err) {
      notifier.error('归入分组失败', err.message)
      setMovedGroups((prev) => {
        const next = { ...prev }
        delete next[draggedName]
        delete next[targetAccount.name]
        return next
      })
      await reloadGroups()
      onAccountMoved?.()
    }
  }

  // 拖放到某张卡片上的目标高亮
  const [dropTargetName, setDropTargetName] = useState(null)

  // 单个账户卡片的渲染函数，供未分组区和各分组复用
  const renderCard = (account) => (
    <AccountCard
      key={account.name}
      account={account}
      summary={summaryMap[account.name]}
      active={account.name === activeName}
      onSelect={() => onSelect(account.name)}
      onEdit={() => onEdit(account)}
      onDelete={() => onDelete(account)}
      onRefresh={() => onRefreshAccount?.(account)}
      onOpenAccounts={onOpenAccounts}
      onMoveToGroup={(groupId) => handleDropAccount(account.name, groupId)}
      onDropAccount={handleDropAccount}
      onDropOnAccount={handleDropOnAccount}
      dropTargetName={dropTargetName}
      setDropTargetName={setDropTargetName}
      groups={groups}
      draggable
    />
  )

  // 递归渲染一个分组节点：自身 + 子分组 + 组内账户。
  //
  // 递归而非展开成扁平列表，是因为折叠状态本身就是层级的：
  // 父分组收起时，整棵子树都不该渲染。
  const renderGroupNode = (group) => {
    const childGroups = children.get(group.id) ?? []
    // 已到最大层级的不能再往里加子级。
    // 与后端 GroupMaxDepth 保持一致；这里只控制按钮是否可点，
    // 真正的限制由服务端强制。
    const canNest = (group.depth ?? 1) < 3

    return (
      <GroupSection
        key={group.id}
        group={group}
        accounts={byGroup.get(group.id) ?? []}
        childGroups={childGroups}
        renderAccount={renderCard}
        renderChildGroup={renderGroupNode}
        onToggle={() => handleToggleGroup(group)}
        onRename={() => setGroupDialog({ mode: 'rename', group })}
        onDelete={() => requestDeleteGroup(group)}
        onCreateGroup={(parentID) => setGroupDialog({ mode: 'create', group: null, parentID })}
        onMoveGroup={handleMoveGroup}
        onDropAccount={handleDropAccount}
        dragOverGroup={dragOverGroup}
        setDragOverGroup={setDragOverGroup}
        canNest={canNest}
      />
    )
  }

  return (
    <aside className="group/sidebar flex w-72 shrink-0 flex-col border-r bg-sidebar text-sidebar-foreground">
      {/* 首页入口：全账户举报通告。放在最上方，因为它是最常用的入口 */}
      <div className="px-2 pt-2">
        <Button
          variant={onHome ? 'secondary' : 'ghost'}
          size="sm"
          className="w-full justify-start gap-2"
          onClick={onOpenHome}
        >
          <BellRingIcon className="size-4" />
          举报通告
        </Button>
      </div>
      <div className="flex items-center justify-between px-4 py-2">
        <h2 className="text-xs font-semibold tracking-wide text-muted-foreground uppercase">
          账户（{accounts.length}）
        </h2>
        <div className="flex items-center gap-0.5">
          <Button
            variant="ghost"
            size="icon-xs"
            aria-label="新建分组"
            title="新建分组"
            onClick={() => setGroupDialog({ mode: 'create', group: null })}
          >
            <FolderPlusIcon />
          </Button>
          <Button
            variant="ghost"
            size="icon-xs"
            aria-label="打开账号列表页面"
            title="账号列表"
            onClick={onOpenAccounts}
          >
            <ListIcon />
          </Button>
          <Button variant="ghost" size="sm" onClick={onAdd}>
            + 添加
          </Button>
        </div>
      </div>

      <Separator />

      {/* min-h-0 不可缺少：flex 子项的 min-height 默认是 auto，
          账户一多这里就会被内容撑高，反过来把整页框架顶破，
          变成整个窗口滚动而不是侧边栏自己滚动。 */}
      <ScrollArea className="min-h-0 flex-1">
        <nav className="p-2">
          {accounts.length === 0 ? (
            <p className="px-2 py-6 text-center text-xs text-muted-foreground">
              尚未配置任何账户
              <br />
              点击上方「添加」创建
            </p>
          ) : (
            <div className="flex flex-col gap-1.5">
              {/* 分组区：递归渲染整棵树，从顶级开始 */}
              {roots.map(renderGroupNode)}

              {/* 未分组区。拖到这里即移出分组。
                  始终渲染：所有账户都在分组里时，它仍是唯一的「拖出」落点，
                  隐藏掉会让用户无法把账户从文件夹里拖回顶层。 */}
              <UnsortedDropZone
                onDropAccount={handleDropAccount}
                active={Boolean(dragOverGroup) && dragOverGroup === 0}
                empty={unsorted.length === 0}
              >
                {unsorted.map(renderCard)}
              </UnsortedDropZone>
            </div>
          )}
        </nav>
      </ScrollArea>

      {/* 侧边栏底部：设置入口。
          数据库路径等运行环境信息已移到设置页，这里只留一个稳定入口，
          不再占用可换行的大块空间。 */}
      <Separator />
      <div className="shrink-0 p-2">
        <Button
          variant="ghost"
          size="sm"
          className="w-full justify-start gap-2 text-muted-foreground"
          onClick={onOpenSettings}
          aria-label="打开设置"
        >
          <SettingsIcon className="size-4" />
          设置
        </Button>
      </div>

      <GroupNameDialog
        open={groupDialog !== null}
        mode={groupDialog?.mode}
        initial={groupDialog?.group?.name}
        // 新建子文件夹时把父级名字带进对话框，用户能确认建在哪里
        parentName={
          groupDialog?.parentID
            ? (groups.find((g) => g.id === groupDialog.parentID)?.name ?? '')
            : ''
        }
        onClose={() => setGroupDialog(null)}
        onSubmit={async (name) => {
          if (groupDialog?.mode === 'rename') {
            await handleRenameGroup(groupDialog.group, name)
          } else {
            await handleCreateGroup(name, groupDialog?.parentID ?? 0)
          }
        }}
      />
      <GroupDeleteDialog
        open={groupToDelete !== null}
        group={groupToDelete}
        accountCount={groupToDelete ? (byGroup.get(groupToDelete.id) ?? []).length : 0}
        onClose={() => setGroupToDelete(null)}
        onConfirm={() => handleDeleteGroup(groupToDelete)}
      />
    </aside>
  )
}

function AccountCard({
  account,
  summary,
  active,
  onSelect,
  onEdit,
  onDelete,
  onRefresh,
  onOpenAccounts,
  onMoveToGroup,
  onDropAccount,
  onDropOnAccount,
  dropTargetName,
  setDropTargetName,
  groups = [],
  draggable = false,
}) {
  const email = summary?.email || ''
  // 右键菜单的屏幕坐标，null 表示关闭
  const [menuPos, setMenuPos] = useState(null)
  // 拖拽时给源卡片一个视觉提示
  const [dragging, setDragging] = useState(false)
  const remark = summary?.remark || ''
  const zoneCount = summary?.zoneCount ?? 0
  const zones = summary?.zones ?? []
  const tunnelCount = summary?.tunnelCount ?? 0
  const healthyTunnels = summary?.healthyTunnels ?? 0
  const abuseCount = summary?.abuseReportCount ?? 0
  const abuseHasPending = summary?.abuseHasPending ?? false
  const reachable = summary?.reachable ?? true
  // 摘要还没加载完时不要展示 0，否则会误导
  const loaded = Boolean(summary)
  // 最多两个域名 tag，超出用 +N 概括
  const tagInfo = zoneTags(zones, zoneCount)

  // 作为「被拖入的目标」：把别的账户拖到这张卡上。
  //
  // 依据鼠标在卡片内的垂直位置区分意图：
  //   上半部 → 插到本卡片之前（精确排序）
  //   下半部 → 插到本卡片之后
  // 这样既能精确排序，又保留了「拖到未分组账户上自动建组」的行为：
  // 只有整张卡都未分组、且用户落在卡片中部时，才走建组逻辑。
  const isDropTarget = dropTargetName === account.name
  const [dropEdge, setDropEdge] = useState(null) // 'before' | 'after' | 'group'

  const dropHandlers = {
    onDragOver: (e) => {
      // 只接受账户拖拽
      if (!e.dataTransfer.types.includes('text/account-name')) return
      e.preventDefault()
      e.stopPropagation()
      e.dataTransfer.dropEffect = 'move'

      const rect = e.currentTarget.getBoundingClientRect()
      const ratio = (e.clientY - rect.top) / rect.height

      // 未分组账户：中部区域表达「与它组队」的意图
      const isUngrouped = (account.groupId ?? 0) === 0
      let edge
      if (isUngrouped && ratio > 0.3 && ratio < 0.7) {
        edge = 'group'
      } else {
        edge = ratio < 0.5 ? 'before' : 'after'
      }

      setDropEdge(edge)
      setDropTargetName?.(account.name)
    },
    onDragLeave: (e) => {
      if (!e.currentTarget.contains(e.relatedTarget)) {
        setDropEdge(null)
        setDropTargetName?.((cur) => (cur === account.name ? null : cur))
      }
    },
    onDrop: (e) => {
      e.preventDefault()
      e.stopPropagation()
      const edge = dropEdge
      setDropEdge(null)
      setDropTargetName?.(null)

      const dragged = e.dataTransfer.getData('text/account-name')
      // 拖到自己身上没有意义
      if (!dragged || dragged === account.name) return

      if (edge === 'group') {
        onDropOnAccount?.(dragged, account)
        return
      }

      // 精确排序：插到本卡片之前/之后，沿用本卡片的分组归属
      const gid = account.groupId ?? 0
      if (edge === 'before') {
        onDropAccount?.(dragged, gid, account.name)
      } else {
        // 插到本卡片之后 = 插到下个兄弟之前；没有下一个就追加
        onDropAccount?.(dragged, gid, null, account.name)
      }
    },
  }

  return (
    <>
      <ContextMenuPanel
        open={menuPos !== null}
        x={menuPos?.x}
        y={menuPos?.y}
        account={account}
        onClose={() => setMenuPos(null)}
        onSelect={onSelect}
        onRefresh={onRefresh}
        onEdit={onEdit}
        onDelete={onDelete}
        onOpenAccounts={onOpenAccounts}
        summary={summary}
      />
      {/* 插入位置指示线：拖到卡片上边缘/下边缘时显示，让落点可预期 */}
      <div className="relative">
        {isDropTarget && dropEdge === 'before' ? (
          <div className="pointer-events-none absolute inset-x-0 -top-px z-10 h-0.5 rounded-full bg-primary" />
        ) : null}
        {isDropTarget && dropEdge === 'after' ? (
          <div className="pointer-events-none absolute inset-x-0 -bottom-px z-10 h-0.5 rounded-full bg-primary" />
        ) : null}
        <Tooltip>
          <TooltipTrigger
            render={
              <div
                className={`group cursor-pointer rounded-lg border px-2 py-1.5 transition-colors ${
                  dragging ? 'opacity-40' : ''
                } ${
                  isDropTarget && dropEdge === 'group'
                    ? 'border-primary ring-2 ring-primary/40'
                    : active
                      ? 'border-primary/40 bg-sidebar-accent'
                      : 'border-transparent hover:border-border hover:bg-sidebar-accent/60'
                }`}
                draggable={draggable}
                {...dropHandlers}
                onDragStart={(e) => {
                  // 用自定义 MIME 传递账户名，避免与文件拖拽等场景混淆
                  e.dataTransfer.setData('text/account-name', account.name)
                  e.dataTransfer.effectAllowed = 'move'
                  setDragging(true)
                }}
                onDragEnd={() => setDragging(false)}
                onClick={onSelect}
                onContextMenu={(e) => {
                  e.preventDefault()
                  e.stopPropagation()
                  setMenuPos({ x: e.clientX, y: e.clientY })
                }}
                role="button"
                tabIndex={0}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault()
                    onSelect()
                  }
                }}
              />
            }
          >
            {/* 第一行：账户名 + 状态点 + 计数徽章（挤在同一行，省高度） */}
            <div className="flex items-start gap-1.5">
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-1.5">
                  <span className="truncate text-sm font-medium leading-tight">
                    {account.name}
                  </span>
                  <ReachDot reachable={reachable} loaded={loaded} />
                  {/* 计数徽章收到标题行右侧，不再单占一行 */}
                  <span className="ml-auto flex shrink-0 items-center gap-1">
                    {loaded && tunnelCount > 0 ? (
                      <Badge
                        variant={healthyTunnels > 0 ? 'secondary' : 'outline'}
                        className="h-3.5 gap-0.5 px-1 text-[9px] leading-none"
                      >
                        <NetworkIcon className="size-2" />
                        {healthyTunnels}/{tunnelCount}
                      </Badge>
                    ) : null}
                    {loaded && abuseCount > 0 ? (
                      <Badge
                        variant={abuseHasPending ? 'destructive' : 'outline'}
                        className="h-3.5 gap-0.5 px-1 text-[9px] leading-none"
                      >
                        <AlertTriangleIcon className="size-2" />
                        {abuseCount}
                      </Badge>
                    ) : null}
                  </span>
                </div>

                {/* 第二行：邮箱或备注，二选一（有备注时优先，它更能帮人定位） */}
                {remark ? (
                  <div className="mt-0.5 truncate text-[11px] leading-tight text-primary">
                    {remark}
                  </div>
                ) : email ? (
                  <div className="mt-0.5 truncate text-[11px] leading-tight text-muted-foreground">
                    {email}
                  </div>
                ) : (
                  <div className="mt-0.5 truncate font-mono text-[11px] leading-tight text-muted-foreground">
                    {account.tokenMasked}
                  </div>
                )}

                {/* 第三行：域名 tag。最多两个，超出的只用 +N 提示，不再列出名字 */}
                {loaded && zoneCount > 0 ? (
                  <div className="mt-1 flex items-center gap-1 overflow-hidden">
                    {tagInfo.shown.map((z) => (
                      <span
                        key={z}
                        className="max-w-[calc(50%-0.25rem)] shrink-0 truncate rounded border border-border/60 bg-background/60 px-1 py-px font-mono text-[10px] leading-tight text-muted-foreground"
                        title={z}
                      >
                        {z}
                      </span>
                    ))}
                    {tagInfo.overflow > 0 ? (
                      <span
                        className="shrink-0 rounded bg-muted px-1 py-px text-[10px] leading-tight text-muted-foreground"
                        title={hiddenZoneTitle(zones, zoneCount)}
                      >
                        +{tagInfo.overflow}
                      </span>
                    ) : null}
                  </div>
                ) : null}
              </div>

              {/* 菜单：独立列，不遮挡任何内容 */}
              <DropdownMenu>
                <DropdownMenuTrigger
                  render={
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      className="shrink-0 text-muted-foreground opacity-0 group-hover:opacity-100 focus:opacity-100"
                      aria-label={`${account.name} 的操作`}
                      onClick={(e) => e.stopPropagation()}
                    />
                  }
                >
                  <MoreHorizontalIcon />
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="w-36">
                  <DropdownMenuItem onClick={onEdit}>编辑账户</DropdownMenuItem>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem variant="destructive" onClick={onDelete}>
                    删除账户
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
          </TooltipTrigger>

          <TooltipContent
            side="right"
            sideOffset={10}
            className="w-80 max-w-none items-start rounded-lg border border-border bg-popover p-3 text-popover-foreground shadow-lg"
          >
            <AccountTooltip account={account} summary={summary} loaded={loaded} />
          </TooltipContent>
        </Tooltip>
      </div>
    </>
  )
}

// copyAccountInfo 复制账户信息。
//
// 优先向服务端要文本，保证与「导出」功能格式一致、且明文 token 的
// 开关逻辑只在服务端一处实现。服务端不可用时退回本地拼接的脱敏版本。
async function copyAccountInfo(account, summary, { includeToken = false } = {}) {
  let text = ''

  try {
    const res = await api.accountCopyText(account.name, { includeToken })
    text = res?.text ?? ''
  } catch {
    // 服务端不可用（例如离线）时用本地版本兜底
  }

  if (!text) {
    const lines = [
      `账户名：${account.name}`,
      `account_id：${account.accountId || '（未配置）'}`,
      `token：${account.tokenMasked}`,
      `类型：${account.kind === 'cfat' ? '账户级' : '用户级'}`,
    ]
    if (summary?.email) lines.push(`邮箱：${summary.email}`)
    if (summary?.remark) lines.push(`备注：${summary.remark}`)
    if (summary) {
      lines.push(`域名：${summary.zoneCount} 个`)
      lines.push(`Tunnel：${summary.tunnelCount} 个（${summary.healthyTunnels} 正常）`)
    }
    text = lines.join('\n')
  }

  try {
    await navigator.clipboard.writeText(text)
    notifier.success(
      includeToken ? '已复制（含明文 token）' : '已复制账户信息',
      includeToken ? '请妥善保管，勿随意外传' : account.name,
    )
  } catch {
    // 剪贴板权限被拒（非 HTTPS）时给出提示，引导改用导出
    notifier.error('复制失败', '浏览器拒绝了剪贴板访问，可改用「导出」功能')
  }
}

// 可达性指示点：绿=正常，红=token 失效或不可达，灰=未加载
function ReachDot({ reachable, loaded }) {
  if (!loaded) {
    return <span className="size-1.5 shrink-0 rounded-full bg-muted-foreground/30" />
  }
  return reachable ? (
    <span className="size-1.5 shrink-0 rounded-full bg-emerald-500" title="API 可用" />
  ) : (
    <span className="size-1.5 shrink-0 rounded-full bg-destructive" title="API 不可用" />
  )
}

// tooltip 内容：完整域名列表、全部时间戳、account_id 与各类错误。
function AccountTooltip({ account, summary, loaded }) {
  if (!loaded) {
    return <div className="text-xs text-muted-foreground">正在加载账户信息…</div>
  }

  const zones = summary.zones ?? []
  const zonesMore = summary.zonesMore ?? 0

  return (
    <div className="flex w-full flex-col gap-2.5 text-xs">
      {/* 头部 */}
      <div>
        <div className="text-sm font-semibold">{account.name}</div>
        {summary.email ? <div className="text-muted-foreground">{summary.email}</div> : null}
        {summary.remark ? (
          <div className="mt-1 rounded bg-primary/10 px-1.5 py-0.5 text-primary">
            {summary.remark}
          </div>
        ) : null}
      </div>

      <Separator />

      {/* 资源概览 */}
      <div className="flex flex-col gap-1">
        <Row
          icon={<GlobeIcon className="size-3" />}
          label="域名"
          value={`${summary.zoneCount} 个`}
        />
        <Row
          icon={<NetworkIcon className="size-3" />}
          label="Tunnel"
          value={
            summary.tunnelCount > 0
              ? `${summary.tunnelCount} 个，${summary.healthyTunnels} 个正常`
              : '无'
          }
        />
        <Row
          icon={<AlertTriangleIcon className="size-3" />}
          label="举报"
          value={
            summary.abuseReportCount > 0
              ? `${summary.abuseReportCount} 条${summary.abuseHasPending ? '（含待处理）' : ''}`
              : '无'
          }
        />
      </div>

      {/* 域名列表：tooltip 里展示全部（后端最多给 6 个，更多只给数量） */}
      {zones.length > 0 ? (
        <>
          <Separator />
          <div className="flex flex-col gap-1">
            <div className="text-muted-foreground">域名</div>
            <div className="flex flex-wrap gap-1">
              {zones.map((z) => (
                <span
                  key={z}
                  className="rounded border border-border bg-muted px-1.5 py-0.5 font-mono text-[11px] text-foreground"
                >
                  {z}
                </span>
              ))}
              {zonesMore > 0 ? (
                <span className="text-[10px] text-muted-foreground">还有 {zonesMore} 个…</span>
              ) : null}
            </div>
          </div>
        </>
      ) : null}

      <Separator />

      {/* 时间标记 */}
      <div className="flex flex-col gap-1.5 text-[11px] text-muted-foreground">
        {summary.createdAt ? (
          <div className="flex justify-between gap-2">
            <span>创建于</span>
            <span className="font-mono">{formatTime(summary.createdAt)}</span>
          </div>
        ) : null}
        {summary.updatedAt ? (
          <div className="flex justify-between gap-2">
            <span>更新于</span>
            <span className="font-mono">{formatTime(summary.updatedAt)}</span>
          </div>
        ) : null}
        {summary.lastUsedAt ? (
          <div className="flex justify-between gap-2">
            <span>最近使用</span>
            <span className="font-mono">{formatTime(summary.lastUsedAt)}</span>
          </div>
        ) : null}
        <div className="flex justify-between gap-2">
          <span>account_id</span>
          <span className="font-mono break-all">{account.accountId || '未配置'}</span>
        </div>
        <div className="flex justify-between gap-2">
          <span>token</span>
          <span className="font-mono">{account.tokenMasked}</span>
        </div>
      </div>

      {/* 错误信息：哪个模块失败就说明哪个，不掩盖 */}
      {summary.reachErr || summary.zoneError || summary.tunnelError || summary.abuseError ? (
        <>
          <Separator />
          <div className="flex flex-col gap-1 text-[11px] text-destructive">
            {summary.reachErr ? (
              <div className="flex gap-1">
                <XCircleIcon className="mt-0.5 size-3 shrink-0" />
                <span>账户不可用：{summary.reachErr}</span>
              </div>
            ) : null}
            {summary.zoneError ? (
              <div className="flex gap-1">
                <XCircleIcon className="mt-0.5 size-3 shrink-0" />
                <span>域名查询失败：{summary.zoneError}</span>
              </div>
            ) : null}
            {summary.tunnelError ? (
              <div className="flex gap-1">
                <XCircleIcon className="mt-0.5 size-3 shrink-0" />
                <span>Tunnel 查询失败：{summary.tunnelError}</span>
              </div>
            ) : null}
            {summary.abuseError ? (
              <div className="flex gap-1">
                <XCircleIcon className="mt-0.5 size-3 shrink-0" />
                <span>举报查询失败：{summary.abuseError}</span>
              </div>
            ) : null}
          </div>
        </>
      ) : (
        <div className="flex items-center gap-1 text-[11px] text-emerald-600">
          <CheckCircle2Icon className="size-3" />
          <span>全部接口正常</span>
        </div>
      )}
    </div>
  )
}

function Row({ icon, label, value }) {
  return (
    <div className="flex items-center justify-between gap-2">
      <span className="flex items-center gap-1 text-muted-foreground">
        {icon}
        {label}
      </span>
      <span className="font-mono">{value}</span>
    </div>
  )
}

// formatTime 把 RFC3339 时间转成本地可读格式，并给出相对时间提示。
function formatTime(value) {
  if (!value) return '—'
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return value
  const rel = relativeTime(d)
  return `${d.toLocaleString('zh-CN', { hour12: false })}${rel ? `（${rel}）` : ''}`
}

function relativeTime(date) {
  const diff = Date.now() - date.getTime()
  if (diff < 0) return ''
  const min = Math.floor(diff / 60_000)
  if (min < 1) return '刚刚'
  if (min < 60) return `${min} 分钟前`
  const hour = Math.floor(min / 60)
  if (hour < 24) return `${hour} 小时前`
  const day = Math.floor(hour / 24)
  if (day < 30) return `${day} 天前`
  const month = Math.floor(day / 30)
  if (month < 12) return `${month} 个月前`
  return `${Math.floor(month / 12)} 年前`
}

// ContextMenuPanel 是自实现的右键菜单。
//
// 没有用 shadcn 的 context-menu：它在与 Tooltip 嵌套时会触发 Base UI
// 的 render prop 冲突（error #31）并导致整页白屏。这里用一个受控的
// 浮层实现，行为可控且不依赖第三方菜单组件。
function ContextMenuPanel({
  open,
  x,
  y,
  account,
  summary,
  onClose,
  onSelect,
  onRefresh,
  onEdit,
  onDelete,
  onOpenAccounts,
}) {
  // 点击别处、按 Esc、滚动都关闭菜单
  useEffect(() => {
    if (!open) return undefined

    function handlePointerDown() {
      onClose()
    }
    function handleKeyDown(e) {
      if (e.key === 'Escape') onClose()
    }

    // 捕获阶段监听，保证点在菜单内部时也能先判断
    document.addEventListener('pointerdown', handlePointerDown, true)
    document.addEventListener('keydown', handleKeyDown)
    window.addEventListener('scroll', onClose, true)
    window.addEventListener('resize', onClose)

    return () => {
      document.removeEventListener('pointerdown', handlePointerDown, true)
      document.removeEventListener('keydown', handleKeyDown)
      window.removeEventListener('scroll', onClose, true)
      window.removeEventListener('resize', onClose)
    }
  }, [open, onClose])

  if (!open) return null

  // 简单防止菜单超出视口右下边缘
  const WIDTH = 208
  const EST_HEIGHT = 280
  const left = Math.min(x, window.innerWidth - WIDTH - 8)
  const top = Math.min(y, window.innerHeight - EST_HEIGHT - 8)

  // 菜单项统一样式，改一处即可全局生效
  const itemClass =
    'flex w-full items-center gap-2 rounded-sm px-2 py-1.5 text-left text-sm outline-hidden transition-colors hover:bg-accent hover:text-accent-foreground'

  function run(handler) {
    return () => {
      onClose()
      handler?.()
    }
  }

  return (
    <div
      className="fixed inset-0 z-50"
      // 覆盖层自身不拦截右键默认行为之外的交互
      onClick={onClose}
      onContextMenu={(e) => {
        e.preventDefault()
        onClose()
      }}
    >
      <div
        role="menu"
        data-slot="account-context-menu"
        className="absolute flex flex-col gap-0.5 rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-lg"
        style={{ left, top, width: WIDTH }}
        onClick={(e) => e.stopPropagation()}
        onPointerDown={(e) => e.stopPropagation()}
      >
        <div className="truncate px-2 py-1 text-[11px] text-muted-foreground">
          {account.name}
        </div>
        <div className="my-0.5 h-px bg-border" />

        <button type="button" className={itemClass} onClick={run(onSelect)}>
          <CheckCircle2Icon className="size-3.5" />
          切换到此账户
        </button>
        <button type="button" className={itemClass} onClick={run(onRefresh)}>
          <RefreshCwIcon className="size-3.5" />
          刷新此账户数据
        </button>

        <div className="my-0.5 h-px bg-border" />

        <button type="button" className={itemClass} onClick={run(onEdit)}>
          <PencilIcon className="size-3.5" />
          编辑账户
        </button>
        <button
          type="button"
          className={itemClass}
          onClick={run(() => copyAccountInfo(account, summary))}
        >
          <CopyIcon className="size-3.5" />
          复制账户信息（脱敏）
        </button>
        <button
          type="button"
          className={itemClass}
          onClick={run(() => copyAccountInfo(account, summary, { includeToken: true }))}
        >
          <CopyIcon className="size-3.5" />
          复制含 token<span className="ml-auto text-[10px] text-amber-600">敏感</span>
        </button>
        <button type="button" className={itemClass} onClick={run(onOpenAccounts)}>
          <ListIcon className="size-3.5" />
          查看账号列表
        </button>

        <div className="my-0.5 h-px bg-border" />

        <button
          type="button"
          className={`${itemClass} text-destructive hover:bg-destructive/10 hover:text-destructive`}
          onClick={run(onDelete)}
        >
          <Trash2Icon className="size-3.5" />
          删除账户
        </button>
      </div>
    </div>
  )
}
