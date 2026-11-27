import type { PublicSettings } from '@/types'

/** 只读取当前部署的购买地址；空值或无效地址均不跳转到其他站点。 */
export function resolveRedeemShopUrl(
  settings: Pick<PublicSettings, 'redeem_code_purchase_url'> | null | undefined,
): string {
  const value = settings?.redeem_code_purchase_url?.trim() ?? ''
  if (!value) return ''
  try {
    const url = new URL(value)
    return url.protocol === 'https:' || url.protocol === 'http:' ? value : ''
  } catch {
    return ''
  }
}
