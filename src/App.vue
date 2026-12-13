<script setup lang="ts">
import { tr } from '@/i18n'

import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useConnectionStore } from '@/stores/connection'
import { useAppsStore } from '@/stores/apps'
import { loadQuickLinks } from '@/stores/quickLinks'
import { useGroupsStore } from '@/stores/groups'
import GroupSidebar from '@/components/GroupSidebar.vue'
import GroupHeading from '@/components/GroupHeading.vue'
import UiIcon from '@/components/UiIcon.vue'
import Dashboard from '@/views/Dashboard.vue'
import ConfirmCard from '@/components/ConfirmCard.vue'
import AddProjectWizard from '@/components/AddProjectWizard.vue'
import ProjectDropPreview from '@/components/ProjectDropPreview.vue'
import LogDrawer from '@/components/LogDrawer.vue'
import SettingsModal from '@/components/SettingsModal.vue'
import AppUpdateDialog from '@/components/AppUpdateDialog.vue'
import HelpModal from '@/components/HelpModal.vue'
import CloseDialog from '@/components/CloseDialog.vue'
import QuitConfirm from '@/components/QuitConfirm.vue'
import ReleaseModal from '@/components/ReleaseModal.vue'
import CloudBuildAlerts from '@/components/CloudBuildAlerts.vue'
import { appUpdate, prepareStartupUpdate } from '@/stores/appUpdate'
import { readReleaseSession, rememberReleaseSession } from '@/utils/releaseSession'
import { api } from '@/api/http'
import {
  hideMainWindow,
  isTauri as isTauriShell,
  onFileDragDrop,
  onTauriEvent,
  openExternalURL,
  recoverLegacyLinks,
  quitApp,
  showMainWindow,
} from '@/tauri/window'
import { summarizePreflight, type CardGitSummary } from '@/utils/cardGit'
import type { CloudBuildStatus, ImportCandidate, PendingOp } from '@/types'

const conn = useConnectionStore()
const apps = useAppsStore()
const groups = useGroupsStore()

const selectedGroupId = ref<string | null>(null)
const dropGroupId = ref<string | null>(null)
const movingGroups = ref<Record<string, boolean>>({})
const selectedGroup = computed(() => groups.groups.find(g => g.id === selectedGroupId.value))
const selectedGroupName = computed(() => groups.groups.find(g => g.id === selectedGroupId.value)?.name || tr('未分组'))
async function renameGroup(id: string, name: string) { await groups.update(id, { name }) }
async function removeGroup(id: string) {
  await groups.remove(id)
  for (const app of apps.apps) if (app.groupId === id) app.groupId = ''
  if (selectedGroupId.value === id) selectedGroupId.value = ''
}
const showSettings = ref(false)
const showHelp = ref(false)
const cloudAlerts = ref<CloudBuildStatus[]>([])
const cloudDetailsAppId = ref<string | null>(null)
const cloudDetailsApp = computed(() => apps.apps.find(app => app.id === cloudDetailsAppId.value) || null)
const initialImportPath = ref('')
const logAppId = ref<string | null>(null)
const releaseAppId = ref<string | null>(readReleaseSession()?.appId || null)
const gitSummaries = ref<Record<string, CardGitSummary>>({})
const gitSummaryChecked = new Set<string>()
const gitSummaryQueue: string[] = []
let gitSummaryRunning = 0

async function loadGitSummary(appId: string) {
  try {
    const pf = await api.releasePreflight(appId, false)
    gitSummaries.value = { ...gitSummaries.value, [appId]: summarizePreflight(pf) }
  } catch {
    /* Non-Git projects or unavailable sidecar: silently keep empty summary. */
  }
}

function drainGitSummaryQueue() {
  while (gitSummaryRunning < 2 && gitSummaryQueue.length > 0) {
    const nextId = gitSummaryQueue.shift()!
    gitSummaryRunning++
    void loadGitSummary(nextId).finally(() => {
      gitSummaryRunning--
      drainGitSummaryQueue()
    })
  }
}

