// 账户增删改的 API 调用。
// 与只读接口分开放，便于一眼看出哪些操作会改动磁盘。

import { ApiError, UnauthorizedError } from './api'

// 复用 api.js 的底层请求逻辑；这里重新实现是为了避免把写操作
// 混进只读的 api 对象里，让「会不会改数据」在代码层面可见。
async function request(path, options = {}) {
  let response
  try {
    response = await fetch(path, {
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      ...options,
    })
  } catch (err) {
    throw new ApiError(`无法连接服务：${err.message}`, 0)
  }

  if (response.status === 401) {
    throw new UnauthorizedError('会话已失效，请重新登录')
  }

  let body = null
  const text = await response.text()
  if (text.trim() !== '') {
    try {
      body = JSON.parse(text)
    } catch {
      throw new ApiError(`响应格式错误（HTTP ${response.status}）`, response.status)
    }
  }

  if (!response.ok) {
    const message = body?.error?.message ?? `请求失败（HTTP ${response.status}）`
    throw new ApiError(message, response.status)
  }
  return body
}

const encode = (v) => encodeURIComponent(v)

export const accountsAdmin = {
  create({ name, token, accountId, note, remark, loginEmail, loginPassword }) {
    return request('/api/accounts', {
      method: 'POST',
      body: JSON.stringify({
        name,
        token,
        account_id: accountId ?? '',
        note: note ?? '',
        remark: remark ?? '',
        loginEmail: loginEmail ?? '',
        loginPassword: loginPassword ?? '',
      }),
    })
  },

  update(name, patch) {
    // 只提交实际要改的字段：后端用「字段是否出现」区分「不改」与「清空」
    const body = {}
    if (patch.name !== undefined) body.name = patch.name
    if (patch.token !== undefined) body.token = patch.token
    if (patch.accountId !== undefined) body.account_id = patch.accountId
    if (patch.note !== undefined) body.note = patch.note
    if (patch.remark !== undefined) body.remark = patch.remark
    // 身份信息：出现即视为手工修改，后端会把来源标为 manual
    if (patch.email !== undefined) body.email = patch.email
    if (patch.username !== undefined) body.username = patch.username
    // 控制台登录凭据（明文备忘）
    if (patch.loginEmail !== undefined) body.loginEmail = patch.loginEmail
    if (patch.loginPassword !== undefined) body.loginPassword = patch.loginPassword

    return request(`/api/accounts/${encode(name)}`, {
      method: 'PATCH',
      body: JSON.stringify(body),
    })
  },

  remove(name) {
    return request(`/api/accounts/${encode(name)}`, { method: 'DELETE' })
  },

  verifyToken({ token, accountId }) {
    return request('/api/accounts/verify-token', {
      method: 'POST',
      body: JSON.stringify({ token, account_id: accountId ?? '' }),
    })
  },

  // 批量导入。items 每项形如 { name, token, account_id, note, verify }。
  // 后端逐条处理，返回每条的 status：created / skipped / failed。
  bulkImport({ items }) {
    return request('/api/accounts/import', {
      method: 'POST',
      body: JSON.stringify({ items }),
    })
  },
}
