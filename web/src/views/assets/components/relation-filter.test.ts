import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it } from 'vitest'
import type { LocationQuery } from 'vue-router'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import type { AssetFamily } from '@/types/assets'
import { drillDownMatrix, readRelationFilter, relatedToParam, relationParam } from './relation-filter'
import RelationFilterBanner from './RelationFilterBanner.vue'

// The Go oracle (internal/modules/assets/query/edges_test.go drillDownMatrix),
// written out literally: the client copy must equal it.
const goMatrix: Array<[string, AssetFamily, AssetFamily, string[]]> = [
  ['R1.rev', 'instance', 'vpc', ['aws', 'aliyun', 'gcp']],
  ['R2.rev', 'instance', 'subnet', ['aws', 'aliyun', 'gcp']],
  ['R3.rev', 'instance', 'firewall', ['aws', 'aliyun', 'gcp']],
  ['R5.rev', 'database', 'vpc', ['aws', 'aliyun', 'gcp']],
  ['R6.rev', 'database', 'subnet', ['aws', 'aliyun']],
  ['R7.rev', 'database', 'firewall', ['aws']],
  ['R9.rev', 'subnet', 'vpc', ['aws', 'aliyun', 'gcp']],
  ['R8.rev', 'firewall', 'vpc', ['aws', 'aliyun', 'gcp']],
  ['R3.declared', 'firewall', 'instance', ['gcp']],
  ['R3.service_accounts', 'firewall', 'instance', ['gcp']],
]
const families: AssetFamily[] = ['instance', 'vpc', 'subnet', 'firewall', 'database']
const providers = ['aws', 'aliyun', 'gcp', 'azure']

describe('drillDownMatrix', () => {
  it('equals the server tuple matrix', () => {
    expect(Object.entries(drillDownMatrix).map(([relation, row]) => [relation, row.target, row.source, row.providers]))
      .toEqual(goMatrix)
    expect(relatedToParam).toBe('related_to')
    expect(relationParam).toBe('relation')
  })
})

describe('readRelationFilter', () => {
  // Exhaustive over target list, relation, source family and provider: a
  // pair is accepted exactly when it is a matrix tuple.
  it('accepts exactly the matrix tuples', () => {
    const relations = [...goMatrix.map(row => row[0]), 'R1', 'R9', 'unknown', 'constructor', 'toString']
    for (const target of families) {
      for (const relation of relations) {
        for (const source of families) {
          for (const provider of providers) {
            const query = { related_to: `${provider}:${source}:9`, relation }
            const row = goMatrix.find(item => item[0] === relation)
            const allowed = !!row && row[1] === target && row[2] === source && row[3].includes(provider)
            const result = readRelationFilter(query, target)
            if (allowed) {
              expect(result, `${target} ${relation} ${source} ${provider}`).toEqual({ filter: { related_to: `${provider}:${source}:9`, relation } })
            } else {
              expect(result.filter, `${target} ${relation} ${source} ${provider}`).toBeUndefined()
              expect(result.normalizedQuery).toEqual({})
            }
          }
        }
      }
    }
  })

  it.each(goMatrix.filter(row => row[3].includes('aws')))('normalizes a numeric AWS key for %s', (relation, target, source) => {
    expect(readRelationFilter({ related_to: '9', relation, x: '1' }, target)).toEqual({
      filter: { related_to: `aws:${source}:9`, relation },
      normalizedQuery: { related_to: `aws:${source}:9`, relation, x: '1' },
    })
  })

  it('normalizes related_to=9 to aws:vpc:9 for R1.rev', () => {
    expect(readRelationFilter({ related_to: '9', relation: 'R1.rev' }, 'instance')).toEqual({
      filter: { related_to: 'aws:vpc:9', relation: 'R1.rev' },
      normalizedQuery: { related_to: 'aws:vpc:9', relation: 'R1.rev' },
    })
  })

  it('refuses a numeric key where AWS is not a listed provider', () => {
    expect(readRelationFilter({ related_to: '9', relation: 'R3.declared' }, 'firewall')).toEqual({ normalizedQuery: {} })
  })

  it('returns nothing without either field', () => {
    expect(readRelationFilter({ x: '1' }, 'instance')).toEqual({})
  })

  it.each([
    ['a wrong source family', { related_to: 'aws:subnet:9', relation: 'R1.rev' }, 'instance'],
    ['an unsupported provider', { related_to: 'gcp:subnet:1', relation: 'R6.rev' }, 'database'],
    ['a wrong target list', { related_to: 'aws:vpc:9', relation: 'R1.rev' }, 'firewall'],
    ['id overflow', { related_to: 'aws:vpc:9223372036854775808', relation: 'R1.rev' }, 'instance'],
    ['numeric id overflow', { related_to: '9223372036854775808', relation: 'R1.rev' }, 'instance'],
    ['a twenty-digit id', { related_to: 'aws:vpc:10000000000000000000', relation: 'R1.rev' }, 'instance'],
    ['a leading zero', { related_to: 'aws:vpc:09', relation: 'R1.rev' }, 'instance'],
    ['a numeric leading zero', { related_to: '09', relation: 'R1.rev' }, 'instance'],
    ['zero', { related_to: 'aws:vpc:0', relation: 'R1.rev' }, 'instance'],
    ['a sign', { related_to: 'aws:vpc:+9', relation: 'R1.rev' }, 'instance'],
    ['whitespace', { related_to: ' aws:vpc:9', relation: 'R1.rev' }, 'instance'],
    ['a trailing segment', { related_to: 'aws:vpc:9:1', relation: 'R1.rev' }, 'instance'],
    ['repeated related_to', { related_to: ['aws:vpc:9', 'aws:vpc:9'], relation: 'R1.rev' }, 'instance'],
    ['repeated relation', { related_to: 'aws:vpc:9', relation: ['R1.rev', 'R1.rev'] }, 'instance'],
    ['empty related_to', { related_to: '', relation: 'R1.rev' }, 'instance'],
    ['null related_to', { related_to: null, relation: 'R1.rev' }, 'instance'],
    ['only relation', { relation: 'R1.rev' }, 'instance'],
    ['only related_to', { related_to: 'aws:vpc:9' }, 'instance'],
  ] as Array<[string, LocationQuery, AssetFamily]>)('drops %s and keeps other keys', (_name, pair, target) => {
    expect(readRelationFilter({ ...pair, x: '1' }, target)).toEqual({ normalizedQuery: { x: '1' } })
  })

  it('accepts the largest id, compared losslessly as a decimal string', () => {
    expect(readRelationFilter({ related_to: 'gcp:vpc:9223372036854775807', relation: 'R9.rev' }, 'subnet').filter)
      .toEqual({ related_to: 'gcp:vpc:9223372036854775807', relation: 'R9.rev' })
    expect(readRelationFilter({ related_to: '9223372036854775807', relation: 'R9.rev' }, 'subnet').filter)
      .toEqual({ related_to: 'aws:vpc:9223372036854775807', relation: 'R9.rev' })
    // 9223372036854775808 rounds to the same Number as the maximum.
    expect(readRelationFilter({ related_to: 'gcp:vpc:9223372036854775808', relation: 'R9.rev' }, 'subnet').filter).toBeUndefined()
  })
})

