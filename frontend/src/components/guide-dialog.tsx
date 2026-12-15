import { AntThemeProvider } from '../app/antd-theme'
import { FirstRunGuide } from './first-run-guide'
import type { FirstRunGuideProps } from './first-run-guide'

/**
 * 首检引导的按需加载块：完整三步引导与它唯一用到的 antd（连同主题桥接）只从这里进入。
 * 常驻宿主（guide-host）在引导真正打开时才 import() 本文件，所以它们不进首屏。
 */
export function GuideDialog(props: FirstRunGuideProps) {
  return (
    <AntThemeProvider>
      <FirstRunGuide {...props} />
    </AntThemeProvider>
  )
}
