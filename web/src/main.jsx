import React from 'react'
import ReactDOM from 'react-dom/client'
import { BrowserRouter } from 'react-router-dom'
import { App as AntApp, theme as antdTheme } from 'antd'
import App from './App'
import { BASE } from './api'
import { I18nProvider } from './i18n'
// Inter 只覆盖西文与数字，中文继续用系统的苹方 / 微软雅黑：
// 数字、IP、资产编号用 Inter 的等宽字形更清爽，中文不受影响。
import '@fontsource/inter/latin-400.css'
import '@fontsource/inter/latin-500.css'
import '@fontsource/inter/latin-600.css'
import '@fontsource/inter/latin-700.css'
import './styles.css'

// 统一设计令牌：TmLens / TmRay 等 Tm 系列平台共用同一套取值。
// 亮色保留浅色语义令牌；暗色交给 AntD darkAlgorithm 从品牌色推导，保证组件层次一致。
const TOKEN = {
  colorPrimary: '#2563eb',
  colorInfo: '#2563eb',
  colorSuccess: '#16a34a',
  colorWarning: '#ea580c',
  colorError: '#dc2626',
  borderRadius: 8,
  fontSize: 13,
  controlHeight: 32,
  fontFamily: 'Inter, -apple-system, BlinkMacSystemFont, "PingFang SC", "Microsoft YaHei", "Segoe UI", sans-serif'
}

const COMPONENTS = {
  Layout: { headerHeight: 56 },
  Menu: { itemHeight: 34, itemBorderRadius: 8, itemMarginInline: 8, groupTitleFontSize: 11 },
  Card: { headerFontSize: 13, paddingLG: 16 },
  Tabs: { horizontalItemPadding: '9px 0', titleFontSize: 13, inkBarColor: '#2563eb' },
  Button: { primaryShadow: 'none', defaultShadow: 'none' },
  Input: { paddingBlock: 5 },
  Modal: { titleFontSize: 15 }
}

// 亮色：原有浅色语义取值
const THEME_LIGHT = {
  token: {
    ...TOKEN,
    colorText: '#1f2a37',
    colorTextSecondary: '#667085',
    colorTextTertiary: '#98a2b3',
    colorBorder: '#e4e8ef',
    colorBorderSecondary: '#eceff4',
    colorBgLayout: '#f5f7fa'
  },
  components: {
    ...COMPONENTS,
    Layout: { ...COMPONENTS.Layout, headerBg: '#ffffff', siderBg: '#fbfcfe', bodyBg: '#f5f7fa' },
    Menu: { ...COMPONENTS.Menu, itemSelectedBg: '#eaf1fe', itemSelectedColor: '#2563eb' },
    Table: { headerBg: '#fafbfd', headerColor: '#667085', rowHoverBg: '#f8fbff', borderColor: '#f0f2f6' },
    Tag: { defaultBg: '#f7f9fc' }
  }
}

// 暗色：darkAlgorithm 推导背景/文字/边框，组件层只保留尺寸与品牌色
const THEME_DARK = {
  algorithm: antdTheme.darkAlgorithm,
  token: { ...TOKEN },
  components: { ...COMPONENTS }
}

ReactDOM.createRoot(document.getElementById('root')).render(
  <React.StrictMode>
    <I18nProvider themes={{ light: THEME_LIGHT, dark: THEME_DARK }}>
      <AntApp>
        <BrowserRouter basename={BASE || '/'}>
          <App />
        </BrowserRouter>
      </AntApp>
    </I18nProvider>
  </React.StrictMode>
)
