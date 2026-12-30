// HTTP 客户端：所有 REST 调用集中在此，返回类型化结果。
import { getBaseURL } from './base'
import type { CardGitSnapshot } from '@/utils/cardGit'
import { tr } from '@/i18n'
import type {
  AppView,
  AppService,
  StartupIssue,
  PortResolution,
  CreateAppBody,
  ExportSnapshot,
  Group,
  ImportCandidate,
  LogsResponse,
  PortEntry,
  ScriptConfirmationResponse,
  ServiceRole,
  StartResponse,
  CreateReleaseBody,
  ReleaseCandidate,
  ReleaseCandidateRequest,
  ReleaseMergeReview,
  ReleaseConfig,
  ReleaseNotesDraft,
  ReleaseNotesDraftRequest,
  ReleasePreflight,
  ReleaseIgnorePolicy,
  ReleaseProfile,
  ReleaseRun,
  ReleaseRunView,
} from '@/types'

function normalizeReleaseCandidate(view: ReleaseCandidate): ReleaseCandidate {
 return {...view,classifications:view.classifications||[],selectedPaths:view.selectedPaths||[],warnings:view.warnings||[],sensitiveFindings:view.sensitiveFindings||[],dependencyFindings:view.dependencyFindings||[],checkResults:view.checkResults||[]}
}

export interface BranchSyncView {
  ahead: number
  behind: number
  localFiles: number
  remoteFiles: string[]
  conflicts: { path: string; line: number; resolution?: string; labels?: string[] }[]
  undone?: boolean
  token?: string
  backup?: string
  applied: boolean
}

export class ApiError extends Error {
  constructor(message: string, public code = '', public preflight?: ReleasePreflight, public status = 0, public confirmation?: ScriptConfirmationResponse, public mergeReview?: ReleaseMergeReview) {
    super(message)
    this.name = 'ApiError'
  }
}

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetch(getBaseURL() + path, {
    headers: init?.method ? { 'Content-Type': 'application/json' } : undefined,
    ...init,
  })
  if (response.ok) return response.json() as Promise<T>
  const body = await response.json().catch(() => null)
  const code = typeof body?.code === 'string' ? body.code : ''
  const confirmation = response.status === 409 && code === 'script_confirmation_required' ? body : undefined
  const message = confirmation ? '启动脚本已变化，请先点击启动确认新配置' : body?.error || `HTTP ${response.status}`
  throw new ApiError(tr(message), code, body?.preflight, response.status, confirmation,
    code === 'release_sync_merge_review' ? body?.mergeReview : undefined)
}

// Only an explicit script-change challenge is a valid alternative to a start result.
async function startReq(path: string, confirmedScriptHash?: string)
  : Promise<{ ok: true; data: StartResponse } | { ok: false; confirmation: ScriptConfirmationResponse }> {
  try {
    const data = await req<StartResponse>(path, {
      method: 'POST', body: confirmedScriptHash ? JSON.stringify({ confirmedScriptHash }) : undefined,
    })
    return { ok: true, data }
  } catch (error) {
    if (error instanceof ApiError && error.confirmation) return { ok: false, confirmation: error.confirmation }
    throw error
  }
}

function checkRelease(id: string, remote: boolean, signal?: AbortSignal) {
  return req<ReleasePreflight>(`/api/apps/${id}/release/preflight?remote=${remote}`, { method: 'POST', signal })
}

// One JSON object per worktree. A chunk boundary can split UTF-8 text or
// contain several checkouts, including the final line without a newline.
async function* gitSummaries(ids: string[], signal: AbortSignal): AsyncGenerator<Record<string, CardGitSnapshot>> {
  const response = await fetch(getBaseURL() + '/api/git-summaries', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ids }), signal,
  })
  // A retained pre-upgrade sidecar exposes only local preflight. Never
  // multiply requests on a timeout, disconnect or a server failure.
  if (response.status === 404 || response.status === 405) {
    for (let i = 0; i < ids.length && !signal.aborted; i += 2) {
      const cards: Record<string, CardGitSnapshot> = {}
      await Promise.all(ids.slice(i, i + 2).map(async id => {
        const pf = await checkRelease(id, false, signal).catch(() => null)
        if (pf) cards[id] = { latestTag: pf.latestTag, currentVersions: pf.currentVersions,
          dirtyCount: pf.changes?.length || 0, remoteUrl: pf.remoteUrl }
      }))
      if (!signal.aborted) yield cards
    }
    return
  }
  if (!response.ok || !response.body) throw new Error('HTTP ' + response.status)
  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  try {
    while (true) {
      const { value, done } = await reader.read()
      buffer += decoder.decode(value, { stream: !done })
      const lines = buffer.split('\n')
      buffer = done ? '' : lines.pop()!
      for (const line of lines) if (line.trim()) yield JSON.parse(line)
      if (done) break
    }
  } finally {
    reader.releaseLock()
  }
}

