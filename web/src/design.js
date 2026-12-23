// Tm 系列产品家族化设计令牌。
// 目标：多个产品共用同一套视觉语言，配套开发时只换 brand 与少量色值即可。
// 登录页、品牌预览都从这里取默认值；服务端下发的 brand 可覆盖名称/副标题/图标/登录图。

export const FAMILY = {
  id: 'tm',
  name: 'Tm 系列',
  // 家族默认渐变：淡紫 → 天蓝 → 浅蓝收口。
  // 末端刻意不再淡成近白，左侧图片区到中缝才有明确的边（右侧是纯白表单区）。
  gradient: 'linear-gradient(135deg, #eef1ff 0%, #e8f3ff 46%, #cfe3ff 100%)',
  accent: '#6d5df6',
  accentSoft: '#efedff',
  ink: '#1f2a37',
  inkSub: '#667085',
  radius: 28,
  cardRadius: 22,
  fieldRadius: 9
}

// 品牌配置归一化：家族令牌先铺底，再让产品品牌覆盖。
// 注意 ...FAMILY 必须在前——FAMILY.name 是家族名（Tm 系列），
// 若放在后面会把后端下发的产品名（TmLens）覆盖掉。
export function withFamilyDefaults(brand = {}) {
  return {
    ...FAMILY,
    name: brand.name || 'TmLens',
    subtitle: brand.subtitle || '日志审计与主机监控平台',
    tagline: brand.tagline || '',
    logo: brand.logo || '',
    hero: brand.hero || '',
    background: brand.background || ''
  }
}
