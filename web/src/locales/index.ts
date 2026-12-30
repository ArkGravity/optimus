import { createI18n } from 'vue-i18n'
import zhCN from './zh-CN.json'
import enUS from './en-US.json'
import zhCNAntd from 'ant-design-vue/es/locale/zh_CN'
import enUSAntd from 'ant-design-vue/es/locale/en_US'
import dayjs from 'dayjs'
import 'dayjs/locale/zh-cn'

export type SupportedLocale = 'zh-CN' | 'en-US'

export const i18n = createI18n({
  legacy: false,
  locale: 'en-US',
  fallbackLocale: 'en-US',
  messages: {
    'zh-CN': zhCN,
    'en-US': enUS
  }
})

export function antdLocale(loc: SupportedLocale) {
  return loc === 'zh-CN' ? zhCNAntd : enUSAntd
}

// Ant Design's pickers take month and weekday names from Day.js, so its
// global locale follows the app locale together with the Ant locale.
export function applyDayjsLocale(loc: SupportedLocale) {
  dayjs.locale(loc === 'zh-CN' ? 'zh-cn' : 'en')
}
