import { defineComponent, h } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import en from '@/locales/en-US.json'
import zh from '@/locales/zh-CN.json'
import { useAssetFilters } from '@/hooks/use-asset-filters'
import type { ListResponse } from '@/types/assets'
import { accountIdentity, scalarFact, useListData } from './use-asset-list'
import { detailSections } from './detail-fields'
import { firewall, instance } from './__tests__/fixtures'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

describe('useListData onResult', () => {
  type Page = ListResponse<number> & { page: number }
  function deferred() { let resolve!: (value: Page) => void; const promise = new Promise<Page>(yes => { resolve = yes }); return { promise, resolve } }
  it('receives the full response of the current request only, before afterLoad', async () => {
    const first = deferred(); const second = deferred()
    const request = vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    const calls: string[] = []
    const onResult = vi.fn((result: Page) => { calls.push(`result:${result.page}`) })
    const afterLoad = vi.fn((loaded: boolean) => { calls.push(`after:${loaded}`) })
    let reload!: () => Promise<void>
    const wrapper = mount(defineComponent({ setup() {
      const controller = useAssetFilters({ family: 'instance', canReadAccounts: () => false })
      reload = useListData<number, Page>(controller, request, afterLoad, undefined, onResult).reload
      return () => h('div')
    } }))
    void reload()
    first.resolve({ items: [1], total: 1, page: 1 })
    second.resolve({ items: [2], total: 1, page: 2 })
    await flushPromises()
    expect(onResult).toHaveBeenCalledTimes(1)
    expect(onResult).toHaveBeenCalledWith({ items: [2], total: 1, page: 2 })
    expect(calls).toEqual(['result:2', 'after:true'])
    wrapper.unmount()
  })
})

describe('resource scalar unavailable presentation', () => {
  for (const [locale, messages] of [['en-US', en], ['zh-CN', zh]] as const) {
    it(`localizes missing scalar facts and preserves real zero and false in ${locale}`, () => {
      const t = (key: string) => key === 'assets.detail.not_applicable' ? messages.assets.detail.not_applicable : key
      for (const value of [undefined, null, '']) expect(scalarFact(value, t)).toBe(messages.assets.detail.not_applicable)
      for (const value of [0, false, 'READY']) expect(scalarFact(value, t)).toBe(value)
    })
  }
})

describe('account identifiers hidden by the data scope', () => {
  it('shows a dash for a blanked identifier only where the provider has one', () => {
    expect(accountIdentity('gcp', 'project_id', '')).toBe('—')
    expect(accountIdentity('gcp', 'project_id', 'target-project')).toBe('target-project')
    expect(accountIdentity('aws', 'project_id', '')).toBeUndefined()
    expect(accountIdentity('aws', 'owner_id', undefined)).toBe('—')
    expect(accountIdentity('aws', 'owner_id', '123456789012')).toBe('123456789012')
    expect(accountIdentity('aliyun', 'owner_id', undefined)).toBeUndefined()
  })

  it('renders blanked identifiers in the detail sections', () => {
    const data = { ...firewall, provider: 'aws' as const, project_id: '', owner_id: undefined }
    const fields = detailSections({ family: 'firewall', data }).flatMap(section => section.fields)
    expect(fields.find(f => f.label === 'owner_id')?.value).toBe('—')
    expect(fields.find(f => f.label === 'project_id')?.value).toBeUndefined()
    const gcp = detailSections({ family: 'instance', data: { ...instance, provider: 'gcp' as const, project_id: '' } }).flatMap(section => section.fields)
    expect(gcp.find(f => f.label === 'project_id')?.value).toBe('—')
  })
})
