import { h, type FunctionalComponent } from 'vue'
import { DesktopOutlined } from '@ant-design/icons-vue'
import type { ThemePreference } from '@/stores/app'

// Ant Design's icon set has no sun or moon, so these line icons match its
// 1em outlined style and reuse the .anticon wrapper for menu alignment.
function lineIcon(name: string, paths: string[]): FunctionalComponent {
  const icon: FunctionalComponent = () => h('span', { role: 'img', 'aria-hidden': 'true', class: `anticon anticon-${name}` }, [
    h('svg', {
      viewBox: '0 0 24 24', width: '1em', height: '1em', fill: 'none', stroke: 'currentColor',
      'stroke-width': 2, 'stroke-linecap': 'round', 'stroke-linejoin': 'round', focusable: 'false',
    }, paths.map(d => h('path', { d }))),
  ])
  icon.displayName = name
  return icon
}

export const SunIcon = lineIcon('sun', [
  'M12 8a4 4 0 1 0 0 8a4 4 0 1 0 0-8z',
  'M12 2v2', 'M12 20v2', 'M4.93 4.93l1.41 1.41', 'M17.66 17.66l1.41 1.41',
  'M2 12h2', 'M20 12h2', 'M6.34 17.66l-1.41 1.41', 'M19.07 4.93l-1.41 1.41',
])

export const MoonIcon = lineIcon('moon', ['M20.5 14.5A8.5 8.5 0 1 1 9.5 3.5a6.5 6.5 0 0 0 11 11z'])

export const themeIcons: Record<ThemePreference, FunctionalComponent | typeof DesktopOutlined> = {
  light: SunIcon,
  dark: MoonIcon,
  system: DesktopOutlined,
}
