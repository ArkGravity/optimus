import { flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createI18n } from 'vue-i18n'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { message } from 'ant-design-vue'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import { BizError } from '@/utils/http-error'
import Login from '../Login.vue'

const formStub = { template: '<form @submit.prevent="$emit(\'finish\')"><slot /></form>', emits: ['finish'] }

async function submit(locale: 'en-US' | 'zh-CN', error: unknown) {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en-US', missingWarn: false, fallbackWarn: false, messages: { 'en-US': enUS, 'zh-CN': zhCN } })
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:p(.*)*', component: { template: '<div />' } }] })
  const login = vi.fn().mockRejectedValue(error)
  const wrapper = mount(Login, { global: {
    plugins: [createPinia(), router, i18n],
    provide: { authApi: { login } },
    stubs: { 'a-card': { template: '<div><slot /></div>' }, 'a-form': formStub, 'a-form-item': { template: '<div><slot /></div>' }, 'a-input': true, 'a-input-password': true, 'a-button': true },
  } })
  await wrapper.get('form').trigger('submit')
  await flushPromises()
  wrapper.unmount()
  return login
}

afterEach(() => vi.restoreAllMocks())

describe('login rate limit', () => {
  it.each([
    { locale: 'en-US' as const, text: 'Too many sign-in attempts. Wait a moment and try again.' },
    { locale: 'zh-CN' as const, text: '登录尝试过于频繁，请稍后再试' },
  ])('shows the localized rate-limit text for 42901 in $locale', async ({ locale, text }) => {
    const error = vi.spyOn(message, 'error').mockImplementation((() => undefined) as never)
    const login = await submit(locale, new BizError(42901, 'too many login attempts', 'auth.rate_limited'))
    expect(login).toHaveBeenCalledTimes(1)
    expect(error).toHaveBeenCalledWith(text)
  })

  it('treats a bare HTTP 429 without an envelope as rate limited', async () => {
    const error = vi.spyOn(message, 'error').mockImplementation((() => undefined) as never)
    await submit('en-US', { response: { status: 429 } })
    expect(error).toHaveBeenCalledWith('Too many sign-in attempts. Wait a moment and try again.')
  })

  it('keeps the invalid credentials text', async () => {
    const error = vi.spyOn(message, 'error').mockImplementation((() => undefined) as never)
    await submit('en-US', new BizError(40101, 'invalid credentials', 'auth.invalid_credentials'))
    expect(error).toHaveBeenCalledWith('Invalid username or password')
  })
})
