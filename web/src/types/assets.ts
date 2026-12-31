export type Provider = 'aws' | 'aliyun' | 'gcp'
export type AssetFamily = 'instance' | 'vpc' | 'subnet' | 'database' | 'firewall'
export type AssetKey = `${Provider}:${AssetFamily}:${number}`
export type LocationType = 'global' | 'region' | 'zone'
// Tag filter operators; an absent operator keeps the legacy matching.
export type TagOp = 'exists' | 'equals' | 'empty' | 'missing'
// Per-row tag status: observed or unknown evidence, else the provider capability.
export type TagStatus = 'observed' | 'unknown' | 'not_collected' | 'not_applicable'

// Tag evidence carried by every resource row.
export interface TagEvidence {
  tags_observed_at: string | null
  tag_status: TagStatus
}

// Use the server key for row identity and links; numeric IDs are legacy aliases.
export interface AssetIdentity extends TagEvidence {
  asset_key: AssetKey
  provider: Provider
  project_id: string
  location_type: LocationType
  location: string
  zone: string
  native_id: string
  native_status: string
}

export interface NetworkInterface {
  id: string
  name: string
  network_ref: string
  subnet_ref: string
  private_ipv4: string[]
  public_ipv4: string[]
  private_ipv6: string[]
  public_ipv6: string[]
}
export interface GCPAliasRange {
  cidr: string
  subnetwork_range_name?: string
}
export interface GCPExternalIPv6 {
  name?: string
  address: string
  prefix_length?: number
}
export interface GCPNetworkInterfaceDetails {
  interface_index: number
  name?: string
  stack_type?: string
  ipv6_access_type?: string
  internal_ipv6_prefix_length?: number
  alias_ipv4_ranges?: GCPAliasRange[]
  alias_ipv6_ranges?: GCPAliasRange[]
  external_ipv6?: GCPExternalIPv6[]
}
export interface InstanceNativeDetails {
  cpu_count?: number
  memory_mb?: number
  image_id?: string
  os?: string
  network_tags?: string[]
  resource_manager_tags?: Record<string, string>
  gcp_network_interfaces?: GCPNetworkInterfaceDetails[]
}
export interface VPCNativeDetails {
  mtu?: number
  routing_mode?: string
  auto_create_subnetworks?: boolean
}
export interface SubnetNativeDetails {
  available_ip_count?: number
  purpose?: string
  private_ip_google_access?: boolean
}
export interface DatabaseEndpoint {
  address: string
  port: number | null
  type: string
}
export interface GCPDatabaseIPAddress {
  address: string
  type: string
}
export interface GCPDatabaseDNSName {
  name: string
  connection_type?: string
  dns_scope?: string
  record_manager?: string
}
export interface DatabaseNativeDetails {
  primary_dns_name?: string
  write_endpoint?: string
  ipv6_address?: string
  secondary_gce_zone?: string
  gcp_ip_addresses?: GCPDatabaseIPAddress[]
  gcp_dns_names?: GCPDatabaseDNSName[]
  dns_name?: string
  psc_service_attachment_link?: string
  sql_network_architecture?: string
  database_installed_version?: string
  cpu_count?: number
  memory_mb?: number
  instance_type?: string
  storage_type?: string
  connection_name?: string
  availability_type?: string
  category?: string
}
export interface RegionOption { id: string; name: string }
export interface RegionOptionsResponse { items: RegionOption[] }

// Shapes mirror the backend assets DTOs. Field names intentionally remain
// snake_case so the TypeScript contracts match the JSON wire format directly.

// Every account row carries the caller's capability flags for that account.
interface CloudAccountFlags {
  can_sync: boolean
  can_manage: boolean
}

// A full row is returned to callers who may read the whole account.
export interface CloudAccountFullSummary extends CloudAccountFlags {
  id: number
  name: string
  provider: Provider
  cloudkey_id: number
  cloudkey_name: string
  project_id: string
  external_account_id: string
  scope_revision: number
  regions_count: number
  enabled: boolean
  last_sync_at?: string
  last_sync_status?: string
  created_at: string
  updated_at: string
  limited: false
  // A whole-account read grant; independent of can_manage.
  can_view_sync_history: boolean
  // The latest non-skipped round by admission order; present only for
  // whole-account readers holding assets:sync:read and assets:resource:read.
  last_round?: CloudAccountLastRound
}

export interface CloudAccountLastRound {
  round_id: number
  state: RoundState
  coverage: number | null
  started_at: string
}

