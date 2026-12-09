import { describe, expect, it } from 'vitest'
import { createI18n } from 'vue-i18n'
import zhAdminSettings from '@/i18n/locales/zh/admin/settings'
import enAdminSettings from '@/i18n/locales/en/admin/settings'
import zhCommon from '@/i18n/locales/zh/common'
import enCommon from '@/i18n/locales/en/common'
import {
  extractMarqueeCopyValue,
  formatMarqueeDisplayText,
  parseSiteMarqueeItems,
  serializeSiteMarqueeItems,
} from '../siteMarquee'

describe('siteMarquee', () => {
  it('round-trips structured two-column JSON items and omits blank rows', () => {
    const serialized = serializeSiteMarqueeItems([
      { text: '官方 QQ 群：876558445', copyValue: '876558445' },
      { text: '   ', copyValue: 'ignored' },
      { text: '本站永久域名 chyyds.com', copyValue: '' },
    ])

    expect(parseSiteMarqueeItems(serialized)).toEqual([
      { text: '官方 QQ 群：876558445', copyValue: '876558445' },
      { text: '本站永久域名 chyyds.com', copyValue: '' },
    ])
    expect(serializeSiteMarqueeItems([{ text: '  ', copyValue: '' }])).toBe('')
  })

  it('appends click-to-copy suffix only when copyValue is non-empty and not duplicated', () => {
    expect(
      formatMarqueeDisplayText(
        { text: '官方 QQ 群：876558445', copyValue: '876558445' },
        '（点击复制）',
      ),
    ).toBe('官方 QQ 群：876558445（点击复制）')

    expect(
      formatMarqueeDisplayText(
        { text: '官方 QQ 群：876558445（点击复制）', copyValue: '876558445' },
        '（点击复制）',
      ),
    ).toBe('官方 QQ 群：876558445（点击复制）')

    expect(
      formatMarqueeDisplayText(
        { text: '本站永久域名 chyyds.com', copyValue: '' },
        '（点击复制）',
      ),
    ).toBe('本站永久域名 chyyds.com')
  })

  it('remains backward compatible with legacy plain-text lines', () => {
    expect(extractMarqueeCopyValue('官方 QQ 群：123456538（点击复制群号）')).toBe('123456538')
    expect(extractMarqueeCopyValue('官方 Telegram 群：@gptzzz1（点击加入）')).toBe('@gptzzz1')
    expect(
      parseSiteMarqueeItems('官方 QQ 群：876558445\n联系客服|wx_id_1\n纯通知文案'),
    ).toEqual([
      { text: '官方 QQ 群：876558445', copyValue: '876558445' },
      { text: '联系客服', copyValue: 'wx_id_1' },
      { text: '纯通知文案', copyValue: '' },
    ])
  })

  it('compiles all new zh and en marquee i18n messages cleanly', () => {
    const i18n = createI18n({
      legacy: false,
      locale: 'zh',
      messages: {
        zh: { admin: zhAdminSettings, common: zhCommon.common },
        en: { admin: enAdminSettings, common: enCommon.common },
      },
    })
    for (const loc of ['zh', 'en'] as const) {
      i18n.global.locale.value = loc
      expect(i18n.global.t('admin.settings.site.siteMarqueeText')).toBeTruthy()
      expect(i18n.global.t('admin.settings.site.siteMarqueeDisplayCol')).toBeTruthy()
      expect(i18n.global.t('admin.settings.site.siteMarqueeCopyCol')).toBeTruthy()
      expect(i18n.global.t('admin.settings.site.siteMarqueeDisplayPlaceholder')).toBeTruthy()
      expect(i18n.global.t('admin.settings.site.siteMarqueeCopyPlaceholder')).toBeTruthy()
      expect(i18n.global.t('admin.settings.site.siteMarqueeAddRow')).toBeTruthy()
      expect(i18n.global.t('admin.settings.site.siteMarqueeTextHint')).toBeTruthy()
      expect(i18n.global.t('common.clickToCopySuffix')).toBeTruthy()
    }
  })
})
