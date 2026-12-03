import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  ChevronDownIcon,
  ChevronRightIcon,
  CornerUpLeftIcon,
  FolderIcon,
  FolderPlusIcon,
  MoreHorizontalIcon,
  PencilIcon,
  Trash2Icon,
} from 'lucide-react'
import { api } from '@/api'
import { notifier } from '@/components/NotificationCenter'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Input } from '@/components/ui/input'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'

// 侧边栏的分组与拖拽。
//
// 实现用的是原生 HTML5 拖放（draggable + dragover/drop），
// 没有引入 dnd-kit 之类的库：这里只需要「把卡片拖进某个分组」这一种交互，
// 引入完整拖拽库会让依赖变重，而实际用到的只是它很小的一部分。
//
// 拖放的关键取舍：
//   - 只在 drop 时提交一次，拖拽过程中不改数据；
//   - 提交失败就整体回滚到拖拽前的顺序，不给用户留下半截状态；
//   - 组内顺序用 position 表示，跨组拖拽同时改 group_id 与 position。

// GroupDropZone 是一个可接收拖放的分组容器。
//
// 支持多级：children 是下级分组，递归渲染。
// 缩进按 depth 计算而不是靠嵌套 padding 累积——
// 后者在深层会让可用宽度急剧缩小，且难以与账户卡片的缩进对齐。
export function GroupSection({
  group,
  accounts,
  childGroups = [],
  renderAccount,
  renderChildGroup,
  onToggle,
  onRename,
  onDelete,
  onCreateGroup,
  onMoveGroup,
  onDropAccount,
  dragOverGroup,
  setDragOverGroup,
  canNest = true,
}) {
  const isDragOver = dragOverGroup === group.id
  // 右键菜单的屏幕坐标，null 表示关闭
  const [menuPos, setMenuPos] = useState(null)

  // 每层缩进 12px。第 3 层累计 24px，在 288px 宽的侧边栏里仍可读。
  const indent = (Math.max(1, group.depth ?? 1) - 1) * 12

  return (
    <div
      className={`rounded-lg border transition-colors ${
        isDragOver ? 'border-primary bg-primary/5' : 'border-transparent'
      }`}
      onDragOver={(e) => {
        // 必须 preventDefault，否则浏览器不会触发 drop
        e.preventDefault()
        e.stopPropagation()
        setDragOverGroup(group.id)
      }}
      onDragLeave={(e) => {
        // 只有真正离开容器才清除高亮，
        // 在子元素之间移动会连续触发 dragleave，直接清会导致闪烁
        if (!e.currentTarget.contains(e.relatedTarget)) {
          setDragOverGroup((cur) => (cur === group.id ? null : cur))
        }
      }}
      onDrop={(e) => {
        e.preventDefault()
        e.stopPropagation()
        setDragOverGroup(null)

        // 分组被拖到这里：移动分组
        const movedGroupID = e.dataTransfer.getData('text/group-id')
        if (movedGroupID) {
          onMoveGroup?.(Number(movedGroupID), group.id)
          return
        }

        // 账户被拖到这里：移入分组
        const name = e.dataTransfer.getData('text/account-name')
        if (name) onDropAccount(name, group.id, null)
      }}
    >
      <div
        className="flex items-center gap-1 py-1 pr-1"
        // 缩进只作用于标题行，子内容由各自的 depth 决定
        style={{ paddingLeft: `${indent + 4}px` }}
        onContextMenu={(e) => {
          // 阻止浏览器默认菜单，改用界面内的菜单
          e.preventDefault()
          e.stopPropagation()
          setMenuPos({ x: e.clientX, y: e.clientY })
        }}
      >
        <button
          type="button"
          className="flex min-w-0 flex-1 items-center gap-1 rounded px-0.5 hover:bg-sidebar-accent/60"
          onClick={onToggle}
          aria-expanded={!group.collapsed}
          // 文件夹本身也可拖动，用于改变层级（拖到另一个文件夹上即成为其子级）
          draggable
          onDragStart={(e) => {
            // 用自定义 MIME 区分「拖的是文件夹」与「拖的是账户」，
            // 二者的落点语义完全不同（嵌套 vs 移入）
            e.dataTransfer.setData('text/group-id', String(group.id))
            e.dataTransfer.effectAllowed = 'move'
            // 阻止冒泡：否则父级文件夹也会收到这个 dragstart 并覆盖数据
            e.stopPropagation()
          }}
        >
          {group.collapsed ? (
            <ChevronRightIcon className="size-3 shrink-0 text-muted-foreground" />
          ) : (
            <ChevronDownIcon className="size-3 shrink-0 text-muted-foreground" />
          )}
          <FolderIcon className="size-3 shrink-0 text-muted-foreground" />
          <span className="truncate text-[11px] font-medium">{group.name}</span>
          <span className="shrink-0 text-[10px] text-muted-foreground">
            ({accounts.length})
          </span>
        </button>

        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                className="shrink-0 text-muted-foreground opacity-0 group-hover/sidebar:opacity-100 focus:opacity-100"
                aria-label={`${group.name} 的分组操作`}
              />
            }
          >
            <MoreHorizontalIcon />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-44">
            {/* 只在还能再加一层时提供「新建子文件夹」 */}
            {canNest ? (
              <>
                <DropdownMenuItem onClick={() => onCreateGroup(group.id)}>
                  <FolderPlusIcon className="size-3.5" />
                  新建子文件夹
                </DropdownMenuItem>
                <DropdownMenuSeparator />
              </>
            ) : null}
            <DropdownMenuItem onClick={onRename}>
              <PencilIcon className="size-3.5" />
              重命名
            </DropdownMenuItem>
            <DropdownMenuItem onClick={() => onMoveGroup?.(group.id, 0)}>
              <CornerUpLeftIcon className="size-3.5" />
              移到顶级
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" onClick={onDelete}>
              <Trash2Icon className="size-3.5" />
              删除文件夹
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      {!group.collapsed ? (
        <>
          {/* 先渲染子分组，再渲染本组账户：
              层级上看文件夹在账户之上，读起来更符合树形直觉 */}
          {childGroups.length > 0 ? (
            <div className="flex flex-col gap-0.5 pb-0.5">
              {childGroups.map(renderChildGroup)}
            </div>
          ) : null}

          {accounts.length > 0 ? (
            <div
              className="flex flex-col gap-0.5 pb-1 pr-0.5"
              style={{ paddingLeft: `${indent + 20}px` }}
            >
              {accounts.map(renderAccount)}
            </div>
          ) : null}

          {/* 空文件夹提示：既有子分组又有账户时不必显示 */}
          {accounts.length === 0 && childGroups.length === 0 ? (
            <div
              className="pb-2 text-[10px] text-muted-foreground"
              style={{ paddingLeft: `${indent + 20}px` }}
            >
              拖账户到这里
            </div>
          ) : null}
        </>
      ) : null}

      <GroupContextMenu
        open={menuPos !== null}
        x={menuPos?.x}
        y={menuPos?.y}
        group={group}
        accountCount={accounts.length}
        childCount={childGroups.length}
        canNest={canNest}
        onClose={() => setMenuPos(null)}
        onToggle={onToggle}
        onRename={onRename}
        onDelete={onDelete}
        onCreateGroup={() => onCreateGroup(group.id)}
        onMoveGroup={onMoveGroup}
      />
    </div>
  )
}