function enqueueGitSummary(appId: string, force = false) {
  if (!conn.sidecarReady) return
  if (!force && gitSummaryChecked.has(appId)) return
  gitSummaryChecked.add(appId)
  if (!gitSummaryQueue.includes(appId)) gitSummaryQueue.push(appId)
  drainGitSummaryQueue()
}

watch(
  () => [conn.sidecarReady, apps.apps.map(a => a.id).join(',')],
  () => {
    if (!conn.sidecarReady) return
    for (const app of apps.apps) enqueueGitSummary(app.id)
  },
  { immediate: true },
)

watch(releaseAppId, (appId, prevAppId) => {
  const saved = readReleaseSession()
  rememberReleaseSession(appId ? (saved?.appId === appId ? saved : { appId }) : null)
  if (!appId && prevAppId) enqueueGitSummary(prevAppId, true)
}, { flush: 'sync' })

async function handleOpenExternal(url: string) {
  try {
    await openExternalURL(url)
  } catch (e: any) {
    showToast(e?.message || tr('打开外链失败'), 4000, 'error')
  }
}
const dragOver = ref(false)
const projectContent = ref<HTMLElement | null>(null)
const importPanelOpen = ref(false)
const importWizard = ref<InstanceType<typeof AddProjectWizard> | null>(null)
function openImport(path = '') { initialImportPath.value = path; importPanelOpen.value = true }
function imported(name: string) {
  importPanelOpen.value = false
  void nextTick(() => { if (projectContent.value) projectContent.value.scrollTop = 0 })
  showToast(tr('「{0}」已导入', [name]), 2500, 'success')
}
let unlistenFileDragDrop: (() => void) | null = null

// 启动/重启时脚本风险变化需确认：记下待执行的 op + appId + 最新候选。
// 与导入用的 candidate 互斥（不会同时出现，但语义独立，避免互相覆盖）。
const pending = ref<{ id: string; op: PendingOp; candidate: ImportCandidate } | null>(null)

// 窗口关闭行为：CloseDialog（最小化/退出选择）与 QuitConfirm（托盘退出二次确认）
const showCloseDialog = ref(false)
const showQuitConfirm = ref(false)
const isQuitting = ref(false)
const keepProjectsOnQuit = ref(false)
// 记忆 key（复用 sidecar settings 表）
const CLOSE_BEHAVIOR_KEY = 'closeBehavior'

// 浏览器环境拿不到拖入文件的真实磁盘路径（File.path 仅 Tauri 有）。
// 用这个标志决定走哪条导入路径：Tauri 走拖放，浏览器走路径输入框。
const isTauri = !!(window as any).__TAURI_INTERNALS__ || !!(window as any).__TAURI__

const appsInGroup = computed(() => {
  if (selectedGroupId.value === null) return apps.apps
  return apps.apps.filter((a) => (a.groupId || '') === selectedGroupId.value)
})
const runningCount = computed(() => appsInGroup.value.filter(a => ['running', 'degraded'].includes(a.status)).length)
const releaseApp = computed(() => apps.apps.find((a) => a.id === releaseAppId.value) || null)

function onDrop(paths: string[]) {
  if (!paths.length) return
  if (importPanelOpen.value) { importWizard.value?.receiveDrop(paths); return }
  if (paths.length > 1) showToast(tr('一次添加一个项目，已读取第一个路径。'), 3000, 'info')
  openImport(paths[0])
}
function onContentDrop(e: DragEvent) {
  dragOver.value = false
  if (e.dataTransfer?.types.includes('application/x-projects-start-manager-card')) return
  const file = e.dataTransfer?.files?.[0]
  if (!file) return
  const path = (file as any).path as string | undefined
  if (path) onDrop([path])
  else { openImport(); showToast(tr('浏览器无法获取磁盘路径，请在添加窗口粘贴完整路径。'), 4000, 'info') }
}
function onContentDragOver(e: DragEvent) {
  if (e.dataTransfer?.types.includes('application/x-projects-start-manager-card')) return
  if (!e.dataTransfer?.types.includes('Files')) return
  dragOver.value = true
}
function onContentDragLeave(e: DragEvent) {
  if (e.relatedTarget instanceof Node && projectContent.value?.contains(e.relatedTarget)) return
  const rect = projectContent.value?.getBoundingClientRect()
  if (rect && e.clientX > rect.left && e.clientX < rect.right && e.clientY > rect.top && e.clientY < rect.bottom) return
  dragOver.value = false
}