// A limited row is a whitelist: every other field is absent on the wire.
export interface CloudAccountLimitedSummary extends CloudAccountFlags {
  id: number
  name: string
  provider: Provider
  limited: true
  can_view_sync_history?: never
}

export type CloudAccountSummary = CloudAccountFullSummary | CloudAccountLimitedSummary

// Limited rows never carry the flag; they read as false.
export function canViewSyncHistory(account: CloudAccountSummary): boolean {
  return !account.limited && account.can_view_sync_history === true
}

export interface CloudAccountDetail extends CloudAccountFullSummary {
  enabled_regions: string[]
  description: string
}

// Create and update return the full detail only to account readers.
export type CloudAccountWriteResult = CloudAccountDetail | { id: number }

// AssetsScopeSummary mirrors GET /assets/scope; it never exposes policy detail.
export interface AssetsScopeSummary {
  has_read_grant: boolean
  families: string[]
  can_create_account: boolean
}

export interface CreateCloudAccountRequest {
  project_id?: string
  name: string
  provider: Provider
  cloudkey_id: number
  enabled_regions: string[]
  enabled?: boolean
  description?: string
}

export interface UpdateCloudAccountRequest {
  provider?: never
  project_id?: never
  cloudkey_id?: never
  name?: string
  enabled_regions?: string[]
  enabled?: boolean
  description?: string
}

export interface InstanceSummary extends AssetIdentity {
  network_interfaces: NetworkInterface[]
  native_details: InstanceNativeDetails
  id: number
  cloud_account_id: number
  cloud_account_name?: string
  region: string
  instance_id: string
  name: string
  instance_type: string
  state: string
  private_ip?: string
  public_ip?: string
  vpc_id?: string
  subnet_id?: string
  availability_zone?: string
  launch_time?: string
  tags: Record<string, string>
  last_seen_at: string
  deleted: boolean
}

export interface VPCSummary extends AssetIdentity {
  network_ref: string
  cidr_blocks: string[]
  native_details: VPCNativeDetails
  id: number
  cloud_account_id: number
  cloud_account_name?: string
  region: string
  vpc_id: string
  name: string
  cidr_block?: string
  is_default: boolean | null
  state: string
  tags: Record<string, string>
  last_seen_at: string
  deleted: boolean
}

export interface SubnetSummary extends AssetIdentity {
  cloud_account_name?: string
  network_ref: string
  cidr_blocks: string[]
  native_details: SubnetNativeDetails
  id: number
  cloud_account_id: number
  region: string
  subnet_id: string
  vpc_id: string
  name: string
  cidr_block?: string
  availability_zone: string
  tags: Record<string, string>
  last_seen_at: string
  deleted: boolean
}

export interface DatabaseSummary extends AssetIdentity {
  name: string
  product: string
  endpoints: DatabaseEndpoint[]
  ha_mode: string | null
  native_details: DatabaseNativeDetails
  id: number
  cloud_account_id: number
  cloud_account_name?: string
  region: string
  db_instance_id: string
  engine: string
  engine_version: string
  instance_class: string
  status: string
  endpoint: string
  port?: number
  multi_az: boolean | null
  publicly_accessible: boolean | null
  storage_gb: number | null
  tags: Record<string, string>
  last_seen_at: string
  deleted: boolean
}

export type SyncRunStatus = 'running' | 'success' | 'failed' | 'skipped'
export type SyncRunResourceType = 'instance' | 'network' | 'database' | 'security_group' | 'planning' | 'subnet' | 'firewall'
export type SyncRunTrigger = 'cron' | 'manual' | 'test'
// Derived at the response's as_of: interrupted is a run past its expiry or
// failed with 43211.
export type SyncRunState = 'running' | 'interrupted' | 'success' | 'failed' | 'skipped'

export interface SyncRunSummary {
  provider: Provider
  location_type: LocationType
  location: string
  scope_revision: number
  id: number
  cloud_account_id: number
  cloud_account_name?: string
  region: string
  resource_type: SyncRunResourceType
  started_at: string
  finished_at?: string
  status: SyncRunStatus
  state: SyncRunState
  parent_run_id: number | null
  items_seen: number
  items_softdeleted: number
  error?: string
  error_code?: number
  trigger: SyncRunTrigger
  triggered_by_user_id?: number
}

// Sync rounds mirror GET /assets/sync-rounds (sync/runs/dto.go). A round is a
// planning head with its planned units; state and counts are derived at as_of.
export type RoundState = 'legacy' | 'skipped' | 'planning' | 'planning_interrupted' | 'planning_failed' | 'running' | 'complete' | 'partial'
export type RoundUnitState = 'ok' | 'empty' | 'failed' | 'running' | 'interrupted' | 'pending' | 'omitted'
export type RoundCloseReason = 'completed' | 'stopped_identity' | 'stopped_deadline' | 'stopped_canceled' | 'stopped_error' | 'planning_failed' | 'skipped' | 'expired'

