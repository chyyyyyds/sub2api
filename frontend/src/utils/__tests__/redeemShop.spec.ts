import { describe, expect, it } from 'vitest'
import { resolveRedeemShopUrl } from '../redeemShop'

describe('部署独立的兑换码购买入口', () => {
  it('同一套前端分别使用两个站点配置，不按域名或构建版本选择店铺', () => {
    const consumer = { redeem_code_purchase_url: 'https://consumer.example/shop' }
    const business = { redeem_code_purchase_url: 'https://business.example/store' }
    expect(resolveRedeemShopUrl(consumer)).toBe(consumer.redeem_code_purchase_url)
    expect(resolveRedeemShopUrl(business)).toBe(business.redeem_code_purchase_url)
    expect(resolveRedeemShopUrl(consumer)).toBe(consumer.redeem_code_purchase_url)
  })

  it('配置缺失或被清空时不显示其他站点的默认链接', () => {
    for (const settings of [null, undefined, {}, { redeem_code_purchase_url: '   ' }]) {
      expect(resolveRedeemShopUrl(settings)).toBe('')
    }
  })

  it.each(['javascript:alert(1)', 'data:text/html,test', '/shop', 'invalid'])('拒绝无效或非网页地址 %s', (value) => {
    expect(resolveRedeemShopUrl({ redeem_code_purchase_url: value })).toBe('')
  })

  it('去除管理员粘贴地址时多余的空白', () => {
    expect(resolveRedeemShopUrl({ redeem_code_purchase_url: ' https://shop.example/one \n' }))
      .toBe('https://shop.example/one')
  })
})
