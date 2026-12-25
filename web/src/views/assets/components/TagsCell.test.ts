import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import TagsCell from './TagsCell.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => ({ 'assets.tags.status.unknown': 'Tags not yet observed', 'assets.tags.status.not_collected': 'Not collected' })[key] ?? key }) }))
const stubs = { 'a-tooltip': { props: ['title'], template: '<span :data-title="title"><slot/></span>' } }

describe('TagsCell', () => {
  it('renders observed tags as pairs and an observed empty map as a dash', () => {
    expect(mount(TagsCell, { props: { tags: { env: 'prod' }, tagStatus: 'observed' }, global: { stubs } }).text()).toBe('env=prod')
    expect(mount(TagsCell, { props: { tags: {}, tagStatus: 'observed' }, global: { stubs } }).text()).toBe('—')
  })
  it('says tags were not yet observed for unknown rows, keeping historic pairs visible', () => {
    expect(mount(TagsCell, { props: { tags: {}, tagStatus: 'unknown' }, global: { stubs } }).text()).toBe('Tags not yet observed')
    const historic = mount(TagsCell, { props: { tags: { env: 'prod' }, tagStatus: 'unknown' }, global: { stubs } })
    expect(historic.text()).toContain('env=prod')
    expect(historic.text()).toContain('Tags not yet observed')
  })
  it('renders not applicable as a dash with a tooltip and not collected as text', () => {
    const na = mount(TagsCell, { props: { tags: {}, tagStatus: 'not_applicable' }, global: { stubs } })
    expect(na.text()).toBe('—')
    expect(na.get('[data-title]').attributes('data-title')).toBe('assets.tags.status.not_applicable')
    expect(mount(TagsCell, { props: { tags: {}, tagStatus: 'not_collected' }, global: { stubs } }).text()).toBe('Not collected')
  })
})