// UnsortedDropZone 是「未分组」区域的投放目标。
// 把账户拖到分组之外即可移出分组。
//
// 即使当前没有任何未分组账户也要渲染：它是唯一能把账户
// 从文件夹里拖回顶层的落点，隐藏掉会让人以为拖不出来。
export function UnsortedDropZone({ children, onDropAccount, active, empty }) {
  const [over, setOver] = useState(false)

  return (
    <div
      className={`flex flex-col gap-0.5 rounded-lg transition-colors ${
        over || active ? 'bg-primary/5 ring-1 ring-primary/30' : ''
      }`}
      onDragOver={(e) => {
        e.preventDefault()
        setOver(true)
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget)) setOver(false)
      }}
      onDrop={(e) => {
        e.preventDefault()
        setOver(false)
        const name = e.dataTransfer.getData('text/account-name')
        // groupId 0 表示移回顶层，追加到末尾
        if (name) onDropAccount(name, 0, null)
      }}
    >
      {children}
      {/* 为空时给一条细提示线，既占位又能被拖入 */}
      {empty && !over ? (
        <div className="rounded-lg border border-dashed py-2 text-center text-[10px] text-muted-foreground">
          未分组（拖到这里移出文件夹）
        </div>
      ) : null}
      {over ? (
        <div className="py-1 text-center text-[10px] text-primary">放开移出分组</div>
      ) : null}
    </div>
  )
}

