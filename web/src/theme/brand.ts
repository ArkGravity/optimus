import { theme as antdTheme } from 'ant-design-vue'
import type { ThemeConfig } from 'ant-design-vue/es/config-provider/context'
import type { Theme } from '@/stores/app'

// Jade: white text on the seed keeps ~4.5:1 contrast for primary buttons.
export const BRAND_PRIMARY = '#0B8763'
// Forest ink: the light-mode sidebar and dashboard banner surface.
export const BRAND_FOREST = '#0F241D'
// Mint: selected sidebar text on dark surfaces.
export const BRAND_MINT = '#7BE0B6'
const DARK_SURFACE = '#141414'

// Ant Design derives grey-green light tints (#b3c7be) from a deep seed such as
// jade; these hand-tuned tints keep selections and soft surfaces clearly green.
const LIGHT_PRIMARY_SCALE = {
  colorPrimaryBg: '#E8F6F0',
  colorPrimaryBgHover: '#D0EDE0',
  colorPrimaryBorder: '#A3DBC3',
  colorPrimaryBorderHover: '#6FC6A2',
  colorPrimaryHover: '#14A078',
  colorPrimaryActive: '#076B4E',
  colorPrimaryTextHover: '#14A078',
  colorPrimaryTextActive: '#076B4E',
  // Info shares the brand seed, so info alerts need the same tints.
  colorInfoBg: '#E8F6F0',
  colorInfoBgHover: '#D0EDE0',
  colorInfoBorder: '#A3DBC3',
  colorInfoBorderHover: '#6FC6A2',
}

export const PROJECT_URL = 'https://github.com/ArkGravity/optimus'
export const ISSUES_URL = `${PROJECT_URL}/issues`
export const DOCS_URL = `${PROJECT_URL}/blob/main/docs/README.md`

export function appTheme(mode: Theme): ThemeConfig {
  return {
    algorithm: mode === 'dark' ? antdTheme.darkAlgorithm : antdTheme.defaultAlgorithm,
    token: {
      colorPrimary: BRAND_PRIMARY,
      colorInfo: BRAND_PRIMARY,
      colorLink: mode === 'dark' ? '#2FB98A' : BRAND_PRIMARY,
      borderRadius: 6,
      ...(mode === 'dark' ? {} : LIGHT_PRIMARY_SCALE),
    },
    components: {
      // Compact list density shared by every table page: cell padding derives
      // from the alias padding token, overridden for tables only.
      Table: { padding: 12 } as NonNullable<ThemeConfig['components']>['Table'],
    },
  }
}

export function sidebarBackground(mode: Theme): string {
  return mode === 'dark' ? DARK_SURFACE : BRAND_FOREST
}

// Scoped to the sidebar's nested ConfigProvider so popup and dropdown menus
// elsewhere keep the regular surface colors.
export function sidebarMenuTheme(mode: Theme): ThemeConfig {
  const bg = sidebarBackground(mode)
  return {
    components: {
      Menu: {
        colorItemBg: bg,
        colorSubItemBg: 'transparent',
        colorItemText: 'rgba(255, 255, 255, 0.72)',
        colorItemTextHover: '#ffffff',
        colorItemTextSelected: BRAND_MINT,
        colorItemBgSelected: 'rgba(52, 199, 140, 0.16)',
        colorItemBgHover: 'rgba(255, 255, 255, 0.06)',
        radiusItem: 6,
        radiusSubMenuItem: 6,
        itemMarginInline: 8,
        // Popup submenus of the collapsed sidebar; not part of the public token type.
        ...({ menuSubMenuBg: bg } as object),
      },
    },
  }
}
