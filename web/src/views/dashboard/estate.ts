import type { CloudKeyApi } from '@/api/credentials/cloud-key'
import type { KubeconfigApi } from '@/api/credentials/kubeconfig'
import type { SshKeyApi } from '@/api/credentials/ssh-key'
import type { AssetsAccountApi } from '@/api/assets/account'
import type { AssetsResourceApi } from '@/api/assets/resource'
import type { ClusterApi } from '@/api/k8s/cluster'
import type { DockerHostApi } from '@/api/docker/host'
import type { AppsApplicationApi } from '@/api/apps/application'

export interface EstateApis {
  cloudKeyApi: CloudKeyApi
  kubeconfigApi: KubeconfigApi
  sshKeyApi: SshKeyApi
  assetsAccountApi: AssetsAccountApi
  assetsResourceApi: AssetsResourceApi
  clusterApi: ClusterApi
  dockerHostApi: DockerHostApi
  appsApplicationApi: AppsApplicationApi
}

export type NodeKey =
  | 'cloud_key' | 'cloud_account' | 'instance' | 'database'
  | 'kubeconfig' | 'cluster' | 'application'
  | 'ssh_key' | 'docker_host'

export interface EstateNode {
  key: NodeKey
  permission: string
  route: string
  // Asset data-scope family the node lists, when the node is an asset list.
  family?: string
  // Number of existing records; one-row pages keep each probe cheap.
  count: (apis: EstateApis) => Promise<number>
}

export const nodes: Record<NodeKey, EstateNode> = {
  cloud_key: {
    key: 'cloud_key', permission: 'credentials:cloud_key:read', route: '/credentials/cloud-keys',
    count: async ({ cloudKeyApi }) => (await cloudKeyApi.list({ page: 1, page_size: 1 })).total,
  },
  cloud_account: {
    key: 'cloud_account', permission: 'assets:account:read', route: '/assets/sync/accounts',
    count: async ({ assetsAccountApi }) => (await assetsAccountApi.list({ page: 1, size: 1 })).total,
  },
  // Resource nodes open the Assets Overview, which summarizes every family.
  instance: {
    key: 'instance', permission: 'assets:resource:read', route: '/assets/overview', family: 'instance',
    count: async ({ assetsResourceApi }) => (await assetsResourceApi.listInstances({ page: 1, size: 1 })).total,
  },
  database: {
    key: 'database', permission: 'assets:resource:read', route: '/assets/overview', family: 'database',
    count: async ({ assetsResourceApi }) => (await assetsResourceApi.listDatabases({ page: 1, size: 1 })).total,
  },
  kubeconfig: {
    key: 'kubeconfig', permission: 'credentials:kubeconfig:read', route: '/credentials/kubeconfigs',
    count: async ({ kubeconfigApi }) => (await kubeconfigApi.list({ page: 1, page_size: 1 })).total,
  },
  cluster: {
    key: 'cluster', permission: 'k8s:cluster:read', route: '/containers/kubernetes/clusters',
    count: async ({ clusterApi }) => (await clusterApi.list({ page: 1, page_size: 1 })).total,
  },
  application: {
    key: 'application', permission: 'apps:application:read', route: '/apps/applications',
    count: async ({ appsApplicationApi }) => (await appsApplicationApi.list({ page: 1, page_size: 1 })).total,
  },
  ssh_key: {
    key: 'ssh_key', permission: 'credentials:ssh_key:read', route: '/credentials/ssh-keys',
    count: async ({ sshKeyApi }) => (await sshKeyApi.list({ page: 1, page_size: 1 })).total,
  },
  docker_host: {
    key: 'docker_host', permission: 'docker:environment:read', route: '/containers/docker/hosts',
    count: async ({ dockerHostApi }) => (await dockerHostApi.list({ page: 1, page_size: 1 })).total,
  },
}

export type LaneKey = 'cloud' | 'kubernetes' | 'docker'

// Each lane is a dependency chain: credentials unlock connections, which in
// turn surface resources. Columns are credentials, connections, resources.
export const lanes: { key: LaneKey; columns: NodeKey[][] }[] = [
  { key: 'cloud', columns: [['cloud_key'], ['cloud_account'], ['instance', 'database']] },
  { key: 'kubernetes', columns: [['kubeconfig'], ['cluster'], ['application']] },
  { key: 'docker', columns: [['ssh_key'], ['docker_host'], []] },
]

// undefined = not loaded yet; null = the probe failed.
export type Counts = Partial<Record<NodeKey, number | null>>

export type NodeState = 'active' | 'next' | 'waiting' | 'unknown' | 'out_of_scope'

// Lanes limited to the nodes the user may read; empty lanes are dropped.
export function visibleLanes(permissions: readonly string[]) {
  return lanes
    .map(lane => ({
      key: lane.key,
      columns: lane.columns.map(column => column.filter(key => permissions.includes(nodes[key].permission))),
    }))
    .filter(lane => lane.columns.some(column => column.length))
}

export async function loadCounts(keys: NodeKey[], apis: EstateApis): Promise<Counts> {
  const settled = await Promise.allSettled(keys.map(key => nodes[key].count(apis)))
  const counts: Counts = {}
  keys.forEach((key, index) => {
    const result = settled[index]
    counts[key] = result?.status === 'fulfilled' && Number.isFinite(result.value) ? result.value : null
  })
  return counts
}

export function isActive(counts: Counts, key: NodeKey): boolean {
  const value = counts[key]
  return typeof value === 'number' && value > 0
}

// A column feeds the next one once any of its visible nodes has records.
// An unreadable (empty) previous column does not block the user.
export function columnLive(columns: NodeKey[][], index: number, counts: Counts): boolean {
  const column = columns[index]
  if (!column) return false
  return column.some(key => isActive(counts, key))
}

// families is the caller's asset data scope (null or omitted = unknown). An
// empty asset node outside it cannot be filled by a sync, so it says so
// instead of suggesting the next step.
export function nodeState(
  columns: NodeKey[][], index: number, key: NodeKey, counts: Counts, families?: readonly string[] | null,
): NodeState {
  const value = counts[key]
  if (value === null || value === undefined) return 'unknown'
  if (value > 0) return 'active'
  const family = nodes[key].family
  if (family && families && !families.includes(family)) return 'out_of_scope'
  const previous = columns[index - 1]
  if (index === 0 || !previous?.length || columnLive(columns, index - 1, counts)) return 'next'
  return 'waiting'
}
