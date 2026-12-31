import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { describe, expect, it } from 'vitest'

const root = join(process.cwd(), 'src/views/assets')

function vueFiles(dir: string, files: string[] = []): string[] {
  for (const entry of readdirSync(dir)) {
    const path = join(dir, entry)
    if (entry === '__tests__') continue
    if (statSync(path).isDirectory()) vueFiles(path, files)
    else if (entry.endsWith('.vue')) files.push(path)
  }
  return files
}

const expectedGates: Record<string, string[]> = {
  'Inventory.vue': ['system:data_policy:read+system:data_policy:write', 'system:data_policy:read+system:data_policy:write'],
  'Overview.vue': ['system:data_policy:read+system:data_policy:write'],
  'NetworkSection.vue': ['system:data_policy:read+system:data_policy:write', 'system:data_policy:read+system:data_policy:write'],
  'SyncCenter.vue': ['system:data_policy:read+system:data_policy:write', 'system:data_policy:read+system:data_policy:write'],
  'cloud-accounts/Form.vue': [],
  'components/AssetFilters.vue': [],
  'components/AssetDetail.vue': [],
  'components/AssetRelated.vue': [],
  'components/RelationFilterBanner.vue': [],
  'components/DetailSections.vue': [],
  'components/FirewallRules.vue': [],
  'components/AssetHistory.vue': [],
  'components/ChangeDiff.vue': [],
  'components/HistoryFacts.vue': [],
  'components/TagsCell.vue': [],
  'components/VPCSubnets.vue': [],
  'changes/List.vue': [],
  'cloud-accounts/List.vue': [
    'assets:account:write',
    'assets:account:write',
    'assets:account:write',
    'assets:account:delete',
  ],
  'databases/List.vue': [],
  'firewalls/List.vue': [],
  'instances/List.vue': [],
  'search/List.vue': [],
  'security-groups/List.vue': [],
  'subnets/List.vue': [],
  'sync-rounds/List.vue': [],
  'sync-rounds/RoundDrawer.vue': [],
  'sync-runs/Health.vue': [],
  'sync-runs/List.vue': [],
  'sync-runs/Runs.vue': [],
  'vpcs/Detail.vue': [],
  'vpcs/List.vue': [],
}

const expectedOperations: Record<string, Array<{ testID: string; permission: string }>> = {
  'changes/List.vue': [],
  'cloud-accounts/List.vue': [
    { testID: 'data-testid="create-account"', permission: 'assets:account:write' },
    { testID: ':data-testid="`sync-${record.id}`"', permission: 'assets:account:write' },
    { testID: ':data-testid="`edit-${record.id}`"', permission: 'assets:account:write' },
    { testID: ':data-testid="`delete-${record.id}`"', permission: 'assets:account:delete' },
  ],
}

describe('assets v-permission audit', () => {
  const files = vueFiles(root)

  it('enumerates every assets page so new pages cannot bypass the audit', () => {
    expect(files.map(file => relative(root, file)).sort()).toEqual(Object.keys(expectedGates).sort())
  })

  for (const file of files) {
    const name = relative(root, file)
    it(`${name} declares exactly its audited mutation gates`, () => {
      const source = readFileSync(file, 'utf8')
      // Single codes read as the code; arrays (all required) read as codes joined by '+'.
      const declared = [
        ...[...source.matchAll(/v-permission=["']'([^"']+)'["']/g)].map(match => match[1]),
        ...[...source.matchAll(/v-permission="\[([^\]]+)\]"/g)].map(match => match[1]!.split(',').map(code => code.trim().replace(/^'|'$/g, '')).join('+')),
      ].sort()
      expect(declared).toEqual([...(expectedGates[name] ?? [])].sort())

      for (const operation of expectedOperations[name] ?? []) {
        const marker = source.indexOf(operation.testID)
        expect(marker, `${name} missing ${operation.testID}`).toBeGreaterThanOrEqual(0)
        const openingTag = source.slice(source.lastIndexOf('<', marker), source.indexOf('>', marker) + 1)
        expect(openingTag).toContain(`v-permission="'${operation.permission}'"`)
      }
    })
  }
})