export const api = {
  gitSummaries,
  restartPlan: async (id: string, signal?: AbortSignal) => {
    try { return await req<import('@/utils/restart').RestartPlan>(`/api/apps/${id}/restart-plan`, { method: 'POST', signal }) }
    catch (error) { if (error instanceof Error && /404|not found/i.test(error.message)) throw new Error(tr('当前后台尚未更新，请退出并用新版启动器打开 RunDock 一次，再使用重启。')); throw error }
  },
  confirmRestart: (id: string, confirmationToken: string) => req<StartResponse & { restarting?: boolean; instanceId?: string }>(`/api/apps/${id}/restart-confirm`, { method: 'POST', body: JSON.stringify({ confirmationToken }) }),
  restartHealth: (signal: AbortSignal) => req<{ instanceId?: string; status?: string; apiVersion?: string }>('/api/health', { signal, cache: 'no-store' }),
  checkRuntime: (id: string) => req<AppView>(`/api/apps/${id}/runtime-check`, { method: 'POST' }),
  discoverStartup: (path: string, signal?: AbortSignal) => req<import('@/types').StartupDiscovery>('/api/import/discover', { method: 'POST', body: JSON.stringify({ path }), signal }),
  // 导入（只读分析）
  import: (scriptPath: string, signal?: AbortSignal) =>
    req<ImportCandidate>('/api/import', {
      method: 'POST',
      body: JSON.stringify({ scriptPath }),
      signal,
    }),

  // Apps
  listApps: (signal?: AbortSignal) => req<AppView[]>('/api/apps', { signal }),
  getApp: (id: string) => req<AppView>(`/api/apps/${id}`),
  startupIssue: (id: string) => req<StartupIssue | null>(`/api/apps/${id}/startup-issue`),
  portResolution: (id: string, signal?: AbortSignal) => req<PortResolution>(`/api/apps/${id}/port-resolution`, { method: 'POST', signal }),
  resolvePorts: (id: string, confirmationToken: string) => req<StartResponse>(`/api/apps/${id}/resolve-ports`, { method: 'POST', body: JSON.stringify({ confirmationToken }) }),
  startTemporaryPort: (id: string, confirmationToken: string) => req<StartResponse>(`/api/apps/${id}/temporary-port-start`, { method: 'POST', body: JSON.stringify({ confirmationToken }) }),
  recoverPorts: (id: string, fingerprint: string) => req<StartResponse>(`/api/apps/${id}/recover-ports`, { method: 'POST', body: JSON.stringify({ fingerprint }) }),
  createApp: (body: CreateAppBody) =>
    req<AppView>('/api/apps', { method: 'POST', body: JSON.stringify(body) }),
  updateApp: (id: string, body: Record<string, unknown>) =>
    req<AppView>(`/api/apps/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  reorderApps: (order: string[]) =>
    req<{ updated: number }>('/api/apps/reorder', { method: 'PATCH', body: JSON.stringify({ order }) }),
  deleteApp: (id: string) => req<{ deleted: boolean }>(`/api/apps/${id}`, { method: 'DELETE' }),

  // 操作
  // 注意：start/restart 走 startReq，可能返回 409（脚本风险变化需确认）。
  start: (id: string, confirmedScriptHash?: string) =>
    startReq(`/api/apps/${id}/start`, confirmedScriptHash),
  stop: (id: string) => req<{ stopped: boolean; app?: AppView }>(`/api/apps/${id}/stop`, { method: 'POST' }),
  restart: (id: string, confirmedScriptHash?: string) =>
    startReq(`/api/apps/${id}/restart`, confirmedScriptHash),
  openURL: (id: string, url?: string) =>
    req<{ opened: string }>(`/api/apps/${id}/open-url`, { method: 'POST', body: JSON.stringify({ url }) }),
  openDir: (id: string) => req<{ opened: string }>(`/api/apps/${id}/open-dir`, { method: 'POST' }),

  // Git 版本发布
  cloudBuildAlerts: () => req<import('@/types').CloudBuildStatus[]>('/api/cloud-builds'),
  acknowledgeCloudBuild: (runId: string, alertKey: string) =>
    req<{ acknowledged: boolean }>('/api/cloud-builds', { method: 'POST', body: JSON.stringify({ runId, alertKey }) }),
  releasePreflight: (id: string, checkRemote = false) => checkRelease(id, checkRemote),
  updateReleaseIgnores: (id: string, group: string, enabled: boolean, revision: string) =>
    req<{policy:ReleaseIgnorePolicy;preflight:ReleasePreflight}>('/api/apps/'+encodeURIComponent(id)+'/release/ignore-policy', {method:'PATCH',body:JSON.stringify({id:group,enabled,revision})}),
  previewReleaseFile: (id: string, path: string, signal?: AbortSignal) =>
    req<import('@/types').ReleaseFilePreview>(`/api/apps/${encodeURIComponent(id)}/release/file-preview?path=${encodeURIComponent(path)}`, { signal }),
  ignoreReleaseFile: (id: string, path: string, contentFingerprint: string) =>
    req<{ignoreFile:string;preflight:ReleasePreflight}>('/api/apps/'+encodeURIComponent(id)+'/release/ignore-file', {method:'POST',body:JSON.stringify({path,contentFingerprint})}),
  ignoreReleaseFiles: (id: string, files: Array<{path:string;contentFingerprint:string}>) =>
    req<{ignoreFiles:string[];preflight:ReleasePreflight}>('/api/apps/'+encodeURIComponent(id)+'/release/ignore-file', {method:'POST',body:JSON.stringify({files})}),
  releaseFindingContext: (id:string,candidateId:string,fingerprint:string,expanded:boolean,signal?:AbortSignal) =>
    req<import('@/types').ReleaseFindingContext>(`/api/apps/${encodeURIComponent(id)}/release/finding-context?${new URLSearchParams({candidateId,fingerprint,expanded:String(expanded)})}`,{signal}),
  listReleasePreparations: (id: string) => req<import('@/components/release/preparation').ReleasePreparation[]>(`/api/apps/${id}/release/preparations`),
  saveReleasePreparation: (id: string, body: import('@/components/release/preparation').ReleasePreparation) => req<import('@/components/release/preparation').ReleasePreparation>(`/api/apps/${id}/release/preparations`, {method:'PUT',body:JSON.stringify(body)}),
  prepareReleaseCandidate: (id: string, body: ReleaseCandidateRequest & {mergeApproval?: string}, signal?:AbortSignal) => req<ReleaseCandidate>(`/api/apps/${id}/release/candidate`, {method:'POST', body:JSON.stringify(body),signal}).then(normalizeReleaseCandidate),
  checkReleaseCandidate: (id: string, candidateId: string) => req<ReleaseCandidate>(`/api/apps/${id}/release/candidate/check`, {method:'POST', body:JSON.stringify({candidateId})}).then(normalizeReleaseCandidate),
  reviewReleaseCandidate: (id: string, candidateId: string, sensitiveExceptions: ReleaseCandidateRequest['sensitiveExceptions'], signal?:AbortSignal) => req<ReleaseCandidate>(`/api/apps/${id}/release/candidate/review`, {method:'POST', body:JSON.stringify({candidateId,sensitiveExceptions}),signal}).then(normalizeReleaseCandidate),
  cancelReleaseCandidate: (id: string, candidateId: string) => req<ReleaseCandidate>(`/api/apps/${id}/release/candidate/cancel`, {method:'POST', body:JSON.stringify({candidateId})}).then(normalizeReleaseCandidate),
  getReleaseCandidate: (id: string, candidateId: string) => req<ReleaseCandidate>(`/api/apps/${id}/release/candidate/${candidateId}`).then(normalizeReleaseCandidate),
  syncBranch: (id: string, body: { branch: string; remote: string; runId?: string; confirm?: string; undo?: string }, signal?: AbortSignal) =>
    req<BranchSyncView>(`/api/apps/${id}/release/branch-sync`, { method: 'POST', body: JSON.stringify(body), signal }),
  unstageReleaseFiles: (id: string, statusFingerprint: string) =>
    req<ReleasePreflight>(`/api/apps/${id}/release/unstage`, { method: 'POST', body: JSON.stringify({ statusFingerprint }) }),
  createReleaseNotesDraft: (id: string, body: ReleaseNotesDraftRequest, signal?: AbortSignal) =>
    req<ReleaseNotesDraft>(`/api/apps/${id}/release/notes-draft`, { method: 'POST', body: JSON.stringify(body), signal }),
  getReleaseProfile: (id: string) => req<ReleaseProfile>(`/api/apps/${id}/release-profile`),
  saveReleaseProfile: async (id: string, body: Omit<ReleaseProfile, 'appId' | 'updatedAt'>) => {
    const saved = await req<ReleaseProfile>(`/api/apps/${id}/release-profile`, { method: 'PATCH', body: JSON.stringify(body) })
    // Older backends accept unknown fields without persisting them. A successful
    // HTTP response is not proof that the per-project synchronization policy saved.
    if (body.syncPolicy && saved.syncPolicy !== body.syncPolicy)
      throw new ApiError(tr('同步配置尚未保存，请重启更新后的后端再试。'), 'sync_policy_not_saved')
    return saved
  },
  getReleaseConfig: (id: string) => req<ReleaseConfig>(`/api/apps/${id}/release-config`),
  getReleaseConfigFile: (id: string) =>
    req<{ path: string; content: string; exists: boolean; revision: string; example: string }>(`/api/apps/${id}/release-config/file`),
  saveReleaseConfigFile: (id: string, content: string, revision: string) =>
    req<ReleaseConfig>(`/api/apps/${id}/release-config/file`, { method: 'PUT', body: JSON.stringify({ content, revision }) }),
  scanReleaseConfig: (id: string) =>
    req<ReleaseConfig>(`/api/apps/${id}/release-config/scan`, { method: 'POST' }),
  saveReleaseConfig: (id: string, body: ReleaseConfig) =>
    req<ReleaseConfig>(`/api/apps/${id}/release-config`, { method: 'PUT', body: JSON.stringify(body) }),
  listReleases: (id: string, limit = 10, signal?: AbortSignal) => req<ReleaseRun[]>(`/api/apps/${id}/releases?limit=${limit}`, { signal }),
  createRelease: (id: string, body: CreateReleaseBody) =>
    req<ReleaseRun>(`/api/apps/${id}/releases`, { method: 'POST', body: JSON.stringify(body) }),
  getReleaseRun: (runId: string, sinceLogId = 0, signal?: AbortSignal) =>
    req<ReleaseRunView>(`/api/releases/${runId}?sinceLogId=${sinceLogId}`, { signal }),
  retryRelease: (runId: string, externalActionsConfirmed = false) =>
    req<ReleaseRun>(`/api/releases/${runId}/retry`, { method: 'POST', body: JSON.stringify({ externalActionsConfirmed }) }),
  cancelRelease: (runId: string) => req<ReleaseRunView>(`/api/releases/${runId}/cancel`, { method: 'POST' }),
  checkReleaseSync: (runId: string) => req<ReleaseRunView>(`/api/releases/${runId}/sync`, { method: 'POST' }),

  // 日志/端口
  logs: (id: string, opts?: { since?: number; before?: number; limit?: number; keyword?: string }) => {
    const p = new URLSearchParams()
    if (opts?.since != null) p.set('since', String(opts.since))
    if (opts?.before != null) p.set('before', String(opts.before))
    if (opts?.limit != null) p.set('limit', String(opts.limit))
    if (opts?.keyword) p.set('keyword', opts.keyword)
    return req<LogsResponse>(`/api/apps/${id}/logs?${p.toString()}`)
  },
  ports: (id: string) => req<PortEntry[]>(`/api/apps/${id}/ports`),

  // 服务角色
  setServiceRole: (appId: string, serviceId: string, role: ServiceRole) =>
    req<Pick<AppService, 'role' | 'roleSource'>>(`/api/apps/${appId}/services/${serviceId}/role`, {
      method: 'PATCH',
      body: JSON.stringify({ role }),
    }),
  reidentifyService: (appId: string, serviceId: string) =>
    req<Pick<AppService, 'role' | 'roleSource'>>(`/api/apps/${appId}/services/${serviceId}/reidentify`, {
      method: 'POST',
    }),

  // 分组
  listGroups: () => req<Group[]>('/api/groups'),
  createGroup: (body: { name: string; color?: string; order?: string[] }) =>
    req<Group>('/api/groups', { method: 'POST', body: JSON.stringify(body) }),
  updateGroup: (id: string, body: Partial<Group>) =>
    req<Group>(`/api/groups/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteGroup: (id: string) => req<{ deleted: boolean }>(`/api/groups/${id}`, { method: 'DELETE' }),

  // 设置
  getSettings: () => req<Record<string, string>>('/api/settings'),
  setSettings: (body: Record<string, string>) =>
    req<{ updated: boolean }>('/api/settings', { method: 'PATCH', body: JSON.stringify(body) }),

  // 导入导出
  exportConfig: () => req<ExportSnapshot>('/api/export'),
  importConfig: (snapshot: Partial<ExportSnapshot>) =>
    req<{ apps: number; groups: number }>('/api/import-config', {
      method: 'POST',
      body: JSON.stringify(snapshot),
    }),
}
