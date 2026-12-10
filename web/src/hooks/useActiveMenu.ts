import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { useMenuStore } from '@/stores/menu'
import { highlightsInventory } from '@/views/assets/sections'
import type { MeMenuNode } from '@/types/api'

// Ancestor chain (root first) of the node with the given code.
export function menuTrail(nodes: MeMenuNode[], code: string, parents: MeMenuNode[] = []): MeMenuNode[] | undefined {
  for (const node of nodes) {
    if (node.code === code) return [...parents, node]
    const found = node.children && menuTrail(node.children, code, [...parents, node])
    if (found) return found
  }
}

// Resolves the menu entry for the current route: the longest matching path
// wins, and asset detail URLs belong to the Inventory entry.
export function useActiveMenu() {
  const menu = useMenuStore()
  const route = useRoute()

  const codeByPath = computed(() => {
    const map = new Map<string, string>()
    const walk = (ns: MeMenuNode[]) => {
      for (const n of ns) {
        if (n.path) map.set(n.path, n.code)
        if (n.children?.length) walk(n.children)
      }
    }
    walk(menu.tree)
    return map
  })

  const currentKey = computed(() => {
    if (highlightsInventory(route.path) && [...codeByPath.value.values()].includes('assets.inventory')) return 'assets.inventory'
    return [...codeByPath.value.entries()]
      .filter(([path]) => route.path === path || route.path.startsWith(`${path}/`))
      .sort(([a], [b]) => b.length - a.length)[0]?.[1] ?? ''
  })

  const trail = computed(() => (currentKey.value ? menuTrail(menu.tree, currentKey.value) ?? [] : []))

  return { currentKey, trail }
}