async function handleReorder(order: string[]) {
  try {
    await apps.reorderCards(order)
  } catch (e: any) {
    showToast(tr("保存卡片顺序失败：") + (e?.message || e), 5000, 'error')
  }
}

async function handleMoveGroup(id: string, groupId: string) {
  const app = apps.apps.find(a => a.id === id)
  if (!app || movingGroups.value[id] || (app.groupId || '') === groupId) return
  if (groupId && !groups.groups.some(g => g.id === groupId)) return
  movingGroups.value[id] = true
  try {
    await apps.moveToGroup(id, groupId)
    const name = groups.groups.find(g => g.id === groupId)?.name || tr('未分组')
    showToast(tr('已将“{0}”移到“{1}”', [app.name, name]), 2500, 'success')
  } catch (e: any) {
    showToast(tr('移动分组失败：') + (e?.message || e), 5000, 'error')
  } finally {
    delete movingGroups.value[id]
  }
}

function openLog(id: string) {
  logAppId.value = id
}

// ===== 窗口关闭 / 托盘退出处理 =====

// 读取关闭行为记忆（sidecar settings 表）。返回 'minimize' 表示记住最小化，其它为每次询问。
async function readCloseBehavior(): Promise<string> {
  try {
    const s = await api.getSettings()
    return s[CLOSE_BEHAVIOR_KEY] || ''
  } catch {
    return ''
  }
}

// 读取全部项目的最新状态，不能使用当前分组的运行数或尚未加载的列表。
async function hasActiveProjects(): Promise<boolean> {
  const controller = new AbortController()
  const timeout = setTimeout(() => controller.abort(), 2000)
  try {
    const latest = await api.listApps(controller.signal)
    return apps.apps.some(app => app.restarting) || latest.some(app =>
      !['stopped', 'failed'].includes(app.status) || app.pid > 0 || app.restarting,
    )
  } catch {
    // 状态无法确认时保留选择，避免把连接失败误当作没有项目。
    return true
  } finally {
    clearTimeout(timeout)
  }
}

// 原生事件和 DOM 兜底可能同时到达，整个判断过程只执行一次。
let checkingExit = false
async function requestExit(source: 'window' | 'quit') {
  if (checkingExit || isQuitting.value || showQuitConfirm.value) return
  checkingExit = true
  try {
    if (source === 'window' && await readCloseBehavior() === 'minimize') {
      await hideMainWindow()
      return
    }
    if (!await hasActiveProjects()) {
      await quitWithNotice(false)
      return
    }
    if (source === 'window') {
      showCloseDialog.value = true
    } else {
      showCloseDialog.value = false
      await showMainWindow()
      await nextTick()
      showQuitConfirm.value = true
    }
  } finally {
    checkingExit = false
  }
}

// 点 X 关闭时（Rust prevent_close + emit "close-requested"）。
async function onCloseRequested() {
  if (!isTauriShell) return
  await requestExit('window')
}

// CloseDialog：选「最小化到托盘」—— 隐藏窗口并记住选择
async function onCloseMinimize() {
  showCloseDialog.value = false
  await hideMainWindow()
  try {
    await api.setSettings({ [CLOSE_BEHAVIOR_KEY]: 'minimize' })
  } catch {
    /* 记忆失败不影响隐藏 */
  }
}

// 没有活动项目时直接退出；否则询问如何处理项目。
async function onCloseQuit() {
  await requestExit('quit')
}

// 托盘右键「退出」菜单（Rust emit "tray-quit-requested"）。
async function onTrayQuitRequested() {
  await requestExit('quit')
}

