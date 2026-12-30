import type { RouteLocationNormalized, RouteRecordRaw } from 'vue-router'
import WorkspaceView from '@/components/layout/WorkspaceView.vue'
import { inventorySections, syncSections } from '@/views/assets/sections'
import { sectionRouteMeta } from '@/utils/section-access'
import { dockerSections, kubernetesSections } from '@/views/containers/sections'

// The root renders child pages in isolated sessions while App.vue selects
// the surrounding layout. Sessions retain approved controls, not components.
const RouterViewPassthrough = WorkspaceView

export const staticRoutes: RouteRecordRaw[] = [
  {
    path: '/login',
    name: 'login',
    component: () => import('@/views/auth/Login.vue'),
    meta: { public: true, layout: 'blank' }
  },
  {
    path: '/403',
    name: 'forbidden',
    component: () => import('@/views/errors/403.vue'),
    meta: { public: true, layout: 'blank' }
  },
  {
    path: '/404',
    name: 'notfound',
    component: () => import('@/views/errors/404.vue'),
    meta: { public: true, layout: 'blank' }
  },
  {
    path: '/500',
    name: 'serverError',
    component: () => import('@/views/errors/500.vue'),
    meta: { public: true, layout: 'blank' }
  },
  {
    path: '/',
    name: 'root',
    component: RouterViewPassthrough,
    redirect: '/dashboard',
    children: [
      {
        path: 'workspace',
        name: 'workspace',
        redirect: '/dashboard'
      },
      ...kubernetesSections.map(section => ({
        path: `containers/kubernetes/${section.key}`,
        name: `containers.kubernetes.${section.key}`,
        component: () => import('@/views/containers/Kubernetes.vue'),
        meta: { permissionsAny: [...section.permissions], kubernetesSection: section.key },
      })),
      ...dockerSections.map(section => ({
        path: `containers/docker/${section.key}`,
        name: `containers.docker.${section.key}`,
        component: () => import('@/views/containers/Docker.vue'),
        meta: { permission: 'docker:environment:read', permissionsAny: [...section.permissions], dockerSection: section.key },
      })),
      {
        path: 'containers/docker/compose/:id(\\d+)',
        name: 'containers.docker.compose.detail',
        component: () => import('@/views/containers/docker/compose/AppDetail.vue'),
        meta: { permission: 'docker:environment:read', permissionsAny: ['docker:compose:read'], dockerSection: 'compose' },
      },
      ...[
        ['clusters', 'clusters', 'k8s:cluster:read'],
        ['nodes', 'nodes', 'k8s:cluster_resource:read'],
        ['workloads', 'workloads', 'k8s:workload:read'],
        ['network', 'network', 'k8s:network:read'],
        ['config', 'configs', 'k8s:config:read'],
        ['cluster-resources', 'namespaces', 'k8s:cluster_resource:read'],
      ].map(([legacy, section, permission]) => ({
        path: `k8s/${legacy}`,
        name: `k8s.${legacy}.compatibility`,
        component: () => import('@/views/containers/Kubernetes.vue'),
        meta: { permission },
        beforeEnter: (to: RouteLocationNormalized) => ({ path: `/containers/kubernetes/${section}`, query: to.query, hash: to.hash, replace: true }),
      })),
      {
        path: 'profile',
        name: 'profile',
        component: () => import('@/views/profile/Index.vue')
      },
      // Helm application sub-routes — Detail/Install/Upgrade are reachable from
      // the list page but are not menu nodes themselves. Registered here so
      // their perm meta gates the route guard the same way menu routes do.
      {
        path: 'apps/applications/new',
        name: 'apps.applications.new',
        component: () => import('@/views/apps/applications/Install.vue'),
        meta: { permission: 'apps:application:write' }
      },
      {
        path: 'apps/applications/:id(\\d+)',
        name: 'apps.applications.detail',
        component: () => import('@/views/apps/applications/Detail.vue'),
        meta: { permission: 'apps:application:read' }
      },
      {
        path: 'apps/applications/:id(\\d+)/upgrade',
        name: 'apps.applications.upgrade',
        component: () => import('@/views/apps/applications/Upgrade.vue'),
        meta: { permission: 'apps:release:upgrade' }
      },
      ...inventorySections.map(section => ({
        path: `assets/inventory/${section.key}`,
        name: `assets.inventory.${section.key}`,
        component: () => import('@/views/assets/Inventory.vue'),
        meta: { ...sectionRouteMeta(section), assetsSection: section.key },
      })),
      ...syncSections.map(section => ({
        path: `assets/sync/${section.key}`,
        name: `assets.sync.${section.key}`,
        component: () => import('@/views/assets/SyncCenter.vue'),
        meta: { ...sectionRouteMeta(section), syncSection: section.key },
      })),
      ...([
        ['vpcs', 'vpcs'],
        ['firewalls', 'firewalls'],
        ['instances', 'instances'],
        ['databases', 'databases'],
        ['security-groups', 'firewalls'],
      ] as const).map(([legacy, section]) => ({
        path: `assets/${legacy}`,
        name: `assets.${legacy}.compatibility`,
        component: () => import('@/views/assets/Inventory.vue'),
        // The legacy URL is gated exactly like the section it opens.
        meta: sectionRouteMeta(inventorySections.find(item => item.key === section)!),
        // A navigation guard runs after the global permission check. A route
        // redirect would skip that check on this compatibility record.
        beforeEnter: (to: RouteLocationNormalized) => ({ path: `/assets/inventory/${section}`, query: to.query, hash: to.hash, replace: true }),
      })),
      // Accounts and sync runs moved from Inventory to the Sync Center. Old
      // URLs are gated like the section they open, then forwarded.
      ...([
        ['inventory/accounts', 'assets.inventory.accounts.compatibility', 'accounts'],
        ['cloud-accounts', 'assets.cloud-accounts.compatibility', 'accounts'],
        ['inventory/sync-runs', 'assets.inventory.sync-runs.compatibility', 'runs'],
        ['sync-runs', 'assets.sync-runs.compatibility', 'runs'],
      ] as const).map(([legacy, name, section]) => ({
        path: `assets/${legacy}`,
        name,
        component: () => import('@/views/assets/SyncCenter.vue'),
        meta: sectionRouteMeta(syncSections.find(item => item.key === section)!),
        beforeEnter: (to: RouteLocationNormalized) => ({ path: `/assets/sync/${section}`, query: to.query, hash: to.hash, replace: true }),
      })),
      {
        path: 'assets/vpcs/:id',
        name: 'assets.vpcs.detail',
        component: () => import('@/views/assets/vpcs/Detail.vue'),
        meta: { permission: 'assets:resource:read' }
      },
      ...(['instances', 'databases', 'firewalls', 'subnets'] as const).map(path => ({
        path: `assets/${path}/:id`,
        name: `assets.${path}.detail`,
        component: () => import('@/views/assets/components/AssetDetail.vue'),
        props: (route: RouteLocationNormalized) => ({
          family: { instances: 'instance', databases: 'database', firewalls: 'firewall', subnets: 'subnet' }[path],
          assetKey: typeof route.params.id === 'string' ? route.params.id : undefined,
        }),
        meta: { permission: 'assets:resource:read' },
      })),
    ]
  },
  {
    path: '/:pathMatch(.*)*',
    name: 'catchall',
    component: () => import('@/views/errors/404.vue'),
    meta: { layout: 'blank' }
  }
]
