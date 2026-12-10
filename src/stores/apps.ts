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
  WSMessage,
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

  function assertNotRecovering(id: string) {
    const app = apps.value.find(app => app.id === id)
    if (app && projectRecovery(app)?.pending) throw new Error(tr('项目正在自动恢复，请等待结果后再操作'))
  }

  async function refreshRecovering() {
    // The journal may change without a process event (e.g. readiness timeout).
    // Keep the previous lock on network errors; elapsed time is not a result.
    await Promise.allSettled(apps.value.filter(app => projectRecovery(app)).map(app => refreshRuntime(app.id)))
  }

  // 实时日志缓冲（按 appId），日志抽屉订阅
  const liveLogs = ref<Record<string, import('@/types').LogEntry[]>>({})

  async function load() {
    loading.value = true
    error.value = ''
    try {
      apps.value = await api.listApps()
    } catch (e: any) {
      error.value = e?.message || String(e)
    } finally {
      loading.value = false
    }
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
    apps.value.unshift(created)
    return created
  }

  /**
   * 启动一个 app。可能返回 confirmation（脚本风险变化需确认）。
   * 调用方（App.vue）在 confirmation 时记下 pending op + 候选，由 ConfirmCard 二次确认。
   * confirmedScriptHash：用户确认风险后回带，让后端校验哈希是否仍匹配。
   */
  async function start(id: string, confirmedScriptHash?: string): Promise<StartResult> {
    assertNotRecovering(id)
    if (operationBusy.value[id]) throw new Error(tr('已有启停操作进行中，请稍后重试'))
    operationBusy.value[id] = true
    try {
      const r = await api.start(id, confirmedScriptHash)
      if (!r.ok) {
        // 409：脚本风险变化需确认，不动本地状态
        return { confirmation: r.confirmation }
      }
      await refreshRuntime(id)
      return { configUpdatedToast: !!r.data.configUpdated }
    } catch (e: any) {
      await refreshRuntime(id).catch(() => {})
      error.value = e?.message || String(e)
      throw e
    } finally { delete operationBusy.value[id] }
  }
  async function stop(id: string) {
    assertNotRecovering(id)
    if (operationBusy.value[id]) throw new Error(tr('已有启停操作进行中，请稍后重试'))
    operationBusy.value[id] = true
    const prev = apps.value.find(a => a.id === id)?.status
    patch(id, { status: 'stopping' })
    try {
      await api.stop(id)
      await refreshRuntime(id)
    } catch (e: any) {
      if (prev) patch(id, { status: prev })
      void refreshRuntime(id).catch(() => {})
      error.value = e?.message || String(e)
      throw e
    } finally { delete operationBusy.value[id] }
  }
  /**
   * 重启一个 app。同 start，可能返回 confirmation。
   * confirmedScriptHash：用户确认风险后回带。
   */
  async function restart(id: string, confirmedScriptHash?: string): Promise<StartResult> {
    assertNotRecovering(id)
    if (operationBusy.value[id]) throw new Error(tr('已有启停操作进行中，请稍后重试'))
    operationBusy.value[id] = true
    const prev = apps.value.find(a => a.id === id)?.status
    patch(id, { restarting: true })
    try {
      const r = await api.restart(id, confirmedScriptHash)
      if (!r.ok) {
        // 409：取消 restarting 标志，等用户确认后再发起
        patch(id, { ...(prev ? { status: prev } : {}), restarting: false })
        return { confirmation: r.confirmation }
      }
      await refreshRuntime(id)
      return { configUpdatedToast: !!r.data.configUpdated }
    } catch (e: any) {
      patch(id, { ...(prev ? { status: prev } : {}), restarting: false })
      await refreshRuntime(id).catch(() => {})
      error.value = e?.message || String(e)
      throw e
    } finally { delete operationBusy.value[id] }
  }

  /**
   * 用户在 ConfirmCard 上确认风险后，按记下的 pending op 重试原操作。
   *   - op='start' → apps.start(id, hash)
   *   - op='restart' → apps.restart(id, hash)
   * 返回值与 start/restart 一致（若期间脚本再次变化，会再带 confirmation）。
   */
  async function resumeAfterConfirm(id: string, op: PendingOp, confirmedScriptHash: string): Promise<StartResult> {
    if (op === 'restart') return restart(id, confirmedScriptHash)
    return start(id, confirmedScriptHash)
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
    const updated = await api.checkRuntime(id)
    patchFull(updated)
  }

  async function update(id: string, body: Record<string, unknown>) {
    const updated = await api.updateApp(id, body)
    patchFull(updated)
  }

  async function moveToGroup(id: string, groupId: string) {
    const updated = await api.updateApp(id, { groupId })
    // A concurrent start/restart or live status update must not be overwritten.
    patch(id, { groupId: updated.groupId || null })
  }

  /** 设置卡片背景色（文字色由前端实时计算，不持久化）。 */
  async function setCardColor(id: string, cardColor: string) {
    const updated = await api.updateApp(id, { cardColor })
    patchFull(updated)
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
      apps.value = previous
      throw e
    }
  }

  /** 手动设置服务角色（锁定为 manual）。后端会广播 app:services，这里在请求确认后立即本地更新，避免等待 WS 广播造成闪烁。 */
  async function setServiceRole(appId: string, serviceId: string, role: import('@/types').ServiceRole) {
    await api.setServiceRole(appId, serviceId, role)
    const a = apps.value.find((x) => x.id === appId)
    if (a && a.services) {
      a.services = a.services.map((s) =>
        s.id === serviceId ? { ...s, role, roleSource: 'manual' as const } : s
      )
    }
  }

  /** 强制重新识别某服务角色（重置为 auto）。后端重新探测后广播 app:services，本地不乐观更新。 */
  async function reidentifyService(appId: string, serviceId: string) {
    await api.reidentifyService(appId, serviceId)
  }

  function patch(id: string, p: Partial<AppView>) {
    const idx = apps.value.findIndex((a) => a.id === id)
    if (idx >= 0) apps.value[idx] = { ...apps.value[idx], ...p }
  }
  function patchFull(a: AppView) {
    const idx = apps.value.findIndex((x) => x.id === a.id)
    if (idx >= 0) apps.value[idx] = a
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
          const updated = await api.getApp(id)
          if (state.dirty) continue
          const current = apps.value.find(a => a.id === id)
          if (!current) return
          const restartFinished = ['running', 'degraded', 'failed'].includes(updated.status)
          patchFull({ ...updated, restarting: current.restarting && !restartFinished })
        } while (state.dirty)
      } finally { refreshes.delete(id) }
    })()
    return state.promise
  }

  /** Status/URL/service events invalidate one authoritative runtime snapshot. */
  function handleWS(msg: WSMessage) {
    if (msg.type === 'hello') {
      for (const a of apps.value) void refreshRuntime(a.id).catch(() => {})
      return
    }
    if (!msg.appId) return
    const a = apps.value.find((x) => x.id === msg.appId)
    if (!a && msg.type !== 'app:log') { void load(); return }
    switch (msg.type) {
      case 'app:status':
      case 'app:url':
      case 'app:services':
        if (a) void refreshRuntime(a.id).catch(() => {})
        break
      case 'app:log':
        if (msg.log) {
          const arr = liveLogs.value[msg.appId] || []
          arr.push(msg.log)
          // 限制内存：每 app 最多保留 2000 条
          if (arr.length > 2000) arr.splice(0, arr.length - 2000)
          liveLogs.value = { ...liveLogs.value, [msg.appId]: arr }
        }
        break
      case 'app:event':
        // 事件可顺带作为提示日志
        break
    }
  }

  function clearLiveLogs(appId: string) {
    liveLogs.value = { ...liveLogs.value, [appId]: [] }
  }

  /** 订阅 WS（应在 App 启动时调用一次） */
  function bindWS() {
    wsClient.on(handleWS)
  }

  return {
    apps, loading, error, liveLogs, operationBusy, checkRuntime, refreshRecovering,
    load, importRaw, createFromCandidate, start, stop, restart, resumeAfterConfirm, remove, rename, openURL, openDir, update, moveToGroup, setCardColor, reorderCards,
    setServiceRole, reidentifyService,
    patch, bindWS, clearLiveLogs,
  }
})
