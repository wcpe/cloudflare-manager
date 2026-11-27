import { useEffect, useState } from 'react'
import { subscribeInflight } from '@/api'

// 顶栏全局进度条。
//
// 局部骨架屏只知道「自己那块在加载」，用户看不到整体还有多少请求在飞。
// 这条细线补上这个信息：只要有任意请求在途就显示。
//
// 做成顶部细线而非遮罩，是为了不打断已加载内容的阅读。
export function TopProgressBar() {
  const [count, setCount] = useState(0)
  // 延迟显示：很快返回的请求不该闪一下进度条，反而显得界面在抖
  const [visible, setVisible] = useState(false)

  useEffect(() => subscribeInflight(setCount), [])

  useEffect(() => {
    if (count > 0) {
      const t = setTimeout(() => setVisible(true), 150)
      return () => clearTimeout(t)
    }
    // 请求结束后稍等一下再隐藏，避免连续请求时进度条闪烁
    const t = setTimeout(() => setVisible(false), 200)
    return () => clearTimeout(t)
  }, [count])

  return (
    <div
      className="pointer-events-none fixed inset-x-0 top-0 z-[100] h-0.5 overflow-hidden"
      aria-hidden={!visible}
      role="progressbar"
      aria-label="正在加载"
    >
      <div
        className={`h-full bg-primary transition-opacity duration-200 ${
          visible ? 'opacity-100' : 'opacity-0'
        }`}
        style={{
          // 固定宽度在容器内往复滑动：不知道何时完成，就不假装知道进度
          width: '40%',
          animation: visible ? 'topbar-slide 1.4s ease-in-out infinite' : 'none',
        }}
      />
      <style>{`
        @keyframes topbar-slide {
          0%   { transform: translateX(-100%); }
          100% { transform: translateX(250%); }
        }
      `}</style>
    </div>
  )
}
