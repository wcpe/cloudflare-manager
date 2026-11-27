import { useEffect, useState } from 'react'
import { api, ApiError } from '@/api'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { notifier } from '@/components/NotificationCenter'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

// Cloudflare 只接受这两个复议理由
const REASONS = [
  { value: 'removed', label: '内容已移除', hint: '相关 URL 的内容已不存在，请撤销处置' },
  { value: 'misclassified', label: '判定有误', hint: '内容不属于被举报的滥用类型' },
]

const statusLabel = {
  pending: '待生效',
  active: '生效中',
  in_review: '复议中',
  cancelled: '已取消',
  removed: '已撤销',
}

// 对某条举报的处置发起复议。
// 可以一次勾选多条 mitigation，每条分别指定理由。
export function AppealDialog({ open, accountName, report, mitigations, onClose, onAppealed }) {
  // mitigationId -> reason
  const [selected, setSelected] = useState({})
  const [error, setError] = useState('')
  const [submitting, setSubmitting] = useState(false)

  // 只有生效中 / 待生效的处置才值得复议
  const appealable = (mitigations ?? []).filter(
    (m) => m.status === 'active' || m.status === 'pending',
  )

  useEffect(() => {
    if (!open) return
    setError('')
    // 默认全选并给出「内容已移除」这一最常用理由
    const init = {}
    for (const m of appealable) {
      if (m.id) init[m.id] = 'removed'
    }
    setSelected(init)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])

  function toggle(id, checked) {
    setSelected((prev) => {
      if (!checked) {
        const next = { ...prev }
        delete next[id]
        return next
      }
      return { ...prev, [id]: prev[id] ?? 'removed' }
    })
  }

  function setReason(id, reason) {
    setSelected((prev) => ({ ...prev, [id]: reason }))
  }

  const chosen = Object.entries(selected)

  async function handleSubmit() {
    if (submitting) return
    setError('')
    if (chosen.length === 0) {
      setError('请至少选择一条要复议的处置')
      return
    }
    setSubmitting(true)
    try {
      await api.appealMitigations(accountName, report.id, {
        appeals: chosen.map(([id, reason]) => ({ id, reason })),
      })
      notifier.success('复议已提交', `共 ${chosen.length} 条处置，Cloudflare 会重新审核`)
      onAppealed()
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : '复议提交失败，请稍后重试'
      setError(msg)
      notifier.error('复议提交失败', msg)
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={(next) => (!next ? onClose() : null)}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>申请复议</DialogTitle>
          <DialogDescription>
            举报单号 {report?.id} · 复议后 Cloudflare 会重新审核，可能撤销处置
          </DialogDescription>
        </DialogHeader>

        {appealable.length === 0 ? (
          <Alert>
            <AlertTitle>没有可复议的处置</AlertTitle>
            <AlertDescription>
              该举报当前没有「生效中」或「待生效」的处置，无需复议。
            </AlertDescription>
          </Alert>
        ) : (
          <div className="flex flex-col gap-3">
            <p className="text-xs text-muted-foreground">
              勾选要复议的处置，并为每条选择理由。重复提交同一处置的复议是幂等的，
              不会产生多条申请。
            </p>

            <div className="flex max-h-80 flex-col gap-2 overflow-y-auto">
              {appealable.map((m) => {
                const checked = selected[m.id] !== undefined
                return (
                  <div
                    key={m.id}
                    className="flex flex-col gap-2 rounded-md border p-3"
                  >
                    <div className="flex items-start gap-3">
                      <Checkbox
                        id={`mit-${m.id}`}
                        checked={checked}
                        onCheckedChange={(v) => toggle(m.id, Boolean(v))}
                        className="mt-0.5"
                      />
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-2">
                          <Label
                            htmlFor={`mit-${m.id}`}
                            className="font-mono text-xs break-all"
                          >
                            {m.entity_id ?? m.id}
                          </Label>
                          <Badge variant="outline" className="h-4 shrink-0 px-1.5 text-[10px]">
                            {statusLabel[m.status] ?? m.status}
                          </Badge>
                        </div>
                        <div className="mt-1 text-[11px] text-muted-foreground">
                          {m.type ?? '未知处置类型'}
                          {m.entity_type ? ` · ${m.entity_type}` : ''}
                          {m.effective_date
                            ? ` · 生效 ${new Date(m.effective_date).toLocaleString('zh-CN')}`
                            : ''}
                        </div>
                      </div>
                    </div>

                    {checked ? (
                      <div className="flex items-center gap-2 pl-7">
                        <Select
                          value={selected[m.id]}
                          onValueChange={(v) => setReason(m.id, v)}
                        >
                          <SelectTrigger className="h-8 w-40">
                            <SelectValue>
                              {(v) => REASONS.find((r) => r.value === v)?.label ?? v}
                            </SelectValue>
                          </SelectTrigger>
                          <SelectContent>
                            {REASONS.map((r) => (
                              <SelectItem key={r.value} value={r.value}>
                                {r.label}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                        <span className="text-[11px] text-muted-foreground">
                          {REASONS.find((r) => r.value === selected[m.id])?.hint}
                        </span>
                      </div>
                    ) : null}
                  </div>
                )
              })}
            </div>
          </div>
        )}

        {error ? (
          <Alert variant="destructive">
            <AlertTitle>提交失败</AlertTitle>
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        ) : null}

        <DialogFooter>
          <Button type="button" variant="outline" onClick={onClose}>
            取消
          </Button>
          <Button
            type="button"
            disabled={submitting || appealable.length === 0 || chosen.length === 0}
            onClick={handleSubmit}
          >
            {submitting ? '提交中…' : `提交复议（${chosen.length} 条）`}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