describe('RelationFilterBanner', () => {
  it.each([
    ['en-US', 'instance', 'Showing Instances related to aws:vpc:9', 'Clear relation'],
    ['zh-CN', 'instance', '正在显示 aws:vpc:9 的关联实例', '清除关联筛选'],
    ['en-US', 'subnet', 'Showing Subnets related to aws:vpc:9', 'Clear relation'],
    ['zh-CN', 'database', '正在显示 aws:vpc:9 的关联数据库', '清除关联筛选'],
    ['en-US', 'firewall', 'Showing Firewalls related to aws:vpc:9', 'Clear relation'],
  ] as const)('renders %s copy for the %s list', async (locale, family, text, clear) => {
    const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
    const wrapper = mount(RelationFilterBanner, {
      props: { family, filter: { related_to: 'aws:vpc:9', relation: 'R1.rev' } },
      global: { plugins: [i18n], stubs: { 'a-button': { template: '<button type="button"><slot/></button>' } } },
    })
    expect(wrapper.get('[data-testid="relation-filter-text"]').text()).toBe(text)
    expect(wrapper.get('[data-testid="clear-relation"]').text()).toBe(clear)
    await wrapper.get('[data-testid="clear-relation"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('clear')).toHaveLength(1)
    expect(wrapper.find('[data-testid="relation-filter-detail"]').exists()).toBe(false)
    wrapper.unmount()
  })

  // The two GCP firewall groups of an instance keep their own meaning.
  it.each([
    ['en-US', 'R3.declared', 'Showing Firewalls related to gcp:instance:5', 'Firewalls whose declared targets include this instance (reachability not evaluated)'],
    ['en-US', 'R3.service_accounts', 'Showing Firewalls related to gcp:instance:5', 'Firewalls on this network targeting service accounts (not evaluated)'],
    ['zh-CN', 'R3.declared', '正在显示 gcp:instance:5 的关联防火墙', '声明目标包含此实例的防火墙（未评估可达性）'],
    ['zh-CN', 'R3.service_accounts', '正在显示 gcp:instance:5 的关联防火墙', '本网络中以服务账号为目标的防火墙（未评估）'],
  ] as const)('renders %s subgroup copy for %s', (locale, relation, text, detail) => {
    const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
    const wrapper = mount(RelationFilterBanner, {
      props: { family: 'firewall', filter: { related_to: 'gcp:instance:5', relation } },
      global: { plugins: [i18n], stubs: { 'a-button': { template: '<button type="button"><slot/></button>' } } },
    })
    expect(wrapper.get('[data-testid="relation-filter-text"]').text()).toBe(text)
    expect(wrapper.get('[data-testid="relation-filter-detail"]').text()).toBe(detail)
    wrapper.unmount()
  })
})
