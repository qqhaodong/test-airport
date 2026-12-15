import { StrictMode, useCallback, useState } from 'react'
import { createRoot } from 'react-dom/client'
import '@ipcheck/ui'
import './styles/global.css'
import { AppProviders } from './app/providers'
import { applyInitialTheme } from './app/theme'
import { ChunkView, lazyChunk } from './app/lazy-chunk'

import { completeGuide, readGuideState, shouldAutoOpenGuide } from './lib/guide'
import {
  clearGuideDeferred,
  isGuideDeferred,
  markGuideDeferred,
} from './components/guide-session'
import { GuideHost } from './components/guide-host'

applyInitialTheme()

const routes = lazyChunk(() => import('./app/App').then((module) => module.RoutedApp))

function Startup() {
  const [stage, setStage] = useState<'guide' | 'defer' | 'finish' | 'workspace'>(() =>
    shouldAutoOpenGuide(readGuideState()) && !isGuideDeferred() ? 'guide' : 'workspace',
  )

  const onFinish = useCallback(() => {
    completeGuide()
    clearGuideDeferred()
    setStage('finish')
  }, [])

  const onDefer = useCallback(() => {
    markGuideDeferred()
    setStage('defer')
  }, [])

  if (stage === 'guide') {
    return <GuideHost open onDefer={onDefer} onFinish={onFinish} />
  }
  return (
    <ChunkView
      chunk={routes}
      props={{ handoff: stage }}
      pending={
        <div role="status" className="app-startup-loading">
          正在打开工作台…
        </div>
      }
      failed={(retry) => (
        <div role="alert" className="app-startup-loading">
          <p>工作台没有加载成功。</p>
          <button type="button" onClick={retry}>
            重试
          </button>
        </div>
      )}
    />
  )
}

const container = document.getElementById('root')
if (!container) {
  throw new Error('找不到 #root 容器')
}

createRoot(container).render(
  <StrictMode>
    <AppProviders>
      <Startup />
    </AppProviders>
  </StrictMode>,
)
