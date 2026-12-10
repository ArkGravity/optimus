import { describe, expect, it, vi } from 'vitest'
import { checklistGroups, estateKeys, isDone, loadCounts, progress, visibleProbes, type DashboardApis } from '../checklist'

function apis(overrides: Partial<Record<string, number | Error>> = {}): DashboardApis {
  const page = (key: string) => vi.fn(async () => {
    const value = overrides[key] ?? 0
    if (value instanceof Error) throw value
    return { items: [], total: value }
  })
  return {
    cloudKeyApi: { list: page('cloud_key') },
    kubeconfigApi: { list: page('kubeconfig') },
    sshKeyApi: { list: page('ssh_key') },
    assetsAccountApi: { list: page('cloud_account') },
    assetsSyncApi: { listRuns: page('first_sync') },
    clusterApi: { list: page('cluster') },
    dockerHostApi: { list: page('docker_host') },
    appsApplicationApi: { list: page('application') },
  } as unknown as DashboardApis
}

describe('dashboard checklist', () => {
  it('hides steps the user cannot read', () => {
    expect(visibleProbes(['cloud_key', 'cluster', 'docker_host'], ['k8s:cluster:read'])).toEqual(['cluster'])
    expect(visibleProbes(estateKeys, [])).toEqual([])
  })

  it('marks a step done only for a positive count and tolerates failed probes', async () => {
    const counts = await loadCounts(['cloud_key', 'cloud_account', 'first_sync'], apis({ cloud_key: 2, cloud_account: new Error('boom') }))
    expect(counts).toEqual({ cloud_key: 2, cloud_account: null, first_sync: 0 })
    expect(isDone(counts, 'cloud_key')).toBe(true)
    expect(isDone(counts, 'cloud_account')).toBe(false)
    expect(isDone(counts, 'first_sync')).toBe(false)
    expect(progress(['cloud_key', 'cloud_account', 'first_sync'], counts)).toEqual({ done: 1, total: 3 })
  })

  it('probes successful sync runs with one-row pages', async () => {
    const a = apis({ first_sync: 1 })
    await loadCounts(['first_sync', 'cluster'], a)
    expect(a.assetsSyncApi.listRuns).toHaveBeenCalledWith({ status: 'success', page: 1, size: 1 })
    expect(a.clusterApi.list).toHaveBeenCalledWith({ page: 1, page_size: 1 })
  })

  it('covers every probe exactly once across the groups', () => {
    const keys = checklistGroups.flatMap(group => group.steps)
    expect(new Set(keys).size).toBe(keys.length)
    expect(keys).toHaveLength(8)
  })
})
