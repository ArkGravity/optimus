import { describe, expect, expectTypeOf, it } from 'vitest'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import { composeStatusReasons, type ComposeStatus, type ComposeStatusReason } from './docker'

describe('compose status reasons', () => {
  it('types the status reasons, including source_changed', () => {
    expectTypeOf<ComposeStatus['reasons']>().toEqualTypeOf<ComposeStatusReason[]>()
    expect(composeStatusReasons).toContain('source_changed')
  })

  it('labels every reason in both locales', () => {
    for (const reason of composeStatusReasons) {
      expect(enUS.docker.compose.reason[reason], `en-US ${reason}`).toBeTruthy()
      expect(zhCN.docker.compose.reason[reason], `zh-CN ${reason}`).toBeTruthy()
    }
  })
})
