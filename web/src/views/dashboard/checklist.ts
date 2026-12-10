import type { CloudKeyApi } from '@/api/credentials/cloud-key'
import type { KubeconfigApi } from '@/api/credentials/kubeconfig'
import type { SshKeyApi } from '@/api/credentials/ssh-key'
import type { AssetsAccountApi } from '@/api/assets/account'
import type { AssetsSyncApi } from '@/api/assets/sync'
import type { ClusterApi } from '@/api/k8s/cluster'
import type { DockerHostApi } from '@/api/docker/host'
import type { AppsApplicationApi } from '@/api/apps/application'

export interface DashboardApis {
  cloudKeyApi: CloudKeyApi
  kubeconfigApi: KubeconfigApi
  sshKeyApi: SshKeyApi
  assetsAccountApi: AssetsAccountApi
  assetsSyncApi: AssetsSyncApi
  clusterApi: ClusterApi
  dockerHostApi: DockerHostApi
  appsApplicationApi: AppsApplicationApi
}

export type ProbeKey =
  | 'cloud_key' | 'cloud_account' | 'first_sync'
  | 'kubeconfig' | 'cluster' | 'ssh_key' | 'docker_host' | 'application'

export interface Probe {
  key: ProbeKey
  permission: string
  route: string
  // Number of existing records; one-row pages keep each probe cheap.
  count: (apis: DashboardApis) => Promise<number>
}

export const probes: Record<ProbeKey, Probe> = {
  cloud_key: {
    key: 'cloud_key', permission: 'credentials:cloud_key:read', route: '/credentials/cloud-keys',
    count: async ({ cloudKeyApi }) => (await cloudKeyApi.list({ page: 1, page_size: 1 })).total,
  },
  cloud_account: {
    key: 'cloud_account', permission: 'assets:account:read', route: '/assets/inventory/accounts',
    count: async ({ assetsAccountApi }) => (await assetsAccountApi.list({ page: 1, size: 1 })).total,
  },
  first_sync: {
    key: 'first_sync', permission: 'assets:sync:read', route: '/assets/inventory/sync-runs',
    count: async ({ assetsSyncApi }) => (await assetsSyncApi.listRuns({ status: 'success', page: 1, size: 1 })).total,
  },
  kubeconfig: {
    key: 'kubeconfig', permission: 'credentials:kubeconfig:read', route: '/credentials/kubeconfigs',
    count: async ({ kubeconfigApi }) => (await kubeconfigApi.list({ page: 1, page_size: 1 })).total,
  },
  cluster: {
    key: 'cluster', permission: 'k8s:cluster:read', route: '/containers/kubernetes/clusters',
    count: async ({ clusterApi }) => (await clusterApi.list({ page: 1, page_size: 1 })).total,
  },
  ssh_key: {
    key: 'ssh_key', permission: 'credentials:ssh_key:read', route: '/credentials/ssh-keys',
    count: async ({ sshKeyApi }) => (await sshKeyApi.list({ page: 1, page_size: 1 })).total,
  },
  docker_host: {
    key: 'docker_host', permission: 'docker:environment:read', route: '/containers/docker/hosts',
    count: async ({ dockerHostApi }) => (await dockerHostApi.list({ page: 1, page_size: 1 })).total,
  },
  application: {
    key: 'application', permission: 'apps:application:read', route: '/apps/applications',
    count: async ({ appsApplicationApi }) => (await appsApplicationApi.list({ page: 1, page_size: 1 })).total,
  },
}

// Two real setup sequences: each step depends on the one before it.
export const checklistGroups: { key: 'inventory' | 'kubernetes' | 'docker'; steps: ProbeKey[] }[] = [
  { key: 'inventory', steps: ['cloud_key', 'cloud_account', 'first_sync'] },
  { key: 'kubernetes', steps: ['kubeconfig', 'cluster', 'application'] },
  { key: 'docker', steps: ['ssh_key', 'docker_host'] },
]

// Connected-estate summary shown in the banner.
export const estateKeys: ProbeKey[] = ['cloud_account', 'cluster', 'docker_host', 'application']

// undefined = not loaded yet; null = the probe failed.
export type Counts = Partial<Record<ProbeKey, number | null>>

export function visibleProbes(keys: ProbeKey[], permissions: readonly string[]): ProbeKey[] {
  return keys.filter(key => permissions.includes(probes[key].permission))
}

export async function loadCounts(keys: ProbeKey[], apis: DashboardApis): Promise<Counts> {
  const settled = await Promise.allSettled(keys.map(key => probes[key].count(apis)))
  const counts: Counts = {}
  keys.forEach((key, index) => {
    const result = settled[index]
    counts[key] = result?.status === 'fulfilled' && Number.isFinite(result.value) ? result.value : null
  })
  return counts
}

export function isDone(counts: Counts, key: ProbeKey): boolean {
  const value = counts[key]
  return typeof value === 'number' && value > 0
}

export function progress(keys: ProbeKey[], counts: Counts): { done: number; total: number } {
  return { done: keys.filter(key => isDone(counts, key)).length, total: keys.length }
}