async function onQuitConfirm(keepProjects: boolean) {
  await quitWithNotice(keepProjects)
}

async function quitWithNotice(keepProjects: boolean) {
  if (isQuitting.value) return
  showCloseDialog.value = false
  showQuitConfirm.value = false
  isQuitting.value = true
  keepProjectsOnQuit.value = keepProjects
  await nextTick()
  await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()))
  try {
    await quitApp(keepProjects)
  } catch (e: any) {
    isQuitting.value = false
    showToast(tr("退出失败：") + (e?.message || e), 5000, 'error')
  }
}

// 置顶通知栏：成功/失败/提示 给明确反馈。
// kind: success(绿) / error(红) / info(蓝) / warn(琥珀)
type ToastKind = 'success' | 'error' | 'info' | 'warn'
interface Toast { id: number; msg: string; kind: ToastKind }
const toasts = ref<Toast[]>([])
let toastSeq = 0
let toastTimer: ReturnType<typeof setTimeout> | undefined
function showToast(msg: string, ms = 4000, kind: ToastKind = 'error') {
  const t: Toast = { id: ++toastSeq, msg, kind }
  toasts.value = [...toasts.value, t]
  // 超时自动移除（按 id 精确移除，避免多个 toast 互相干扰）
  setTimeout(() => dismissToast(t.id), ms)
}
function dismissToast(id: number) {
  toasts.value = toasts.value.filter((t) => t.id !== id)
}
function toastIcon(kind: ToastKind): string {
  return ({ success: '✓', error: '✕', info: 'ℹ', warn: '⚠' } as const)[kind]
}

async function handleStart(id: string) {
  const name = apps.apps.find(a => a.id === id)?.name || id
  try {
    const r = await apps.start(id)
    if (r.confirmation) {
      // 脚本风险变化：记下待执行操作，弹 ConfirmCard
      pending.value = { id, op: 'start', candidate: r.confirmation.candidate }
    } else {
      if (r.configUpdatedToast) showToast(tr("脚本配置已自动更新，正在启动…"), 3000, 'info')
      else showToast(tr("「{0}」已开始启动", [name]), 2500, 'success')
    }
  } catch (e: any) { showToast(tr("启动失败：") + (e?.message || e), 5000, 'error') }
}
async function handleStop(id: string) {
  const name = apps.apps.find(a => a.id === id)?.name || id
  try {
    await apps.stop(id)
    showToast(tr("「{0}」已停止", [name]), 2500, 'success')
  } catch (e: any) { showToast(tr("停止失败：") + (e?.message || e), 5000, 'error') }
}
async function handleRestart(id: string) {
  const name = apps.apps.find(a => a.id === id)?.name || id
  try {
    const r = await apps.restart(id)
    if (r.confirmation) {
      pending.value = { id, op: 'restart', candidate: r.confirmation.candidate }
    } else {
      if (r.configUpdatedToast) showToast(tr("脚本配置已自动更新，正在重启…"), 3000, 'info')
      else showToast(tr("「{0}」正在重启", [name]), 2500, 'success')
    }
  } catch (e: any) { showToast(tr("重启失败：") + (e?.message || e), 5000, 'error') }
}

// ConfirmCard（脚本变更确认）：用户确认 → 携带哈希重试原 start/restart 操作。
// 期间脚本若再次变化，后端会再次返回 409，这里把最新候选换上继续展示。
async function confirmPending() {
  const p = pending.value
  if (!p) return
  const name = apps.apps.find(a => a.id === p.id)?.name || p.id
  try {
    const r = await apps.resumeAfterConfirm(p.id, p.op, p.candidate.scriptHash)
    if (r.confirmation) {
      // 期间脚本又变了：更新候选，继续展示
      pending.value = { ...p, candidate: r.confirmation.candidate }
      return
    }
    pending.value = null
    if (r.configUpdatedToast) showToast(tr("脚本配置已自动更新，正在继续…"), 3000, 'info')
    else showToast(tr("「{0}」已{1}", [name, p.op === 'restart' ? tr("重启") : tr("启动")]), 2500, 'success')
  } catch (e: any) {
    showToast((p.op === 'restart' ? tr("重启") : tr("启动")) + tr("失败：") + (e?.message || e), 5000, 'error')
    pending.value = null
  }
}
function cancelPending() {
  pending.value = null
}

