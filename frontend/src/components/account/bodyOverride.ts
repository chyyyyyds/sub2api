/** 账号正文覆写存储字段，与后端 credentials 保持一致。 */
export const BODY_OVERRIDE_ENABLED_KEY = 'body_override_enabled'
export const BODY_OVERRIDES_KEY = 'body_overrides'

/** 本次只开放 Anthropic Messages 的 API Key 账号。 */
export function isBodyOverrideCapable(platform: string, type: string): boolean {
  return platform === 'anthropic' && type === 'apikey'
}

// 受保护字段：禁止通过正文覆写修改核心路由及影响预留/计费口径的字段，与后端保持一致。
const PROTECTED_BODY_OVERRIDE_KEYS = new Set([
  'model',
  'messages',
  'stream',
  'max_tokens',
  'max_completion_tokens',
  'max_output_tokens',
  'service_tier',
  'speed'
])

export function parseBodyOverride(text: string): Record<string, unknown> {
  const parsed: unknown = JSON.parse(text)
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new Error('object')
  }
  if (new TextEncoder().encode(text).length > 65536) throw new Error('size')
  const value = parsed as Record<string, unknown>
  // 与后端限制一致，避免配置对象过深导致递归合并开销失控。
  const validateDepth = (node: unknown, depth: number): void => {
    if (depth > 16) throw new Error('depth')
    if (node && typeof node === 'object') {
      for (const child of Object.values(node)) validateDepth(child, depth + 1)
    }
  }
  validateDepth(value, 0)
  for (const key of Object.keys(value)) {
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(key) || PROTECTED_BODY_OVERRIDE_KEYS.has(key)) {
      throw new Error('protected')
    }
  }
  if ('metadata' in value && (!value.metadata || typeof value.metadata !== 'object' || Array.isArray(value.metadata))) {
    throw new Error('metadata')
  }
  if ('system' in value && typeof value.system !== 'string') {
    if (!Array.isArray(value.system) || value.system.some(block =>
      !block || typeof block !== 'object' || block.type !== 'text' || typeof block.text !== 'string' || block.text === ''
    )) throw new Error('system')
  }
  return value
}

/** 编辑关闭时显式写入 false 和空对象，兼容后端凭据合并、批量 JSONB 合并语义。 */
export function applyBodyOverride(credentials: Record<string, unknown>, enabled: boolean, text: string): void {
  credentials[BODY_OVERRIDE_ENABLED_KEY] = enabled
  credentials[BODY_OVERRIDES_KEY] = enabled ? parseBodyOverride(text) : {}
}

export function loadBodyOverride(credentials: Record<string, unknown> | null | undefined): string {
  const value = credentials?.[BODY_OVERRIDES_KEY]
  return JSON.stringify(value && typeof value === 'object' && !Array.isArray(value) ? value : {}, null, 2)
}
