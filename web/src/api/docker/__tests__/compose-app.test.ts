import axios, { type AxiosRequestConfig } from 'axios'
import MockAdapter from 'axios-mock-adapter'
import { expect, it } from 'vitest'
import { makeDockerComposeAppApi } from '../compose-app'

it('gives the synchronous delete a timeout longer than the server teardown budget', async () => {
  const http = axios.create({ timeout: 30_000 })
  const mock = new MockAdapter(http)
  let seen: AxiosRequestConfig | undefined
  mock.onDelete('/docker/compose-apps/7').reply(config => {
    seen = config
    return [200, { code: 0, data: { leftover_note: true }, message: '' }]
  })
  const out = await makeDockerComposeAppApi(http).remove(7, { mode: 'teardown' })
  expect(out).toEqual({ leftover_note: true })
  // TeardownTimeout is 3 minutes on the server; the client waits 4.
  expect(seen?.timeout).toBe(4 * 60_000)
  expect(seen?.params).toEqual({ mode: 'teardown' })
  mock.restore()
})

it('keeps the default timeout for other requests', async () => {
  const http = axios.create({ timeout: 30_000 })
  const mock = new MockAdapter(http)
  let seen: AxiosRequestConfig | undefined
  mock.onGet('/docker/compose-apps/7').reply(config => {
    seen = config
    return [200, { code: 0, data: { id: 7 }, message: '' }]
  })
  await makeDockerComposeAppApi(http).get(7)
  expect(seen?.timeout).toBe(30_000)
  mock.restore()
})
