import { describe, expect, it } from 'vitest'
import type { PublicSettings } from '@/types'
import { FeatureFlags, resolveFeatureFlag } from '../featureFlags'

describe('渠道监控采集和用户入口分别控制', () => {
  it('采集开启时仍可隐藏用户入口', () => {
    expect(resolveFeatureFlag({ channel_monitor_enabled: true, channel_monitor_user_visible: false } as PublicSettings, FeatureFlags.channelMonitor)).toBe(false)
  })
  it('采集暂停时可继续显示历史数据入口', () => {
    expect(resolveFeatureFlag({ channel_monitor_enabled: false, channel_monitor_user_visible: true } as PublicSettings, FeatureFlags.channelMonitor)).toBe(true)
  })
  it('旧配置没有独立字段时保留原用户展示状态', () => {
    expect(resolveFeatureFlag({ channel_monitor_enabled: false } as PublicSettings, FeatureFlags.channelMonitor)).toBe(false)
    expect(resolveFeatureFlag({ channel_monitor_enabled: true } as PublicSettings, FeatureFlags.channelMonitor)).toBe(true)
  })
})