let startupUpdateTimer: ReturnType<typeof setTimeout> | undefined
let recoveryTimer: ReturnType<typeof setTimeout> | undefined
let recoveryPolling = false
async function pollProjectRecovery() {
  if (!recoveryPolling) return
  await apps.refreshRecovering()
  if (recoveryPolling) recoveryTimer = setTimeout(pollProjectRecovery, 1000)
}
async function loadProjects() {
  await apps.load()
  if (apps.error) return
  void loadQuickLinks(apps.apps, isTauriShell ? recoverLegacyLinks : undefined).then(complete => {
    if (!complete) showToast(tr('部分外链数据无法读取，已保留原记录。'))
  }).catch(() => showToast(tr('外链加载失败，请检查后台连接后重试。')))
}
let initialProjectsRequested = false
watch(() => conn.sidecarReady, (ready) => {
  if (!ready || initialProjectsRequested) return
  initialProjectsRequested = true
  void loadProjects()
  void groups.load().catch((error) => {
    showToast(tr('分组加载失败：') + (error?.message || String(error)))
  })
}, { immediate: true })

onMounted(async () => {
  recoveryPolling = true
  void pollProjectRecovery()
  if (isTauriShell && import.meta.env.PROD) {
    startupUpdateTimer = setTimeout(() => { void prepareStartupUpdate() }, 8000)
  }
  conn.startPolling()
  apps.bindWS()
  // 监听 Tauri 壳事件：点 X 关闭、托盘右键退出
  void onTauriEvent('close-requested', onCloseRequested)
  void onTauriEvent('tray-quit-requested', onTrayQuitRequested)
  unlistenFileDragDrop = await onFileDragDrop((event) => {
    if (event.type === 'enter' || event.type === 'over') {
      dragOver.value = true
    } else if (event.type === 'leave') {
      dragOver.value = false
    } else if (event.type === 'drop') {
      dragOver.value = false
      onDrop(event.paths)
    }
  })
  // 托盘退出兜底：Rust 直接向 WebView 注入普通 DOM 事件，避免 Tauri 事件监听未注册时无响应。
  window.addEventListener('launcher-tray-quit-requested', () => {
    void onTrayQuitRequested()
  })
  // 快捷键：? 显示帮助，Esc 关闭
  window.addEventListener('keydown', (e: KeyboardEvent) => {
    // 在输入框/确认卡里不触发，避免误触
    const tag = (e.target as HTMLElement)?.tagName
    const inField = tag === 'INPUT' || tag === 'TEXTAREA'
    if ((e.key === '?' || (e.key === '/' && e.shiftKey)) && !inField) {
      showHelp.value = !showHelp.value
    }
    if (e.key === 'Escape') {
      showHelp.value = false
      dragOver.value = false
    }
  })
})

onUnmounted(() => {
  recoveryPolling = false
  clearTimeout(recoveryTimer)
  clearTimeout(startupUpdateTimer)
  unlistenFileDragDrop?.()
  unlistenFileDragDrop = null
})
</script>

