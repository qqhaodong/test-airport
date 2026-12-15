import { flushSync } from 'react-dom'
import { useLocation } from 'react-router-dom'
import { Button, EmptyState, IconAlert } from '@ipcheck/ui'
import { ChunkView } from './lazy-chunk'
import type { LazyChunk } from './lazy-chunk'
import { focusMainContent } from './focus-target'
import { pageIdentity } from './nav'

/**
 * 按需加载的一级页面。等待与失败都只占 Outlet（主内容区）：标题栏、侧栏导航、外观切换、
 * 引擎状态与恢复入口、快捷键都照常可用，其他页面不受影响。
 */
export function RoutePage({ chunk }: { chunk: LazyChunk<object> }) {
  const { title } = pageIdentity(useLocation().pathname)
  return (
    <ChunkView
      chunk={chunk}
      props={{}}
      pending={<RoutePagePending title={title} />}
      failed={(retry, error) => <RoutePageFailed title={title} error={error} onRetry={retry} />}
    />
  )
}

function RoutePagePending({ title }: { title: string }) {
  return (
    <div className="app-page" role="status" data-testid="route-page-pending">
      <EmptyState compact title={`正在加载「${title}」`} description="页面资源读取完成后自动显示。" />
    </div>
  )
}

function RoutePageFailed({
  title,
  error,
  onRetry,
}: {
  title: string
  error: unknown
  onRetry: () => void
}) {
  const retry = () => {
    // 「重试加载」随失败提示一起卸载：先同步换成等待态，再把焦点交给主内容，不落在 body 上。
    flushSync(onRetry)
    focusMainContent()
  }
  return (
    <div className="app-page" role="alert" data-testid="route-page-failed">
      <EmptyState
        icon={<IconAlert size={22} />}
        title={`「${title}」没有加载成功`}
        description="这一页的界面资源没有读取成功；侧栏导航与其他页面不受影响，可以重试。"
        hint={`原因：${error instanceof Error ? error.message : String(error)}`}
        actions={
          <Button variant="primary" onClick={retry}>
            重试加载
          </Button>
        }
      />
    </div>
  )
}
