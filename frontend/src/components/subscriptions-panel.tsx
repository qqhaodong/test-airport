import { useState } from 'react'
import { useNavigate } from 'react-router-dom'
import {
  Banner,
  Button,
  Card,
  EmptyState,
  IconDatabase,
  IconFolder,
  IconPlus,
  IconRefresh,
  Skeleton,
  StatusBadge,
} from '@ipcheck/ui'
import type { Subscription } from '@ipcheck/contracts'
import { useEngine } from '../api/engine-context'
import {
  useDeleteSubscription,
  useRefreshSubscription,
  useSubscriptions,
  useUpdateSubscription,
} from '../api/catalog'
import { errorMessage } from '../api/client'
import { formatDateTime, formatNumber } from '../lib/format'
import { describeAutoCheckFailure, describeSourceAccounting } from './import-accounting'
import { ImportSubscriptionDialog } from './import-subscription-dialog'
import { SubscriptionEditDialog } from './subscription-edit-dialog'
import { describeCron } from './schedule-panel'

const KIND_LABELS: Record<Subscription['kind'], string> = {
  url: '订阅链接',
  paste: '粘贴内容',
  file: '本地文件',
}

/**
 * 订阅管理：只读引擎真实数据，所有动作都立刻回写 SQLite。
 * 任何一处失败都展示引擎原始 message，不用「操作失败」把原因糊过去。
 */
