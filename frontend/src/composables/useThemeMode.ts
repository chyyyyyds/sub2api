import { onBeforeUnmount, onMounted, ref, type Ref } from 'vue'

/**
 * 浅色模式（VGN 蜻蜓3 Mini 蓝紫 · 克制清爽）图表主色盘
 * 以冰川蓝、香芋紫、滚轮薄荷绿、深海靛蓝领衔，兼顾多分类区分度与低疲劳阅读体验
 */
export const DRAGONFLY_LIGHT_CHART_PALETTE = [
  '#6BAEEB', // 冰川蓝
  '#9D7CE0', // 香芋紫
  '#58D867', // 滚轮薄荷绿
  '#3B52A8', // 深海靛蓝
  '#F2B45C', // 柔和暖杏
  '#E07A9A', // 柔和珊瑚粉
  '#45B8B0', // 清透青绿
  '#7B8CEB', // 晴空蓝紫
  '#B68EE8', // 浅薰衣草紫
  '#64C784', // 淡翠薄荷
  '#539CE0', // 澄澈天蓝
  '#8C6FD6'  // 鸢尾紫
] as const

/**
 * 深色模式保持原版炭黑主题对应图表色盘不动
 */
export const DARK_ORIGINAL_CHART_PALETTE = [
  '#3b82f6',
  '#10b981',
  '#f59e0b',
  '#ef4444',
  '#8b5cf6',
  '#ec4899',
  '#14b8a6',
  '#f97316',
  '#6366f1',
  '#84cc16',
  '#06b6d4',
  '#a855f7'
] as const

/**
 * 响应式监听根节点 dark 类切换，确保浅色/深色模式切换时图表即时更新色盘
 */
export function useIsDarkMode(): Ref<boolean> {
  const readIsDark = () =>
    typeof document !== 'undefined' && document.documentElement.classList.contains('dark')

  const isDark = ref(readIsDark())
  let observer: MutationObserver | null = null

  onMounted(() => {
    isDark.value = readIsDark()
    if (typeof MutationObserver === 'undefined' || typeof document === 'undefined') return
    observer = new MutationObserver(() => {
      isDark.value = readIsDark()
    })
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['class']
    })
  })

  onBeforeUnmount(() => {
    observer?.disconnect()
    observer = null
  })

  return isDark
}
