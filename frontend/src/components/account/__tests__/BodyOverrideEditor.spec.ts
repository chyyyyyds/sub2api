import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import BodyOverrideEditor from '../BodyOverrideEditor.vue'
import { applyBodyOverride, isBodyOverrideCapable, loadBodyOverride, parseBodyOverride } from '../bodyOverride'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

describe('账号正文覆写', () => {
  it('只向 Anthropic API Key 开放', () => {
    expect(isBodyOverrideCapable('anthropic', 'apikey')).toBe(true)
    expect(isBodyOverrideCapable('anthropic', 'oauth')).toBe(false)
    expect(isBodyOverrideCapable('openai', 'apikey')).toBe(false)
  })

  it.each([
    'null', '[]', '{"model":"changed"}', '{"messages":[]}', '{"stream":false}',
    '{"max_tokens":64000}', '{"max_completion_tokens":64000}', '{"max_output_tokens":64000}',
    '{"service_tier":"priority"}', '{"speed":"fast"}',
    '{"metadata":"wrong"}', '{"system":[{"type":"image"}]}', '{"system":[{"type":"text","text":""}]}', '{"metadata.user_id":"wrong"}'
  ])('保存前拒绝非法配置 %s', text => {
    expect(() => parseBodyOverride(text)).toThrow()
  })

  it('支持正文配置载入、保存及显式关闭，且不改动认证字段', () => {
    const credentials: Record<string, unknown> = { api_key: 'test-only' }
    const value = { system: [{ type: 'text', text: '系统说明' }], metadata: { tag: 'test' } }
    applyBodyOverride(credentials, true, JSON.stringify(value))
    expect(credentials).toMatchObject({ api_key: 'test-only', body_override_enabled: true, body_overrides: value })
    expect(JSON.parse(loadBodyOverride(credentials))).toEqual(value)
    applyBodyOverride(credentials, false, 'invalid JSON is irrelevant when disabled')
    expect(credentials).toEqual({ api_key: 'test-only', body_override_enabled: false, body_overrides: {} })
  })

  it('拒绝嵌套过深或过大的配置', () => {
    let nested: unknown = 'value'
    for (let i = 0; i < 18; i++) nested = { child: nested }
    expect(() => parseBodyOverride(JSON.stringify({ metadata: nested }))).toThrow()
    expect(() => parseBodyOverride(JSON.stringify({ system: '测'.repeat(65536) }))).toThrow()
  })

  it('开关、编辑器和错误提示可以操作', async () => {
    const wrapper = mount(BodyOverrideEditor, { props: { enabled: false, value: '{}' } })
    expect(wrapper.find('textarea').exists()).toBe(false)
    await wrapper.get('input[type="checkbox"]').setValue(true)
    expect(wrapper.emitted('update:enabled')?.[0]).toEqual([true])
    await wrapper.setProps({ enabled: true })
    await wrapper.get('textarea').setValue('{"system":"额外说明"}')
    expect(wrapper.emitted('update:value')?.[0]).toEqual(['{"system":"额外说明"}'])
    await wrapper.setProps({ value: '{"model":"forbidden"}' })
    expect(wrapper.get('[role="alert"]').text()).toContain('bodyOverride.invalid')
  })
})
