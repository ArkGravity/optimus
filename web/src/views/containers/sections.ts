export const kubernetesSections = [
  { key: 'clusters', label: 'menu.k8s.clusters', permissions: ['k8s:cluster:read'] },
  { key: 'nodes', label: 'containers.nodes', permissions: ['k8s:cluster_resource:read'] },
  { key: 'namespaces', label: 'containers.namespaces', permissions: ['k8s:cluster_resource:read'] },
  { key: 'workloads', label: 'menu.k8s.workloads', permissions: ['k8s:workload:read'] },
  { key: 'network', label: 'menu.k8s.network', permissions: ['k8s:network:read'] },
  { key: 'storage', label: 'containers.storage', permissions: ['k8s:storage:read'] },
  { key: 'configs', label: 'containers.configs', permissions: ['k8s:config:read', 'k8s:secret:read'] },
] as const

export const kubernetesPermissions = [...new Set(kubernetesSections.flatMap(section => [...section.permissions]))]

// The Environment sections are readable with docker:environment:read; the write
// permission only gates mutation controls inside the sections. Compose also
// needs docker:environment:read (its route meta requires both) because it
// reuses the host list.
export const dockerSections = [
  { key: 'hosts', label: 'docker.sections.hosts', permissions: ['docker:environment:read'] },
  { key: 'images', label: 'docker.sections.images', permissions: ['docker:environment:read'] },
  { key: 'containers', label: 'docker.sections.containers', permissions: ['docker:environment:read'] },
  { key: 'compose', label: 'docker.sections.compose', permissions: ['docker:compose:read'] },
] as const

// Menu-level gate: every Docker section additionally requires environment read.
export const dockerPermissions = ['docker:environment:read']
