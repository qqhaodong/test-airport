import { useNavigate } from 'react-router-dom'
import { Button, EmptyState, PageHeader } from '@ipcheck/ui'

export function NotFoundPage() {
  const navigate = useNavigate()
  return (
    <div className="app-page">
      <PageHeader title="页面不存在" description="链接可能已失效，或该界面尚未在第一阶段开放。" />
      <EmptyState
        title="没有找到这个页面"
        description="返回概览继续使用；所有已实现的页面都在左侧导航里。"
        actions={
          <Button variant="primary" onClick={() => navigate('/overview')}>
            返回概览
          </Button>
        }
      />
    </div>
  )
}