// GroupContextMenu 是文件夹（分组）的右键菜单。
//
// 与账户卡片一样用受控浮层实现，不用 shadcn 的 context-menu：
// 那个组件在与 Tooltip 嵌套时会触发 Base UI 的 render prop 冲突
// （error #31）导致整页白屏。这里自己实现，行为可控。
//
// 菜单项比「⋯」下拉菜单更全：右键是最自然的操作入口，
// 用户不该为了折叠一个文件夹先去找那个悬停才出现的按钮。
export function GroupContextMenu({
  open,
  x,
  y,
  group,
  accountCount,
  childCount = 0,
  canNest = true,
  onClose,
  onToggle,
  onRename,
  onDelete,
  onCreateGroup,
  onMoveGroup,
}) {
  // 点击别处、按 Esc、滚动或缩放窗口都关闭菜单
  useEffect(() => {
    if (!open) return undefined

    function handlePointerDown() {
      onClose()
    }
    function handleKeyDown(e) {
      if (e.key === 'Escape') onClose()
    }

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

  // 防止菜单超出视口右下边缘。文件夹菜单项比账户菜单少，估高可以小一些。
  const WIDTH = 208
  const EST_HEIGHT = 230
  const left = Math.min(x, window.innerWidth - WIDTH - 8)
  const top = Math.min(y, window.innerHeight - EST_HEIGHT - 8)

  const itemClass =
    'flex w-full items-center gap-2 rounded-sm px-2 py-1.5 text-left text-sm outline-hidden transition-colors hover:bg-accent hover:text-accent-foreground'

  // 执行前先关菜单，避免操作后浮层残留
  function run(handler) {
    return () => {
      onClose()
      handler?.()
    }
  }

  return (
    <div
      className="fixed inset-0 z-50"
      onClick={onClose}
      onContextMenu={(e) => {
        e.preventDefault()
        onClose()
      }}
    >
      <div
        role="menu"
        data-slot="group-context-menu"
        className="absolute flex flex-col gap-0.5 rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-lg"
        style={{ left, top, width: WIDTH }}
        onClick={(e) => e.stopPropagation()}
        onPointerDown={(e) => e.stopPropagation()}
      >
        <div className="flex items-center gap-1.5 px-2 py-1">
          <FolderIcon className="size-3 shrink-0 text-muted-foreground" />
          <span className="truncate text-[11px] font-medium">{group.name}</span>
          <span className="ml-auto shrink-0 text-[10px] text-muted-foreground">
            {accountCount} 个{childCount > 0 ? ` · ${childCount} 子级` : ''}
          </span>
        </div>
        <div className="my-0.5 h-px bg-border" />

        <button type="button" className={itemClass} onClick={run(onToggle)}>
          {group.collapsed ? (
            <ChevronDownIcon className="size-3.5" />
          ) : (
            <ChevronRightIcon className="size-3.5" />
          )}
          {group.collapsed ? '展开文件夹' : '折叠文件夹'}
        </button>

        {/* 只在还能再加一层时提供新建子文件夹 */}
        {canNest ? (
          <button type="button" className={itemClass} onClick={run(onCreateGroup)}>
            <FolderPlusIcon className="size-3.5" />
            新建子文件夹
          </button>
        ) : (
          <div className="px-2 py-1 text-[10px] text-muted-foreground">
            已达最大层级，不能再嵌套
          </div>
        )}

        <div className="my-0.5 h-px bg-border" />

        <button type="button" className={itemClass} onClick={run(onRename)}>
          <PencilIcon className="size-3.5" />
          重命名文件夹
        </button>
        {/* 已经在顶级时不需要「移到顶级」 */}
        {group.parentId ? (
          <button
            type="button"
            className={itemClass}
            onClick={run(() => onMoveGroup?.(group.id, 0))}
          >
            <CornerUpLeftIcon className="size-3.5" />
            移到顶级
          </button>
        ) : null}

        <div className="my-0.5 h-px bg-border" />

        <button
          type="button"
          className={`${itemClass} text-destructive hover:bg-destructive/10 hover:text-destructive`}
          onClick={run(onDelete)}
        >
          <Trash2Icon className="size-3.5" />
          删除文件夹
        </button>
      </div>
    </div>
  )
}

// GroupNameDialog 用于新建与重命名分组。
export function GroupNameDialog({ open, mode, initial, parentName, onClose, onSubmit }) {
  const [name, setName] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    if (!open) return
    setName(initial ?? '')
    setError('')
    setSaving(false)
  }, [open, initial])

  async function handleSubmit(e) {
    e.preventDefault()
    const v = name.trim()
    if (!v) {
      setError('分组名不能为空')
      return
    }
    setSaving(true)
    setError('')
    try {
      await onSubmit(v)
      onClose()
    } catch (err) {
      setError(err.message)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={(v) => (!v ? onClose() : null)}>
      <DialogContent className="sm:max-w-sm">
        <DialogHeader>
          <DialogTitle>
            {mode === 'rename'
              ? '重命名分组'
              : parentName
                ? `在「${parentName}」下新建文件夹`
                : '新建分组'}
          </DialogTitle>
          <DialogDescription>
            {parentName
              ? `新文件夹将成为「${parentName}」的子级。分组只影响侧边栏展示，不会改动任何 Cloudflare 资源。`
              : '分组只影响侧边栏的展示，不会改动任何 Cloudflare 资源。最多支持 3 层嵌套。'}
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={handleSubmit} className="flex flex-col gap-3">
          <Input
            autoFocus
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="例如：主力账号 / 客户 A / 测试环境"
            maxLength={64}
          />
          {error ? <p className="text-xs text-destructive">{error}</p> : null}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose} disabled={saving}>
              取消
            </Button>
            <Button type="submit" disabled={saving}>
              {saving ? '保存中…' : '保存'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

// GroupDeleteDialog 是删除分组的二次确认。
//
// 删除分组会把组内账户全部移回顶层，是一次不可撤销的批量结构调整。
// 侧边栏的下拉菜单与右键菜单都走这个确认，避免误点直接生效。
export function GroupDeleteDialog({ open, group, accountCount, onClose, onConfirm }) {
  const [deleting, setDeleting] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    if (!open) return
    setDeleting(false)
    setError('')
  }, [open])

  async function handleConfirm() {
    setDeleting(true)
    setError('')
    try {
      await onConfirm()
    } catch (err) {
      setError(err.message)
    } finally {
      setDeleting(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={(v) => (!v ? onClose() : null)}>
      <DialogContent className="sm:max-w-sm">
        <DialogHeader>
          <DialogTitle>删除文件夹</DialogTitle>
          <DialogDescription>
            {accountCount > 0
              ? `「${group?.name}」中的 ${accountCount} 个账户会被移回顶层，不会删除账户本身。`
              : `「${group?.name}」是空文件夹，删除后无法恢复。`}
          </DialogDescription>
        </DialogHeader>
        {error ? <p className="text-xs text-destructive">{error}</p> : null}
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onClose} disabled={deleting}>
            取消
          </Button>
          <Button
            type="button"
            variant="destructive"
            onClick={handleConfirm}
            disabled={deleting}
          >
            {deleting ? '删除中…' : '确认删除'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

// useGroupedAccounts 把账户与分组整理成渲染所需的树结构。
//
// position 为 0 的账户视为未排序，按名称排在后面，
// 避免新加的账户插到已排好的顺序中间。
//
// 返回：
//   unsorted   未分组的账户
//   byGroup    groupId -> 该组的账户列表
//   children   parentId -> 该父级下的子分组（已排序）
//   roots      顶级分组（已排序）
//   byDepth    按 depth 索引，便于判断「还能不能再嵌套」
export function useGroupedAccounts(accounts, groups) {
  return useMemo(() => {
    const byGroup = new Map()
    for (const a of accounts) {
      const key = a.groupId ?? 0
      if (!byGroup.has(key)) byGroup.set(key, [])
      byGroup.get(key).push(a)
    }

    const sorter = (a, b) => {
      const pa = a.position ?? 0
      const pb = b.position ?? 0
      if (pa !== pb) {
        // 0 表示未排过序，统一放到最后
        if (pa === 0) return 1
        if (pb === 0) return -1
        return pa - pb
      }
      return a.name.localeCompare(b.name)
    }
    for (const list of byGroup.values()) list.sort(sorter)

    // 组装分组树
    const children = new Map()
    const roots = []
    for (const g of groups ?? []) {
      const pid = g.parentId ?? 0
      if (pid === 0) {
        roots.push(g)
      } else {
        if (!children.has(pid)) children.set(pid, [])
        children.get(pid).push(g)
      }
    }

    const groupSorter = (a, b) => {
      const pa = a.position ?? 0
      const pb = b.position ?? 0
      if (pa !== pb) return pa - pb
      return a.name.localeCompare(b.name)
    }
    roots.sort(groupSorter)
    for (const list of children.values()) list.sort(groupSorter)

    return {
      unsorted: byGroup.get(0) ?? [],
      byGroup,
      children,
      roots,
    }
  }, [accounts, groups])
}

// useAccountDropTarget 让一张账户卡片同时是「拖放目标」和「拖拽源」。
//
// 关键交互：把 A 拖到 B 上 → 自动创建一个分组，把 A 和 B 都放进去。
// 这是最自然的整理方式：用户不必先建文件夹再逐个拖入，
// 而是「把两个账户放到一起」这个动作本身就表达了分组意图。
//
// 为此需要区分两种放置语义：
//   - 拖到分组容器上 → 移入已有分组
//   - 拖到某个账户卡片上 → 与它组成新分组（或移入它所在的分组）
export function useAccountDropTarget({ account, onDropOnAccount, setDropTargetName }) {
  const [over, setOver] = useState(false)

  const handlers = {
    onDragOver: (e) => {
      // 只接受账户拖拽，避免文件等其它类型触发高亮
      if (!e.dataTransfer.types.includes('text/account-name')) return
      e.preventDefault()
      e.stopPropagation()
      e.dataTransfer.dropEffect = 'move'
      setOver(true)
      setDropTargetName(account.name)
    },
    onDragLeave: (e) => {
      if (!e.currentTarget.contains(e.relatedTarget)) {
        setOver(false)
        setDropTargetName((cur) => (cur === account.name ? null : cur))
      }
    },
    onDrop: (e) => {
      e.preventDefault()
      e.stopPropagation()
      setOver(false)
      setDropTargetName(null)

      const draggedName = e.dataTransfer.getData('text/account-name')
      // 拖到自己身上没有意义，直接忽略
      if (!draggedName || draggedName === account.name) return
      onDropOnAccount(draggedName, account)
    },
  }

  return { over, handlers }
}