<template>
  <div class="layout">
    <GroupSidebar
      :selected="selectedGroupId"
      :drop-group-id="dropGroupId"
      @select="selectedGroupId = $event"
      @settings="showSettings = true"
    />

    <main class="main">
      <header class="topbar">
        <div class="title">
          <GroupHeading v-if="selectedGroup" :key="selectedGroup.id" :group="selectedGroup" :rename="renameGroup" :remove="removeGroup" />
          <h1 v-else :title="selectedGroupId === null ? tr('全部应用') : selectedGroupName">{{ selectedGroupId === null ? tr('全部应用') : selectedGroupName }}</h1>
          <p class="workspace-summary" aria-live="polite">{{ apps.loading && !apps.apps.length ? tr('正在加载项目…') : tr('{0} 个项目 · {1} 个运行中', [appsInGroup.length, runningCount]) }}</p>
        </div>
        <div class="header-actions">
          <button class="primary import-toggle" @click="openImport()"><UiIcon name="plus" />{{ tr('添加项目') }}</button>
        </div>
      </header>
      <section
        ref="projectContent"
        class="content"
        @dragover.prevent="onContentDragOver"
        @dragleave.prevent="onContentDragLeave"
        @dragend="dragOver = false"
        @drop.prevent="onContentDrop"
      >
        <Dashboard
          :cloud-alerts="cloudAlerts"
          :git-summaries="gitSummaries"
          @cloud-details="cloudDetailsAppId = $event"
          @open-external="handleOpenExternal"
          :groups="groups.groups"
          :moving="movingGroups"
          :group-view="selectedGroupId !== null"
          :native-drop="isTauri"
          @show-import="openImport()"
          @move-group="handleMoveGroup"
          @group-hover="dropGroupId = $event"
          :apps="appsInGroup"
          :loading="apps.loading"
          :ready="conn.sidecarReady"
          :connection-error="conn.error"
          :load-error="apps.apps.length ? '' : apps.error"
          @retry="loadProjects"
          @start="handleStart($event)"
          @stop="handleStop($event)"
          @restart="handleRestart($event)"
          @log="openLog($event)"
          @open-url="(id, url) => apps.openURL(id, url).catch(e => showToast(e?.message || tr('打开网页失败'), 5000, 'error'))"
          @open-dir="apps.openDir($event)"
          @release="releaseAppId = $event"
          @delete="apps.remove($event)"
          @rename="(id, name) => apps.rename(id, name)"
          @set-role="(appId, serviceId, role) => apps.setServiceRole(appId, serviceId, role)"
          @reidentify="(appId, serviceId) => apps.reidentifyService(appId, serviceId)"
          @set-color="(id, color) => apps.setCardColor(id, color)"
          @reorder="handleReorder"
          @import="openImport"
        />
      </section>
    </main>

    <ProjectDropPreview v-if="dragOver && !importPanelOpen && !releaseApp && !showSettings" />
    <AddProjectWizard v-if="importPanelOpen" ref="importWizard" :initial-path="initialImportPath" :native-drag-over="dragOver" :group-id="selectedGroupId || undefined" @close="importPanelOpen = false" @added="imported" />
    <ConfirmCard
      v-if="pending"
      mode="script-change"
      :action="pending.op === 'restart' ? tr('重启') : tr('启动')"
      :candidate="pending.candidate"
      @confirm="confirmPending"
      @cancel="cancelPending"
    />
    <LogDrawer v-if="logAppId" :app-id="logAppId" @close="logAppId = null" />
    <ReleaseModal v-if="releaseApp" :app="releaseApp" @close="releaseAppId = null" />
    <SettingsModal v-if="showSettings" @close="showSettings = false" />
    <AppUpdateDialog v-if="isTauriShell && appUpdate.dialogOpen" />
    <HelpModal v-if="showHelp" @close="showHelp = false" />
    <CloseDialog
      v-if="showCloseDialog"
      @minimize="onCloseMinimize"
      @quit="onCloseQuit"
      @close="showCloseDialog = false"
    />
    <QuitConfirm
      v-if="showQuitConfirm"
      @confirm="onQuitConfirm"
      @cancel="showQuitConfirm = false"
    />
    <div v-if="isQuitting" class="quitting-overlay">
      <div class="quitting-card">
        <div class="spinner"></div>
        <div>
          <div class="quitting-title">{{ keepProjectsOnQuit ? tr("正在退出软件…") : tr("正在关闭服务并退出…") }}</div>
          <div class="quitting-sub">{{ keepProjectsOnQuit ? tr("项目继续在后台运行，下次打开可继续管理。") : tr("请稍等，正在停止由本后台启动的项目服务。") }}</div>
        </div>
      </div>
    </div>
    <!-- 置顶通知栏：成功/失败/提示 集中显示在顶部中央，可堆叠、可手动关闭 -->
    <CloudBuildAlerts :app="cloudDetailsApp" @update="cloudAlerts = $event" @open="cloudDetailsAppId = $event" @close="cloudDetailsAppId = null" />
    <div class="toast-stack">
      <transition-group name="toast">
        <div
          v-for="t in toasts"
          :key="t.id"
          class="toast"
          :class="t.kind"
          @click="dismissToast(t.id)"
        >
          <span class="toast-ico">{{ toastIcon(t.kind) }}</span>
          <span class="toast-msg">{{ t.msg }}</span>
          <button class="toast-x" :title="tr('关闭')" @click.stop="dismissToast(t.id)">✕</button>
        </div>
      </transition-group>
    </div>
  </div>