export function SubscriptionsPanel() {
  const { hasCapability } = useEngine()
  const enabled = hasCapability('subscriptions')
  const navigate = useNavigate()
  const query = useSubscriptions(enabled)
  const updateMutation = useUpdateSubscription()
  const deleteMutation = useDeleteSubscription()
  const refreshMutation = useRefreshSubscription()

  const [importOpen, setImportOpen] = useState(false)
  const [confirmId, setConfirmId] = useState<string | null>(null)
  const [editItem, setEditItem] = useState<Subscription | null>(null)
  const [notice, setNotice] = useState<string | null>(null)

  const items = query.data?.items ?? []
  const stats = {
    total: items.length,
    nodes: items.reduce((sum, item) => sum + item.nodeCount, 0),
    enabled: items.filter((item) => item.enabled).length,
    autoUpdate: items.filter((item) => Boolean(item.updateCron)).length,
  }

  const toggleEnabled = (item: Subscription) => {
    setNotice(null)
    updateMutation.mutate(
      { id: item.id, patch: { enabled: !item.enabled } },
      { onError: (error) => setNotice(errorMessage(error)) },
    )
  }

  const removeItem = (item: Subscription) => {
    setNotice(null)
    deleteMutation.mutate(item.id, {
      onSuccess: () => setConfirmId(null),
      onError: (error) => setNotice(errorMessage(error)),
    })
  }

  const refreshItem = (item: Subscription) => {
    setNotice(null)
    refreshMutation.mutate(item.id, {
      onSuccess: (result) => {
        const failure = describeAutoCheckFailure(result.autoCheck)
        if (failure) {
          setNotice(failure)
          return
        }
        setNotice(
          `已刷新「${result.subscription.name}」：${describeSourceAccounting(result)}` +
            (result.issues.length > 0 ? `，${result.issues.length} 行有解析问题` : '') +
            (result.removed > 0 ? `，下线 ${result.removed} 个节点` : ''),
        )
      },
      onError: (error) => setNotice(errorMessage(error)),
    })
  }

  return (
    <Card
      title="订阅管理"
      actions={
        <>
          <Button
            size="sm"
            iconLeft={<IconRefresh size={13} />}
            onClick={() => void query.refetch()}
            disabled={!enabled || query.isFetching}
          >
            刷新列表
          </Button>
          <Button size="sm" variant="ghost" disabled={!enabled} onClick={() => navigate('/settings/schedule')}>
            更新任务
          </Button>
          {/* 导入是这个卡片里的常规动作，不是每屏都要抢的那一个 primary：
              列表已存在时页头只留次级入口，空态才用唯一 primary「导入第一个订阅」。 */}
          <Button
            size="sm"
            variant="ghost"
            iconLeft={<IconPlus size={13} />}
            disabled={!enabled}
            title={enabled ? '导入订阅' : '本地引擎未就绪，订阅能力暂不可用'}
            onClick={() => setImportOpen(true)}
          >
            导入订阅
          </Button>
        </>
      }
    >
      {!enabled && (
        <Banner
          tone="warning"
          title="订阅能力当前不可用"
          description="引擎未连接或未上报 subscriptions=true。此时读不到订阅库，界面既不显示空列表，也不猜有没有数据。"
        />
      )}

      {notice && (
        <Banner tone="info" title="操作结果" description={notice} onDismiss={() => setNotice(null)} />
      )}

      {enabled && (
        <div className="app-stat-grid" aria-label="订阅统计">
          <div className="app-stat-card">
            <span className="app-stat-card__label">订阅总数</span>
            <span className="app-stat-card__value mono">{stats.total}</span>
          </div>
          <div className="app-stat-card">
            <span className="app-stat-card__label">覆盖节点</span>
            <span className="app-stat-card__value mono">{formatNumber(stats.nodes)}</span>
          </div>
          <div className="app-stat-card">
            <span className="app-stat-card__label">已启用</span>
            <span className="app-stat-card__value mono">{stats.enabled}</span>
          </div>
          <div className="app-stat-card">
            <span className="app-stat-card__label">自动更新</span>
            <span className="app-stat-card__value mono">{stats.autoUpdate}</span>
          </div>
        </div>
      )}

      {!enabled ? (
        <EmptyState
          compact
          icon={<IconDatabase size={22} />}
          title="订阅库未连接"
          description="连上本地引擎后这里会显示本机 SQLite 里的订阅；在此之前「空」只代表未知。"
        />
      ) : query.isError ? (
        <Banner
          tone="danger"
          title="读取订阅列表失败"
          description={errorMessage(query.error)}
          actions={
            <Button size="sm" onClick={() => void query.refetch()}>
              重试
            </Button>
          }
        />
      ) : query.isPending ? (
        <div className="app-stack">
          <Skeleton height={18} />
          <Skeleton height={18} width="86%" />
          <Skeleton height={18} width="64%" />
        </div>
      ) : items.length === 0 ? (
        <EmptyState
          icon={<IconFolder size={22} />}
          title="还没有订阅"
          description="支持订阅链接、本地纯文本订阅与粘贴内容三种导入方式；解析后会按协议与指纹去重，并记录失败行号。"
          actions={
            <Button variant="primary" onClick={() => setImportOpen(true)}>
              导入第一个订阅
            </Button>
          }
          hint="支持链接列表、base64 与 Clash / mihomo YAML：不支持的协议和缺字段条目会逐条标出行号，不会因为一条坏节点丢掉整份订阅。"
        />
      ) : (
        <div className="app-table app-table--subs" role="table" aria-label="订阅列表">
          <div className="app-table__head" role="row">
            <span role="columnheader">订阅</span>
            <span role="columnheader">来源</span>
            <span role="columnheader">节点</span>
            <span role="columnheader">更新频率</span>
            <span role="columnheader">下次更新</span>
            <span role="columnheader">状态</span>
            <span role="columnheader">上次更新</span>
            <span role="columnheader">操作</span>
          </div>
          {items.map((item) => (
            <div className="app-table__row" role="row" key={item.id}>
              <span role="cell" className="app-cell-ellipsis">
                <>
                  <span className="app-cell-strong">{item.name}</span>
                  {item.url && (
                    <span className="app-cell-sub mono" title={item.url}>
                      {item.url}
                    </span>
                  )}
                </>
              </span>
              <span role="cell">{KIND_LABELS[item.kind] ?? item.kind}</span>
              <span role="cell" className="mono">
                {formatNumber(item.nodeCount)}
              </span>
              <span role="cell">
                {item.updateCron ? (
                  <>
                    <span>{describeCron(item.updateCron)}</span>
                    <span className="app-cell-sub mono">{item.updateCron}</span>
                  </>
                ) : (
                  <span className="app-muted">仅手动</span>
                )}
              </span>
              <span role="cell">{item.updateCron ? formatDateTime(item.nextUpdateAt) : '—'}</span>
              <span role="cell">
                <StatusBadge
                  status={item.enabled ? 'ok' : 'skipped'}
                  label={item.enabled ? '已启用' : '已停用'}
                  size="sm"
                />
                {item.lastError && (
                  <span className="app-cell-sub" title={item.lastError}>
                    上次刷新失败
                  </span>
                )}
                {!item.enabled && item.nodeCount > 0 && (
                  <span className="app-cell-sub">
                    停用后节点仍保留，仅停止自动更新
                  </span>
                )}
              </span>
              <span role="cell">{formatDateTime(item.lastRefreshedAt)}</span>
              <span role="cell">
                {confirmId === item.id ? (
                  <span className="app-row">
                    <Button
                      size="sm"
                      variant="danger"
                      loading={deleteMutation.isPending}
                      onClick={() => removeItem(item)}
                    >
                      确认删除
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => setConfirmId(null)}>
                      取消
                    </Button>
                  </span>
                ) : (
                  <span className="app-row">
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={item.kind !== 'url' || refreshMutation.isPending}
                      title={item.kind === 'url' ? '重新拉取并去重' : '该订阅没有可刷新的地址'}
                      onClick={() => refreshItem(item)}
                    >
                      立即更新
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => toggleEnabled(item)}>
                      {item.enabled ? '停用' : '启用'}
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => setEditItem(item)}>
                      编辑
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => setConfirmId(item.id)}>
                      删除
                    </Button>
                  </span>
                )}
              </span>
            </div>
          ))}
        </div>
      )}

      <ImportSubscriptionDialog
        open={importOpen}
        onClose={() => setImportOpen(false)}
        onImported={() => setNotice(null)}
        scopeClassName="app-page--t15-text"
      />
      <SubscriptionEditDialog
        open={Boolean(editItem)}
        item={editItem}
        onClose={() => setEditItem(null)}
        onSaved={(text) => setNotice(text)}
        scopeClassName="app-page--t15-text"
      />
    </Card>
  )
}