export interface SyncRoundPlanning {
  status: SyncRunStatus
  finished_at: string | null
  error_code: number | null
}

export interface SyncRound {
  round_id: number
  cloud_account_id: number
  cloud_account_name: string
  provider: Provider
  scope_revision: number
  current_revision: number
  trigger: SyncRunTrigger
  started_at: string
  finished_at: string | null
  planning: SyncRoundPlanning
  state: RoundState
  close_reason: RoundCloseReason | null
  planned: number
  // Succeeded includes empty units.
  succeeded: number
  empty: number
  failed: number
  running: number
  interrupted: number
  pending: number
  omitted: number
  // succeeded / planned for running, complete and partial rounds, else null.
  coverage: number | null
}

export interface SyncRoundUnit {
  identity: string
  region: string
  zone: string
  state: RoundUnitState
  run_id: number | null
  started_at: string | null
  finished_at: string | null
  items_seen: number | null
  error_code: number | null
}

export interface SyncRoundDetail extends SyncRound {
  as_of: string
  units: SyncRoundUnit[]
  unplanned_runs: SyncRunSummary[]
}

export interface SyncRoundSummary {
  as_of: string
  accounts: number
  missing: number
  legacy: number
  prior_revision: number
  failed: number
  partial: number
  running: number
  complete: number
  progress: { succeeded: number; planned: number }
  newest_complete_at: string | null
  oldest_complete_at: string | null
}

// Sync health mirrors GET /assets/sync-health (sync/runs/dto.go). Error
// codes are numbers or null; error text is never returned.
export type HealthState = 'ok' | 'empty' | 'failed' | 'running' | 'interrupted'
export type HealthResourceType = Exclude<SyncRunResourceType, 'planning'>
export type PlanningState = 'planned' | 'failed' | 'running' | 'interrupted'

export interface HealthAttempt {
  run_id: number
  started_at: string
  finished_at: string | null
  status: Exclude<SyncRunStatus, 'skipped'>
  error_code: number | null
}

export interface HealthSuccess {
  run_id: number
  finished_at: string
  items_seen: number
  items_softdeleted: number
}

export interface HealthItem {
  cloud_account_id: number
  cloud_account_name: string
  provider: Provider
  scope_revision: number
  resource_type: HealthResourceType
  location_type: LocationType
  location: string
  region: string
  state: HealthState
  last_attempt: HealthAttempt
  last_success: HealthSuccess | null
}

export interface PlanningItem {
  cloud_account_id: number
  cloud_account_name: string
  provider: Provider
  scope_revision: number
  run_id: number
  started_at: string
  finished_at: string | null
  status: Exclude<SyncRunStatus, 'skipped'>
  state: PlanningState
  error_code: number | null
}

export interface HealthResponse {
  items: HealthItem[]
  total: number
  planning: PlanningItem[]
}

export interface ListResponse<T> {
  items: T[]
  total: number
}

export interface SecurityGroupSummary extends TagEvidence {
  id: number
  cloud_account_id: number
  cloud_account_name: string
  region: string
  group_id: string
  group_name: string
  name: string
  description: string
  vpc_id: string
  owner_id: string
  inbound_rule_count: number
  outbound_rule_count: number
  last_seen_at: string
  deleted: boolean
}
export interface SecurityGroupRule {
  protocol: string
  from_port?: number
  to_port?: number
  target_type: 'ipv4' | 'ipv6' | 'prefix_list' | 'security_group'
  target: string
  description: string
  owner_id?: string
  vpc_id?: string
  peering_id?: string
}
export interface SecurityGroupDetail extends SecurityGroupSummary {
  tags: Record<string, string>
  inbound_rules: SecurityGroupRule[]
  outbound_rules: SecurityGroupRule[]
}

