import { describe, expect, it } from 'vitest'
import { headerCompaction } from '../header-layout'

describe('headerCompaction', () => {
  it.each([
    // 800 px viewport, English sidebar expanded: the measured header content.
    [496, { compactTools: true, collapseSearch: true }],
    // 800 px viewport with the sidebar collapsed, or the Chinese sidebar.
    [690, { compactTools: true, collapseSearch: false }],
    [639, { compactTools: true, collapseSearch: true }],
    [640, { compactTools: true, collapseSearch: false }],
    [899, { compactTools: true, collapseSearch: false }],
    [900, { compactTools: false, collapseSearch: false }],
    // 1440 px desktop.
    [1150, { compactTools: false, collapseSearch: false }],
  ])('at %i px header content gives %o', (width, expected) => {
    expect(headerCompaction(width)).toEqual(expected)
  })

  it('leaves no compaction while the width is unknown', () => {
    expect(headerCompaction(undefined)).toEqual({ compactTools: false, collapseSearch: false })
  })
})
