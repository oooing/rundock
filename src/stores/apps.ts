// Apps store：App 列表 + 启停重启操作 + 接收 WS 实时更新。
import { defineStore } from 'pinia'
import { tr } from '@/i18n'
import { ref } from 'vue'
import { api } from '@/api/http'
import { wsClient } from '@/api/ws'
import { pickNextCardColor } from '@/utils/cardColors'
import { projectRecovery } from '@/stores/appUpdate'
import type {
  AppView,
  CreateAppBody,
  ImportCandidate,
  PendingOp,
  ScriptConfirmationResponse,
  ServiceRole,
} from '@/types'

/**
 * 启动/重启结果。
 * - confirmation：脚本风险变化需确认时返回（后端 409），调用方据此弹 ConfirmCard。
 * - configUpdatedToast：后端自动同步了脚本派生字段，调用方据此提示"脚本配置已自动更新"。
 */
export interface StartResult {
  confirmation?: ScriptConfirmationResponse
  configUpdatedToast?: boolean
}

export const useAppsStore = defineStore('apps', () => {
  const apps = ref<AppView[]>([])
  // The initial empty array is not a loaded, empty project list.
  const loading = ref(true)
  const error = ref('')
  const operationBusy = ref<Record<string, boolean>>({})

  const findApp = (id: string) => apps.value.find(app => app.id === id)
  function claimOperation(id: string) {
    const app = findApp(id)
    if (app && projectRecovery(app)?.pending) throw new Error(tr('项目正在自动恢复，请等待结果后再操作'))
    if (operationBusy.value[id]) throw new Error(tr('已有启停操作进行中，请稍后重试'))
    operationBusy.value[id] = true
    return app
  }

  async function refreshRecovering() {
    // The journal may change without a process event (e.g. readiness timeout).
    // Keep the previous lock on network errors; elapsed time is not a result.
    const pending = apps.value.filter(app => projectRecovery(app)?.pending)
    if (pending.length > 1) await load(true)
    else if (pending.length) await refreshRuntime(pending[0].id).catch(() => {})
  }

  // A reconnect uses a single list request. A card changed while that
  // request was in flight keeps its newer local/HTTP state and list position.
  let listRequest: Promise<void> | undefined
  let listDirty = false
  function load(background = false): Promise<void> {
    if (listRequest) {
      listDirty = true
      return listRequest
    }
    if (!background) {
      loading.value = true
      error.value = ''
    }
    listRequest = (async () => {
      try {
        do {
          listDirty = false
          const before = new Map(apps.value.map(app => [app.id, app]))
          let rows: AppView[]
          try {
            rows = await api.listApps()
          } catch (err) {
            if (listDirty) continue
            throw err
          }
          if (listDirty) continue
          error.value = ''
          const changed = apps.value.length !== before.size || apps.value.some(app => before.get(app.id) !== app)
          const busy = (app: AppView) => operationBusy.value[app.id] || refreshes.has(app.id)
          if (!changed && !apps.value.some(busy)) {
            apps.value = rows
          } else {
            const updated = new Map(rows.map(app => [app.id, app]))
            const current = new Set(apps.value.map(app => app.id))
            // Preserve local deletes, inserts, reorders and in-flight edits.
            const merged = apps.value.flatMap(app => {
              if (app !== before.get(app.id) || busy(app)) return [app]
              const row = updated.get(app.id)
              return row ? [row] : []
            })
            for (const row of rows) {
              if (!before.has(row.id) && !current.has(row.id)) merged.push(row)
            }
            apps.value = merged
          }
        } while (listDirty)
      } catch (e: any) {
        if (!background) error.value = e?.message || String(e)
      } finally {
        loading.value = false
        listRequest = undefined
      }
    })()
    return listRequest
  }

  /** 只读导入：返回候选配置（不创建 App） */
  async function importRaw(scriptPath: string): Promise<ImportCandidate> {
    return api.import(scriptPath)
  }

  async function createFromCandidate(c: ImportCandidate, groupId?: string): Promise<AppView> {
    const body: CreateAppBody = {
      name: c.name,
      // Keep existing saved links intact, but never persist guessed import links.
      accessLinks: [],
      entryScript: c.entryScript,
      cwd: c.cwd,
      adapterType: c.adapterType,
      cmd: c.cmd,
      args: c.args,
      env: c.env,
      tags: [],
      groupId: groupId || null,
      portHints: c.portHints,
      healthUrl: '',
      scriptHash: c.scriptHash,
      cardColor: pickNextCardColor(apps.value.map((a) => a.cardColor)),
      sortOrder: apps.value.reduce((min, a) => Math.min(min, a.sortOrder), 0) - 1,
    }
    const created = await api.createApp(body)
    if (!apps.value.some(app => app.id === created.id)) apps.value.unshift(created)
    return created
  }

  // Only the old process's intermediate stop belongs to restart. Once the
  // request has completed, even an immediate clean exit is a terminal result.
  const restarting = new Set<string>()
  async function launch(id: string, op: PendingOp, confirmedScriptHash?: string): Promise<StartResult> {
    claimOperation(id)
    if (op === 'restart') {
      restarting.add(id)
      patch(id, { restarting: true })
    }
    try {
      const before = findApp(id)
      const result = await api[op](id, confirmedScriptHash)
      restarting.delete(id)
      if (!result.ok) {
        if (op === 'restart') patch(id, { restarting: false })
        return { confirmation: result.confirmation }
      }
      await reconcileOperation(id, before, result.data.app)
      return { configUpdatedToast: !!result.data.configUpdated }
    } catch (e: any) {
      restarting.delete(id)
      if (op === 'restart') patch(id, { restarting: false })
      await refreshRuntime(id).catch(() => {})
      error.value = e?.message || String(e)
      throw e
    } finally {
      delete operationBusy.value[id]
    }
  }

  const start = (id: string, hash?: string) => launch(id, 'start', hash)
  const restart = (id: string, hash?: string) => launch(id, 'restart', hash)

  async function stop(id: string) {
    const prev = claimOperation(id)?.status
    patch(id, { status: 'stopping' })
    try {
      const before = findApp(id)
      const result = await api.stop(id)
      await reconcileOperation(id, before, result.app)
    } catch (e: any) {
      if (prev && findApp(id)?.status === 'stopping') patch(id, { status: prev })
      void refreshRuntime(id).catch(() => {})
      error.value = e?.message || String(e)
      throw e
    } finally {
      delete operationBusy.value[id]
    }
  }

  async function remove(id: string) {
    await api.deleteApp(id)
    apps.value = apps.value.filter((a) => a.id !== id)
  }
  async function rename(id: string, name: string) {
    await api.updateApp(id, { name })
    patch(id, { name })
  }
  async function openURL(id: string, url?: string) {
    await api.openURL(id, url)
  }
  async function openDir(id: string) {
    await api.openDir(id)
  }

  async function checkRuntime(id: string) {
    const before = findApp(id)
    await reconcileOperation(id, before, await api.checkRuntime(id))
  }

  async function update(id: string, body: Record<string, unknown>) {
    const before = findApp(id)
    await reconcileOperation(id, before, await api.updateApp(id, body))
  }

  async function moveToGroup(id: string, groupId: string) {
    const updated = await api.updateApp(id, { groupId })
    // A concurrent start/restart or live status update must not be overwritten.
    patch(id, { groupId: updated.groupId || null })
  }

  /** 设置卡片背景色（文字色由前端实时计算，不持久化）。 */
  async function setCardColor(id: string, cardColor: string) {
    const updated = await api.updateApp(id, { cardColor })
    patch(id, { cardColor: updated.cardColor })
  }

  /**
   * 按当前可见卡片的新顺序重排；分组视图只替换这些卡片在全局列表中占用的位置。
   * 先乐观更新 UI，后端原子落库失败时恢复原顺序。
   */
  async function reorderCards(orderedVisibleIds: string[]) {
    if (orderedVisibleIds.length < 2) return
    const previous = [...apps.value]
    const moving = new Set(orderedVisibleIds)
    const byId = new Map(previous.map((a) => [a.id, a]))
    if (moving.size !== orderedVisibleIds.length || orderedVisibleIds.some((id) => !byId.has(id))) {
      throw new Error(tr('卡片顺序数据无效，请刷新后重试'))
    }

    let visibleIndex = 0
    const reordered = previous.map((a) =>
      moving.has(a.id) ? byId.get(orderedVisibleIds[visibleIndex++])! : a
    )
    const optimistic = reordered.map((a, sortOrder) => ({ ...a, sortOrder }))
    apps.value = optimistic
    try {
      await api.reorderApps(optimistic.map((a) => a.id))
    } catch (e) {
      // Roll back positions only. A newer reorder or a project created,
      // removed or refreshed while saving must not be undone.
      const current = new Map(apps.value.map(a => [a.id, a]))
      if (apps.value.every((a, i) => optimistic[i]?.id === a.id) && current.size === previous.length) {
        apps.value = previous.map(a => ({ ...current.get(a.id)!, sortOrder: a.sortOrder }))
      } else {
        await load(true)
      }
      throw e
    }
  }

  /** 手动设置服务角色（锁定为 manual）。后端会广播 app:services，这里在请求确认后立即本地更新，避免等待 WS 广播造成闪烁。 */
  async function changeRole(appId: string, serviceId: string, role?: ServiceRole) {
    const before = findApp(appId)
    const result = role
      ? await api.setServiceRole(appId, serviceId, role)
      : await api.reidentifyService(appId, serviceId)
    const current = findApp(appId)
    if (!current || current.runId !== before?.runId) return
    if (current.services !== before?.services || !current.services) {
      await refreshRuntime(appId).catch(() => load(true))
      return
    }
    patch(appId, { services: current.services.map(service =>
      service.id === serviceId ? { ...service, role: result.role, roleSource: result.roleSource } : service
    ) })
  }

  const setServiceRole = (id: string, serviceId: string, role: ServiceRole) => changeRole(id, serviceId, role)
  const reidentifyService = (id: string, serviceId: string) => changeRole(id, serviceId)

  function patch(id: string, p: Partial<AppView>) {
    const idx = apps.value.findIndex((a) => a.id === id)
    if (idx >= 0) apps.value[idx] = { ...apps.value[idx], ...p }
  }
  function patchFull(a: AppView) {
    const idx = apps.value.findIndex((x) => x.id === a.id)
    if (idx >= 0) apps.value[idx] = a
  }

  function applyRuntime(app: AppView, current: AppView) {
    const waiting = restarting.has(app.id) || app.status === 'starting'
    patchFull({ ...app, restarting: current.restarting && waiting })
  }

  // The command already succeeded. Use its view unless a concurrent event or
  // edit made that view stale. A missing read must never resubmit the action.
  async function reconcileOperation(id: string, before: AppView | undefined, view?: AppView) {
    if (view?.id === id && before && before === findApp(id)) {
      applyRuntime(view, before)
      return
    }
    const current = findApp(id)
    try {
      await refreshRuntime(id)
    } catch {
      if (current && current === findApp(id)) {
        patch(id, { status: 'unknown', runtimeCheck: { state: 'unknown' }, restarting: false, services: [], lastUrl: '' })
      }
      // Reconcile once more in the background. A disconnected socket also
      // requests a fresh snapshot on hello.
      void refreshRuntime(id).catch(() => {})
    }
  }

  // Serialize per-project refreshes. If an event arrives while HTTP is in flight,
  // discard that snapshot and fetch again; old-run WS payloads never become state.
  const refreshes = new Map<string, { dirty: boolean; promise: Promise<void> }>()
  function refreshRuntime(id: string): Promise<void> {
    const pending = refreshes.get(id)
    if (pending) { pending.dirty = true; return pending.promise }
    const state = { dirty: false, promise: Promise.resolve() }
    refreshes.set(id, state)
    state.promise = (async () => {
      try {
        do {
          state.dirty = false
          const before = findApp(id)
          let updated: AppView
          try {
            updated = await api.getApp(id)
          } catch (err) {
            if (state.dirty) continue
            throw err
          }
          if (state.dirty) continue
          const current = findApp(id)
          if (!current) return
          if (current !== before) {
            state.dirty = true
            continue
          }
          applyRuntime(updated, current)
        } while (state.dirty)
      } finally { refreshes.delete(id) }
    })()
    return state.promise
  }

  // A scan can emit status, URL and services together. Coalesce for a fixed
  // window so a busy stream never defers the refresh indefinitely.
  function bindWS() {
    const queued = new Set<string>()
    let timer: ReturnType<typeof setTimeout> | undefined
    function flush() {
      timer = undefined
      const ids = [...queued]
      queued.clear()
      const batch = ids.length > 4 || ids.some(id => !findApp(id))
      if (batch) void load(true)
      for (const id of ids) {
        // Lists intentionally preserve cards with a command in flight.
        if (!batch || operationBusy.value[id]) void refreshRuntime(id).catch(() => load(true))
      }
    }
    const off = wsClient.on(msg => {
      if (msg.type === 'hello') {
        if (listRequest || !loading.value || apps.value.length) void load(true)
        return
      }
      if (!msg.appId || !['app:status', 'app:url', 'app:services'].includes(msg.type)) return
      const pending = refreshes.get(msg.appId)
      if (pending) {
        pending.dirty = true
        return
      }
      queued.add(msg.appId)
      timer ??= setTimeout(flush, 30)
    })
    return () => {
      off()
      clearTimeout(timer)
      queued.clear()
    }
  }

  return {
    apps, loading, error, operationBusy, checkRuntime, refreshRecovering,
    load, findApp, reconcileOperation, importRaw, createFromCandidate, start, stop, restart, resumeAfterConfirm: launch, remove, rename, openURL, openDir, update, moveToGroup, setCardColor, reorderCards,
    setServiceRole, reidentifyService,
    patch, bindWS,
  }
})
