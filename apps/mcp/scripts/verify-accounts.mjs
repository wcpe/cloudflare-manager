// 账户配置自检：验证每个 token 是否有效、能访问哪些账户、DNS/Tunnel 权限是否到位。
// 全程只输出结论，不打印 token 本身。
// 运行：node scripts/verify-accounts.mjs
import { loadAccounts, maskToken } from '../src/accounts.js'
import { cfRequest } from '../src/api.js'

const { file, accounts, error } = loadAccounts()
console.log(`账户文件：${file}\n`)

if (error) {
  console.log(`无法读取：${error}`)
  process.exitCode = 1
} else if (accounts.length === 0) {
  console.log('文件里没有任何账户记录。')
  process.exitCode = 1
} else {
  let failures = 0

  for (const account of accounts) {
    console.log(`── ${account.name}  (token=${maskToken(account.token)})`)

    // 占位文本是模板里没替换的痕迹，直接点出来，省得后面报错看不懂
    if (account.token.includes('粘贴') || account.token.includes('在这')) {
      console.log('   token 仍是模板占位文字，请替换为真实 API Token\n')
      failures += 1
      continue
    }

    // 1. token 本身是否有效
    // cfat_ 是账户级 token，服务端不认 /user/tokens/verify（会返回 401），必须走账户级端点
    const isAccountToken = account.token.startsWith('cfat_')
    if (isAccountToken && !account.account_id) {
      console.log('   账户级 token（cfat_）必须在配置里显式填写 account_id，否则无法校验')
      failures += 1
      continue
    }
    try {
      const verifyPath = isAccountToken
        ? `/accounts/${account.account_id}/tokens/verify`
        : '/user/tokens/verify'
      const { result } = await cfRequest(account, { method: 'GET', path: verifyPath })
      console.log(`   token 状态：${result?.status ?? '未知'}  ✓${isAccountToken ? '（账户级）' : ''}`)
    } catch (err) {
      console.log(`   token 校验失败：${err.message}`)
      failures += 1
      continue
    }

    // 2. 能访问哪些账户
    // 账户级 token 只属于自己那一个账户，/accounts 会返回空列表，这时候不该当作错误
    let accountIds = []
    if (isAccountToken) {
      accountIds = [account.account_id]
      console.log('   账户级 token 固定绑定单一账户，跳过 /accounts 列举')
    } else {
      try {
        const { result } = await cfRequest(account, { method: 'GET', path: '/accounts' })
        const list = Array.isArray(result) ? result : []
        accountIds = list.map((a) => a.id)
        if (list.length === 0) {
          console.log('   可访问账户：0 个（token 缺少 Account Settings: Read，或不属于任何账户）')
        } else {
          for (const a of list) console.log(`   可访问账户：${a.name}  (id=${a.id})`)
        }
      } catch (err) {
        console.log(`   列举账户失败：${err.message}`)
      }
    }

    // 3. account_id 能否确定
    const expected = account.account_id || (accountIds.length === 1 ? accountIds[0] : null)
    if (account.account_id) {
      console.log(`   使用配置的 account_id：${account.account_id}`)
    } else if (accountIds.length === 1) {
      console.log(`   自动探测 account_id：${expected}  ✓`)
    } else if (accountIds.length > 1) {
      console.log('   ⚠ 该 token 能访问多个账户，请在配置文件里显式填写 account_id')
      failures += 1
    } else {
      console.log('   ⚠ 无法确定 account_id，请在配置文件里显式填写')
      failures += 1
    }

    // 4. Tunnel 读权限（账户级）
    if (expected) {
      try {
        const { result } = await cfRequest(account, {
          method: 'GET',
          path: `/accounts/${expected}/cfd_tunnel`,
          query: { is_deleted: false },
        })
        const count = Array.isArray(result) ? result.length : 0
        console.log(`   Tunnel 读取：✓  共 ${count} 个`)
      } catch (err) {
        console.log(`   Tunnel 读取失败：${err.message}`)
        failures += 1
      }
    }

    // 5. DNS / Zone 权限
    try {
      const { result } = await cfRequest(account, {
        method: 'GET',
        path: '/zones',
        query: { per_page: 5 },
      })
      const list = Array.isArray(result) ? result : []
      if (list.length === 0) {
        console.log('   域名读取：0 个（token 缺少 Zone: Read，或该身份名下无域名）')
      } else {
        const names = list.map((z) => z.name).join('、')
        console.log(`   域名读取：✓  前 ${list.length} 个：${names}`)
      }
    } catch (err) {
      console.log(`   域名读取失败：${err.message}`)
      failures += 1
    }

    console.log('')
  }

  console.log(failures === 0 ? '全部账户检查通过。' : `有 ${failures} 处需要处理，见上面的 ⚠ 与失败项。`)
  process.exitCode = failures === 0 ? 0 : 1
}