// Native indexed facts refer to the corresponding direction's common rule array.
export interface AWSRuleFacts {
  rule_index: number
  owner_id?: string
  vpc_id?: string
  peering_id?: string
}
export interface AliyunRuleFacts {
  rule_index: number
  source_group_id?: string
  destination_group_id?: string
  source_prefix_list_id?: string
  destination_prefix_list_id?: string
  rule_id?: string
  nic_type?: string
  source_group_name?: string
  source_group_owner_account?: string
  destination_group_name?: string
  destination_group_owner_account?: string
  source_prefix_list_name?: string
  destination_prefix_list_name?: string
  source_port_range?: string
  port_range_list_id?: string
  port_range_list_name?: string
}
export interface FirewallNativeSummary {
  priority?: number
  disabled?: boolean
  direction?: string
}
export interface FirewallNativeDetails extends FirewallNativeSummary {
  aliyun_inbound_rule_facts?: AliyunRuleFacts[]
  aliyun_outbound_rule_facts?: AliyunRuleFacts[]
  aws_inbound_rule_facts?: AWSRuleFacts[]
  aws_outbound_rule_facts?: AWSRuleFacts[]
  security_group_type?: string
  inner_access_policy?: string
}
export interface FirewallRule {
  direction: string
  protocol: string
  from_port?: number
  to_port?: number
  icmp_type?: number
  icmp_code?: number
  target_type: string
  target: string
  description: string
  action: string
  priority: number | null
  enabled: boolean | null
  source_ranges: string[] | null
  destination_ranges: string[] | null
  source_network_tags: string[] | null
  target_network_tags: string[] | null
  source_service_accounts: string[] | null
  target_service_accounts: string[] | null
}
export interface FirewallSummary extends AssetIdentity {
  id: number
  cloud_account_id: number
  cloud_account_name?: string
  region: string
  name: string
  tags: Record<string, string>
  last_seen_at: string
  deleted: boolean
  network_ref: string
  description: string
  group_id?: string
  group_name?: string
  vpc_id?: string
  owner_id?: string
  inbound_rule_count: number
  outbound_rule_count: number
  native_details: FirewallNativeSummary
}
export interface FirewallDetail extends FirewallSummary {
  inbound_rules: FirewallRule[]
  outbound_rules: FirewallRule[]
  native_details: FirewallNativeDetails
}

// Cross-family search (GET /assets/search). One family per request; vpc and
// subnet both fall under the network scope family.
export type SearchFamily = 'instance' | 'vpc' | 'subnet' | 'firewall' | 'database'
// The resolved meaning echoed by the server; display only, never a request input.
export type SearchMatch = 'text' | 'ip' | 'cidr' | 'asset_key' | 'tag_pair' | 'filters'

export interface SearchRow extends AssetIdentity {
  id: number
  family: SearchFamily
  cloud_account_id: number
  cloud_account_name?: string
  region: string
  name: string
  tags: Record<string, string>
  last_seen_at: string
  deleted: boolean
  // Subnets only: the parent network reference.
  network_ref?: string
}

export interface SearchResponse {
  items: SearchRow[]
  total: number
  match: SearchMatch
}

// Change history mirrors GET /assets/changes and the five asset timelines
// (history/dto.go). Every instant is UTC with six fractional digits.
export type ChangeFamily = 'instance' | 'vpc' | 'subnet' | 'firewall' | 'database'
// account_deleted is rendered but never offered as a filter.
export type ChangeKind = 'first_seen' | 'updated' | 'missing_sweep' | 'reappeared' | 'scope_removed' | 'account_deleted'
export type ChangeEvidence = 'sweep' | 'local_scope'
// account_delete is rendered but never offered as a filter.
export type ChangeSource = 'sync' | 'scope_change' | 'account_delete'
// Projection v1 fields; vpc, subnet and firewall are lifecycle only.
export type ChangeField = 'status' | 'addresses' | 'publicly_accessible' | 'engine_version'
// Timeline route segments, one per change family.
export type TimelineFamily = 'instances' | 'vpcs' | 'subnets' | 'firewalls' | 'databases'

// A stored projection; a null value means the provider did not report it.
export interface ChangeProjection {
  status?: string
  addresses?: string[]
  publicly_accessible?: boolean | null
  engine_version?: string
}

// Sync-only facts: present for sync rows when the caller may read the unit.
export interface ChangeSyncRef {
  trigger: 'cron' | 'manual'
  run_id: number
  round_id: number
}

export interface ChangeItem {
  id: number
  asset_key: AssetKey
  provider: Provider
  family: ChangeFamily
  native_id: string
  // name, asset_deleted and cloud_account_name come from the current rows.
  name: string
  cloud_account_id: number
  cloud_account_name: string
  region: string
  kind: ChangeKind
  evidence: ChangeEvidence
  source: ChangeSource
  changed_fields: string[]
  before: ChangeProjection | null
  after: ChangeProjection | null
  projection_version: number
  observed_at: string
  previous_observed_at: string | null
  asset_deleted_at: string | null
  asset_deleted: boolean
  sync: ChangeSyncRef | null
}

