export type ImagePublication = {
  schemaVersion: number
  repository: string
  tags: string[]
  digest: string
  version?: string
  sourceRepository: string
  commit: string
  ref: string
  runId: string
  runAttempt: number
  runUrl: string
  publishedAt: string
}

export type RegistryTagsResult = { tags: string[]; complete: boolean; checkedAt: string }

export type Container = {
  id: string
  name: string
  project?: string
  service?: string
  image?: string
  imageId?: string
  localImageId?: string
  registryTags?: RegistryTagsResult
  imageChangeAvailable?: boolean
  state: string
  oneShot?: boolean
  health?: string
  monitorStatus?: string
  monitorSnoozedUntil?: string
  monitorReason?: string
  restartCount?: number
  startedAt?: string
  exitCode?: number
  oomKilled?: boolean
  healthOutput?: string
  currentDigest?: string
  proposedDigest?: string
  updateAvailable?: boolean
  updateStatus?: string
  updateRelation?: 'newer' | 'different'
  updateError?: string
  updateCheckedAt?: string
  updatePublication?: ImagePublication
}
export type Project = { name: string; status: string; updateAvailable?: boolean; updateState?: 'queued' | 'running' | 'refreshing'; containers: Container[] }
export type ProjectUpdateTarget = { service: string; reference: string; digest: string }
export type ImageChangeRequest = { reference: string; runningImageId: string } & (
  { source: 'registry' } | { source: 'local'; localImageId: string }
)
export type Incident = { id: string; project: string; service: string; name: string; status: string; reason: string; since: string; snoozedUntil?: string }
export type ResolutionAction = 'forget' | 'replace' | 'snooze'
export type ResolutionDecision = { incidentId: string; since: string; action: ResolutionAction; replacementId?: string; snoozeSeconds?: 900 | 3600 | 86400; snoozedUntil?: string }
export type MonitorEvent = { id: string; project: string; name: string; kind: string; message: string; time: string }
export type Monitor = { connected: boolean; lastChecked: string | null; error: string | null; incidents: Incident[]; events: MonitorEvent[]; notificationConfigured: boolean }
export type UpdateEvent = { type: 'accepted' | 'progress' | 'complete' | 'error'; message: string; operationId?: string }
export type IconTarget = { kind: 'project' | 'container'; key: string }
export type Icon = IconTarget & { url: string; sourceUrl: string }
export type IconList = { available: boolean; icons: Icon[] }
export type Filter = 'all' | 'attention' | 'updates'
export type Operation = {
  id: string
  project: string
  action: string
  target?: string
  updateTargets?: ProjectUpdateTarget[]
  state: 'queued' | 'running' | 'complete' | 'error'
  phase?: string
  selfUpdate?: boolean
  needsAttention?: boolean
  queuedAt: string
  startedAt?: string
  finishedAt?: string
  queuePosition?: number
  messages: string[]
  error?: string
}