</template>

<style scoped>
.layout {
  --import-sidebar-width: 208px;
  --workspace-header-top: 28px;
  --workspace-header-bottom: 20px;
  --workspace-title-line: 32px;
  --workspace-subtitle-line: 16px;
  --workspace-heading-gap: 8px;
  --workspace-header-extra: 0px;
  --workspace-header-height: calc(var(--workspace-header-top) + var(--workspace-title-line) + var(--workspace-heading-gap) + var(--workspace-subtitle-line) + var(--workspace-header-bottom) + var(--workspace-header-extra));
  display: flex;
  height: 100vh;
  overflow: hidden;
}
.main {
  flex: 1;
  display: flex;
  flex-direction: column;
  min-width: 0;
}
.topbar { position: relative; z-index: 1; display: flex; flex-shrink: 0; align-items: center; justify-content: space-between; gap: 24px; min-height: var(--workspace-header-height); padding: var(--workspace-header-top) 28px var(--workspace-header-bottom); background: var(--bg); }
.title { min-width: 0; }
.title h1 { margin: 0; font-size: 24px; line-height: var(--workspace-title-line); font-weight: 600; letter-spacing: -.025em; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.workspace-summary { margin: var(--workspace-heading-gap) 0 0; color: var(--text-faint); font-size: 12px; line-height: var(--workspace-subtitle-line); font-variant-numeric: tabular-nums; }
.header-actions { display: flex; align-items: center; gap: 22px; flex-shrink: 0; }
.import-toggle { display: inline-flex; align-items: center; justify-content: center; gap: 7px; min-height: 36px; }
.import-panel { margin: 0 28px 16px; padding: 12px 16px; background: var(--bg-elev); border: 1px solid var(--border); border-radius: 10px; }
.import-panel-heading { display: flex; align-items: center; justify-content: space-between; margin-bottom: 8px; font-size: 13px; }
.actions { display: flex; flex-direction: column; gap: 7px; }
.import-box { display: flex; gap: 8px; align-items: center; min-width: 0; }
.path-input { flex: 1; min-width: 0; width: 0; font-size: 12.5px; }
.path-input.incomplete { border-color: var(--amber); }
.import-description { margin: 10px 0 0; font-size: 12px; color: var(--text-faint); }
@media (max-width: 1100px) {
  .layout { --workspace-header-top: 22px; --workspace-header-bottom: 18px; }
  .topbar { padding-inline: 20px; gap: 16px; }
  .header-actions { gap: 14px; }
  .import-panel { margin-inline: 20px; }
}
@media (max-width: 800px) {
  .layout { --workspace-title-line: 28px; }
  .title h1 { font-size: 21px; }
}
@media (max-width: 600px) {
  .layout { --workspace-header-top: 18px; --workspace-header-bottom: 18px; --workspace-header-extra: 52px; }
  .topbar { flex-wrap: wrap; padding-inline: 14px; }
  .title { flex-basis: 100%; }
  .import-panel { margin-inline: 14px; padding: 10px; }
  .import-box { flex-wrap: wrap; }
  .path-input { flex-basis: 100%; }
}
.path-hint {
  font-size: 11px;
  color: var(--text-faint);
  max-width: 520px;
  text-align: right;
  line-height: 1.5;
}
.path-hint.warn {
  color: var(--amber);
}
.path-hint code {
  background: var(--bg-elev-2);
  padding: 0 4px;
  border-radius: 3px;
}
.content {
  flex: 1;
  min-height: 0;
  overflow: auto;
  /* Keep the scroll viewport below the header, including after its padding scrolls away. */
  padding: 0 28px 28px;
  position: relative;
  transition: background 0.15s;
}
@media (max-width: 1000px) { .layout { --import-sidebar-width: 180px; } }
@media (max-width: 600px) { .layout { --import-sidebar-width: 144px; } }
@media (max-width: 1100px) { .content { padding-inline: 20px; padding-bottom: 24px; } }
@media (max-width: 600px) { .content { padding-inline: 14px; padding-bottom: 20px; } }
.quitting-overlay {
  position: fixed;
  inset: 0;
  z-index: 200;
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(0, 0, 0, 0.62);
}
.quitting-card {
  display: flex;
  align-items: center;
  gap: 14px;
  width: 360px;
  max-width: 88vw;
  padding: 18px;
  border: 1px solid var(--border);
  border-radius: 14px;
  background: var(--bg-elev);
}
.spinner {
  width: 22px;
  height: 22px;
  border: 3px solid rgba(255, 255, 255, 0.18);
  border-top-color: var(--accent);
  border-radius: 50%;
  animation: spin 0.8s linear infinite;
  flex-shrink: 0;
}
.quitting-title {
  font-size: 15px;
  font-weight: 700;
}
.quitting-sub {
  margin-top: 4px;
  font-size: 12.5px;
  color: var(--text-dim);
}
@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}
/* ===== 置顶通知栏：成功/失败/提示 ===== */
.toast-stack {
  position: fixed;
  top: 16px;
  left: 50%;
  transform: translateX(-50%);
  z-index: 400;
  display: flex;
  flex-direction: column;
  gap: 8px;
  align-items: center;
  pointer-events: none;
  width: max-content;
  max-width: min(92vw, 560px);
}
.toast {
  pointer-events: auto;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 14px;
  border-radius: 10px;
  font-size: 13px;
  font-weight: 500;
  color: #fff;
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.35);
  cursor: pointer;
  min-width: 280px;
  border: 1px solid rgba(255, 255, 255, 0.12);
}
.toast .toast-ico {
  flex-shrink: 0;
  width: 20px;
  height: 20px;
  border-radius: 50%;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 12px;
  font-weight: 700;
  background: rgba(255, 255, 255, 0.22);
}
.toast .toast-msg {
  flex: 1;
  line-height: 1.4;
  word-break: break-word;
}
.toast .toast-x {
  flex-shrink: 0;
  background: transparent;
  border: none;
  color: rgba(255, 255, 255, 0.7);
  cursor: pointer;
  font-size: 13px;
  padding: 2px 4px;
  border-radius: 4px;
  line-height: 1;
}
.toast .toast-x:hover {
  color: #fff;
  background: rgba(255, 255, 255, 0.15);
}
.toast.success { background: var(--green, #34d399); }
.toast.error   { background: var(--red, #f87171); }
.toast.info    { background: var(--accent, #4f8cff); }
.toast.warn    { background: var(--amber, #fbbf24); color: #1a1a1a; }
.toast.warn .toast-ico { background: rgba(0, 0, 0, 0.15); }
.toast.warn .toast-x { color: rgba(0, 0, 0, 0.55); }
.toast.warn .toast-x:hover { color: #000; background: rgba(0, 0, 0, 0.1); }

/* 进入/离开动画：从顶部滑入 */
.toast-enter-active,
.toast-leave-active {
  transition: all 0.28s cubic-bezier(0.2, 0.7, 0.3, 1);
}
.toast-enter-from {
  opacity: 0;
  transform: translateY(-16px) scale(0.96);
}
.toast-leave-to {
  opacity: 0;
  transform: translateY(-8px) scale(0.96);
}
.toast-move {
  transition: transform 0.28s cubic-bezier(0.2, 0.7, 0.3, 1);
}
</style>