// Configuration and installation facts that reveal no row.
export interface HistoryFacts {
  // YYYY-MM-DD in database server time, rendered as given.
  schema_installed_on: string | null
  recording_enabled: boolean
  // 0 disables retention; the horizon is then null.
  retention_days: number
  retention_horizon: string | null
}

export interface ChangeWindow {
  since: string
  until: string
}

export interface ChangeListResponse {
  as_of: string
  window: ChangeWindow
  items: ChangeItem[]
  older_cursor: string | null
  newer_cursor: string | null
  history: HistoryFacts
}

export interface SyncUnitRef {
  resource_type: string
  location_type: LocationType
  location: string
}

// Coverage of the asset's sync unit; facts are null while the unit is unknown.
export interface UnitCoverage {
  unit: SyncUnitRef
  unit_known: boolean
  baseline_at: string | null
  baseline_run_id: number | null
  gap_open_since: string | null
  previous_gap_ended_at: string | null
}

export interface TimelineAsset {
  asset_key: AssetKey
  name: string
  deleted: boolean
}

export interface TimelineResponse {
  as_of: string
  asset: TimelineAsset
  items: ChangeItem[]
  older_cursor: string | null
  newer_cursor: string | null
  history: HistoryFacts
  earliest_retained_at: string | null
  // Null when the caller may not read the unit's sync history.
  coverage: UnitCoverage | null
}

// The parent VPC is linked only when it is live and readable; every other
// state is the single unavailable status.
export interface SubnetParent {
  asset_key?: AssetKey
  status?: 'unavailable'
}

export type SubnetDetail = SubnetSummary & { parent: SubnetParent }

// The asset overview mirrors GET /assets/overview (overview/dto.go). as_of and
// the recent window are UTC with six fractional digits; sync.summary.as_of
// keeps the runs API form (RFC 3339 in the server's zone), so instants are
// compared by value, never as strings.
export type OfferedKind = Exclude<ChangeKind, 'account_deleted'>
export type TagCapability = 'supported' | 'not_collected' | 'not_applicable'

// Live rows of one family in one provider and region; global rows have
// region "".
export interface OverviewCount {
  family: ChangeFamily
  provider: Provider
  region: string
  live: number
}

// Tag evidence per (family, provider), summed over regions; unknown and
// untagged are present only for supported pairs.
export interface OverviewTagGap {
  family: ChangeFamily
  provider: Provider
  capability: TagCapability
  live: number
  unknown?: number
  untagged?: number
}

export interface OverviewSync {
  whole_account_accounts: number
  summary: SyncRoundSummary | null
}

export interface OverviewRecentChanges {
  window_hours: number
  window: ChangeWindow
  by_kind: Record<OfferedKind, number>
  items: ChangeItem[]
}

export interface AssetsOverview {
  as_of: string
  counts_mode: 'inline' | 'separate'
  accounts: { in_read_scope: number }
  // [] in inline mode; null only in separate mode.
  counts: OverviewCount[] | null
  tag_gaps: OverviewTagGap[] | null
  // null without both assets:sync:read and assets:resource:read.
  sync: OverviewSync | null
  recent_changes: OverviewRecentChanges
  history: HistoryFacts
}

// The related read mirrors GET /assets/{family}/:asset_key/related
// (related/dto.go). target_family is the singular wire value; links map it
// to the plural route segments explicitly.
export type RelatedStatus = 'ok' | 'empty' | 'partial' | 'not_collected' | 'not_applicable' | 'out_of_scope'
export type RelationCapability = 'supported' | 'not_collected' | 'not_applicable'

// A placeholder is exactly {visible: false, ref}: a stored reference whose
// live target the caller cannot read, or that is deleted or absent.
export interface RelatedItem {
  visible: boolean
  ref: string
  asset_key?: AssetKey
  name?: string
  provider?: Provider
  region?: string
  native_status?: string
  last_seen_at?: string
}

export interface RelatedDrillDown {
  related_to: AssetKey
  relation: string
}

export interface RelatedGroup {
  relation: string
  group: string
  name: string
  direction: 'forward' | 'reverse'
  class: 'source_owned' | 'inferred' | 'reverse'
  target_family: AssetFamily
  capability: RelationCapability
  status: RelatedStatus
  // Null when the group runs no statement (out_of_scope, not_applicable,
  // not_collected).
  total: number | null
  unknown_candidates: number | null
  items: RelatedItem[]
  // Set only when a reverse or inferred group has more members than items.
  drill_down: RelatedDrillDown | null
}

export interface RelatedResponse {
  as_of: string
  asset_key: AssetKey
  groups: RelatedGroup[]
}
