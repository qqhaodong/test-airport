import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import '@ipcheck/ui'
import './styles/global.css'
import { App } from './app/App'
import { applyInitialTheme } from './app/theme'

applyInitialTheme()

const container = document.getElementById('root')
if (!container) {
  throw new Error('找不到 #root 容器')
}

createRoot(container).render(
  <StrictMode>
    <App />
  </StrictMode>,
)
