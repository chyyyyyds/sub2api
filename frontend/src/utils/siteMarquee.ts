/**
 * 顶部滚动公告条数据结构与序列化/解析工具
 *
 * 存储格式（写入 settings.site_marquee_text）：
 * - 新版结构化 JSON 数组：[{"text":"展示文案","copy_value":"点击复制的内容"}]
 * - 向下兼容旧版纯文本每行一条格式（支持「文案|复制值」或自动识别 QQ / Telegram）
 */

export interface SiteMarqueeItem {
  /** 展示给用户的公告文案 */
  text: string
  /** 点击后复制到剪贴板的值；为空表示纯展示文案、不可点击 */
  copyValue: string
}

const TG_URL_REGEX = /(?:https?:\/\/)?(?:t\.me|telegram\.me)\/[A-Za-z0-9_/+.-]+/i
// 避免误匹配邮箱中的 @domain，要求 @ 前不能是字母数字点下划线连字符，后不能紧跟字母数字下划线
const TG_HANDLE_REGEX = /(?<![A-Za-z0-9._-])(@[A-Za-z][A-Za-z0-9_]{3,31})(?![A-Za-z0-9_])/
const QQ_NUMBER_REGEX = /(?<![0-9A-Za-z._-])(\d{5,13})(?![0-9A-Za-z._-])/

/**
 * 从旧版纯文本公告中自动提取可复制的 Telegram 群或 QQ 号（仅用于旧格式兼容）
 */
export function extractMarqueeCopyValue(text: string): string {
  const tgUrlMatch = text.match(TG_URL_REGEX)
  if (tgUrlMatch?.[0]) {
    const raw = tgUrlMatch[0].replace(/[.,，。!！?？)）\]】]+$/, '')
    return /^https?:\/\//i.test(raw) ? raw : `https://${raw}`
  }

  const tgHandleMatch = text.match(TG_HANDLE_REGEX)
  if (tgHandleMatch?.[1]) {
    return tgHandleMatch[1]
  }

  const qqMatch = text.match(QQ_NUMBER_REGEX)
  if (qqMatch?.[1]) {
    return qqMatch[1]
  }

  return ''
}

/**
 * 解析站点滚动公告配置（优先解析结构化 JSON 数组，兼容旧版按行纯文本）
 */
export function parseSiteMarqueeItems(raw?: string | null): SiteMarqueeItem[] {
  if (!raw || !raw.trim()) return []
  const trimmed = raw.trim()

  // 优先解析新版结构化 JSON 数组：[{"text": "...", "copy_value": "..."}]
  if (trimmed.startsWith('[')) {
    try {
      const parsed = JSON.parse(trimmed)
      if (Array.isArray(parsed)) {
        const items: SiteMarqueeItem[] = []
        for (const entry of parsed) {
          if (!entry || typeof entry !== 'object') continue
          const record = entry as Record<string, unknown>
          const text = typeof record.text === 'string' ? record.text.trim() : ''
          if (!text) continue
          const copyRaw =
            typeof record.copy_value === 'string'
              ? record.copy_value
              : typeof record.copyValue === 'string'
                ? record.copyValue
                : ''
          items.push({
            text,
            copyValue: copyRaw.trim(),
          })
        }
        return items
      }
    } catch {
      // JSON 解析失败时降级按纯文本逐行解析
    }
  }

  // 兼容旧版多行纯文本配置
  const items: SiteMarqueeItem[] = []
  const lines = trimmed.replace(/\r\n/g, '\n').split('\n')
  for (const rawLine of lines) {
    const line = rawLine.trim()
    if (!line) continue

    const sepIndex = line.lastIndexOf('|')
    if (sepIndex > 0) {
      const displayText = line.slice(0, sepIndex).trim()
      const explicitCopy = line.slice(sepIndex + 1).trim()
      if (!displayText) continue
      items.push({
        text: displayText,
        copyValue: explicitCopy || extractMarqueeCopyValue(displayText),
      })
      continue
    }

    items.push({
      text: line,
      copyValue: extractMarqueeCopyValue(line),
    })
  }

  return items
}

/**
 * 将后台编辑的多行公告条目序列化为入库字符串（全部为空时返回空字符串以隐藏公告栏）
 */
export function serializeSiteMarqueeItems(items: SiteMarqueeItem[]): string {
  const cleaned = items
    .map((item) => ({
      text: (item.text || '').trim(),
      copy_value: (item.copyValue || '').trim(),
    }))
    .filter((item) => item.text.length > 0)

  if (cleaned.length === 0) return ''
  return JSON.stringify(cleaned)
}

/**
 * 计算轮播条展示文案：配置了点击复制内容时自动追加「（点击复制）」后缀（避免重复追加）
 */
export function formatMarqueeDisplayText(item: SiteMarqueeItem, clickToCopySuffix: string): string {
  const base = (item.text || '').trim()
  if (!base) return ''
  if (!item.copyValue || !item.copyValue.trim()) return base
  if (!clickToCopySuffix) return base
  if (/(点击复制|click to copy)/i.test(base)) return base
  return `${base}${clickToCopySuffix}`
}
