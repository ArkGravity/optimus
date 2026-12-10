import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { useAppStore } from './app'

function mockSystemTheme(dark: boolean) {
  const listeners: ((event: { matches: boolean }) => void)[] = []
  vi.stubGlobal('matchMedia', vi.fn().mockReturnValue({
    matches: dark,
    addEventListener: (_: string, fn: (event: { matches: boolean }) => void) => listeners.push(fn),
  }))
  return (next: boolean) => listeners.forEach(fn => fn({ matches: next }))
}

describe('useAppStore', () => {
  beforeEach(() => setActivePinia(createPinia()))
  afterEach(() => vi.unstubAllGlobals())

  it('defaults locale=en-US, theme=system, sidebarCollapsed=false', () => {
    const s = useAppStore()
    expect(s.locale).toBe('en-US')
    expect(s.theme).toBe('system')
    expect(s.sidebarCollapsed).toBe(false)
  })

  it('mutators flip values', () => {
    const s = useAppStore()
    s.setLocale('zh-CN')
    s.setTheme('light')
    s.toggleSidebar()
    expect(s.locale).toBe('zh-CN')
    expect(s.theme).toBe('light')
    expect(s.resolvedTheme).toBe('light')
    expect(s.sidebarCollapsed).toBe(true)
  })

  it('resolves the system preference and follows live changes', () => {
    const change = mockSystemTheme(true)
    const s = useAppStore()
    expect(s.resolvedTheme).toBe('dark')
    change(false)
    expect(s.resolvedTheme).toBe('light')
    s.setTheme('dark')
    expect(s.resolvedTheme).toBe('dark')
  })
})
