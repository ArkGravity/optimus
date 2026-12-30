import { describe, expect, it } from 'vitest'
import { headerCompaction, revealDelta } from '../header-layout'

describe('headerCompaction', () => {
  it.each([
    // 800 px viewport, English sidebar expanded: the measured header content.
    [496, { compactTools: true, collapseSearch: true }],
    // 800 px viewport with the Chinese sidebar expanded (measured).
    [544, { compactTools: true, collapseSearch: true }],
    // Illustrative: an 800 px viewport with the sidebar collapsed.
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

describe('revealDelta', () => {
  const strip = { left: 100, right: 480 }
  it('does not move a fully visible link', () => {
    expect(revealDelta(strip, { left: 100, right: 480 })).toBe(0)
    expect(revealDelta(strip, { left: 200, right: 300 })).toBe(0)
  })
  it('moves by the minimum to reveal a link clipped on the right', () => {
    expect(revealDelta(strip, { left: 450, right: 537 })).toBe(57)
    expect(revealDelta(strip, { left: 600, right: 687 })).toBe(207)
  })
  it('moves back by the minimum to reveal a link clipped on the left', () => {
    expect(revealDelta(strip, { left: 60, right: 147 })).toBe(-40)
  })
  it('aligns the start of a link wider than the strip', () => {
    expect(revealDelta(strip, { left: 300, right: 800 })).toBe(200)
  })
})
