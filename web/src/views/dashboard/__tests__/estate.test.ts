import { describe, expect, it, vi } from 'vitest'
import { columnLive, lanes, loadCounts, nodes, nodeState, visibleLanes, type EstateApis } from '../estate'

function apis(overrides: Partial<Record<string, number | Error>> = {}): EstateApis {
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
    assetsResourceApi: { listInstances: page('instance'), listDatabases: page('database') },
    clusterApi: { list: page('cluster') },
    dockerHostApi: { list: page('docker_host') },
    appsApplicationApi: { list: page('application') },
  } as unknown as EstateApis
}

describe('dashboard estate map', () => {
  it('links cloud accounts to the Sync Center', () => {
    expect(nodes.cloud_account.route).toBe('/assets/sync/accounts')
  })

  it('links a resource reader\'s instance and database nodes to the Overview', () => {
    const keys = visibleLanes(['assets:resource:read']).flatMap(lane => lane.columns.flat())
    expect(keys).toEqual(['instance', 'database'])
    expect(keys.map(key => nodes[key].route)).toEqual(['/assets/overview', '/assets/overview'])
  })

  it('gives an account-only reader Cloud Accounts and nothing that links to the Overview', () => {
    const keys = visibleLanes(['assets:account:read']).flatMap(lane => lane.columns.flat())
    expect(keys).toEqual(['cloud_account'])
    expect(nodes.cloud_account.route).toBe('/assets/sync/accounts')
    expect(keys.filter(key => nodes[key].route === '/assets/overview')).toEqual([])
  })

  it('keeps only readable nodes and drops lanes with none', () => {
    const visible = visibleLanes(['k8s:cluster:read', 'assets:resource:read'])
    expect(visible).toEqual([
      { key: 'cloud', columns: [[], [], ['instance', 'database']] },
      { key: 'kubernetes', columns: [[], ['cluster'], []] },
    ])
    expect(visibleLanes([])).toEqual([])
  })

  it('records failed probes as unknown without failing the others', async () => {
    const counts = await loadCounts(['cloud_key', 'cloud_account', 'instance'], apis({ cloud_key: 2, cloud_account: new Error('boom') }))
    expect(counts).toEqual({ cloud_key: 2, cloud_account: null, instance: 0 })
  })

  it('uses one-row pages for every probe', async () => {
    const a = apis()
    await loadCounts(['instance', 'cluster', 'cloud_account'], a)
    expect(a.assetsResourceApi.listInstances).toHaveBeenCalledWith({ page: 1, size: 1 })
    expect(a.clusterApi.list).toHaveBeenCalledWith({ page: 1, page_size: 1 })
    expect(a.assetsAccountApi.list).toHaveBeenCalledWith({ page: 1, size: 1 })
  })

  it('points at the next missing link in each chain', () => {
    const columns = lanes[0]!.columns
    const counts = { cloud_key: 1, cloud_account: 0, instance: 0, database: 0 }
    expect(nodeState(columns, 0, 'cloud_key', counts)).toBe('active')
    expect(nodeState(columns, 1, 'cloud_account', counts)).toBe('next')
    expect(nodeState(columns, 2, 'instance', counts)).toBe('waiting')
    expect(nodeState(columns, 2, 'database', { ...counts, database: null })).toBe('unknown')
    expect(nodeState(columns, 0, 'cloud_key', { cloud_key: 0 })).toBe('next')
    expect(columnLive(columns, 0, counts)).toBe(true)
    expect(columnLive(columns, 1, counts)).toBe(false)
  })

  it('does not block a node whose prerequisite the user cannot read', () => {
    expect(nodeState([[], ['cluster'], []], 1, 'cluster', { cluster: 0 })).toBe('next')
  })

  it('lists every node exactly once', () => {
    const keys = lanes.flatMap(lane => lane.columns.flat())
    expect(new Set(keys).size).toBe(keys.length)
    expect(keys).toHaveLength(9)
  })
})

describe('nodeState with a data scope', () => {
  const columns = [['cloud_key'], ['cloud_account'], ['instance', 'database']] as Parameters<typeof nodeState>[0]
  const counts = { cloud_key: 1, cloud_account: 1, instance: 0, database: 2 }

  it('marks an empty resource node outside the caller\'s families', () => {
    expect(nodeState(columns, 2, 'instance', counts, ['database'])).toBe('out_of_scope')
    expect(nodeState(columns, 2, 'database', counts, ['database'])).toBe('active')
  })

  it('keeps the next step when the family is in scope or the scope is unknown', () => {
    expect(nodeState(columns, 2, 'instance', counts, ['instance'])).toBe('next')
    expect(nodeState(columns, 2, 'instance', counts, null)).toBe('next')
    expect(nodeState(columns, 2, 'instance', counts)).toBe('next')
  })

  it('never marks nodes without a family', () => {
    expect(nodeState(columns, 1, 'cloud_account', { ...counts, cloud_account: 0 }, [])).toBe('next')
  })
})
