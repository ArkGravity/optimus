// Access rule shared by page sections, their routes and dashboard widgets.
// A section opens when the user holds any of its codes, or every code when
// requireAll is set (the server checks those codes together).
export interface SectionAccess {
  permissions: readonly string[]
  requireAll?: boolean
}

// granted is the user's codes or a lookup such as usePermission().has.
export function canOpenSection(section: SectionAccess, granted: readonly string[] | ((code: string) => boolean)): boolean {
  const has = typeof granted === 'function' ? granted : (code: string) => granted.includes(code)
  return section.requireAll ? section.permissions.every(has) : section.permissions.some(has)
}

// Route meta enforcing the same rule in the router guard.
export function sectionRouteMeta(section: SectionAccess): { permissionsAny: string[] } | { permissionsAll: string[] } {
  return section.requireAll ? { permissionsAll: [...section.permissions] } : { permissionsAny: [...section.permissions] }
}
