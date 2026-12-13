<script lang="ts">
import { reactive } from 'vue'

const PROJECT_NOTES_STORAGE_KEY = 'rundock.ui.projectNotes'
function readProjectNotes(): Record<string, string> {
  try {
    const raw = JSON.parse(window.localStorage.getItem(PROJECT_NOTES_STORAGE_KEY) || 'null')
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
    const clean: Record<string, string> = {}
    for (const [key, value] of Object.entries(raw)) {
      if (typeof value === 'string' && value.trim()) clean[key] = value.trim()
    }
    return clean
  } catch {
    return {}
  }
}
const projectNotes = reactive<Record<string, string>>(readProjectNotes())
function saveProjectNote(appId: string, note: string) {
  const trimmed = note.trim()
  if (trimmed) projectNotes[appId] = trimmed
  else delete projectNotes[appId]
  try {
    window.localStorage.setItem(PROJECT_NOTES_STORAGE_KEY, JSON.stringify(projectNotes))
  } catch {
    /* Storage unavailable: keep session-only note without blocking UI. */
  }
}
</script>

<script setup lang="ts">
import { tr } from '@/i18n'

import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { AppView, CloudBuildStatus, Group, ServiceRole } from '@/types'
import type { CardGitSummary } from '@/utils/cardGit'
import { useAppsStore } from '@/stores/apps'
import { normalizeExternalUrl, quickLinksFor, saveQuickLinks } from '@/stores/quickLinks'
import UiIcon from '@/components/UiIcon.vue'
import { CARD_COLOR_PALETTE, getCardVisualStyle, normalizeHexColor } from '@/utils/cardColors'
import { runningEffect, startingEffect } from '@/stores/motion'
import { cardDesign, cardHandlePosition } from '@/stores/cardAppearance'
import { cardServices, cardServiceDetails, browserEntry, browserEntryLabel } from '@/utils/cardServices'
import { useAppStartup } from '@/composables/useAppStartup'
import AppStartupNotice from './AppStartupNotice.vue'
import PortResolutionDialog from './PortResolutionDialog.vue'
import RestartDialog from './RestartDialog.vue'
import ProjectLogo from './ProjectLogo.vue'
import { getBaseURL } from '@/api/base'

const props = defineProps<{ app: AppView; groups: Group[]; moving?: boolean; cloudAlerts?: CloudBuildStatus[]; gitSummary?: CardGitSummary }>()
const emit = defineEmits<{
  (e: 'start' | 'stop' | 'restart' | 'log' | 'open-dir' | 'release' | 'delete', id: string): void
  (e: 'open-url', id: string, url?: string): void
  (e: 'open-external', url: string): void
  (e: 'rename', id: string, name: string): void
  (e: 'set-role', appId: string, serviceId: string, role: ServiceRole): void
  (e: 'reidentify', appId: string, serviceId: string): void
  (e: 'set-color', id: string, color: string): void
  (e: 'drag-start', event: PointerEvent, id: string): void
  (e: 'reorder-key', id: string, direction: number): void
  (e: 'move-group', id: string, groupId: string): void
  (e: 'cloud-details', id: string): void
}>()

const a = computed(() => props.app)
const logoURL = computed(() => a.value.iconUrl ? `${getBaseURL()}${a.value.iconUrl}` : undefined)
const handleOnTitle = computed(() => cardHandlePosition.value === 'top-left')
const appsStore = useAppsStore()
const { recovery, recoveryLocked, runtimeLocked, startupIssue, checkingIssue, resolvingPorts, operationBusy, portIssue, statusLabel, statusState } = useAppStartup(a)
const portDialog = ref<InstanceType<typeof PortResolutionDialog> | null>(null)
const restartDialog = ref<InstanceType<typeof RestartDialog> | null>(null)
const canInspectConflict = computed(() => ['conflict', 'reserved'].includes(a.value.runtimeCheck?.state || '') || (!runtimeLocked.value && a.value.status === 'failed' && portIssue.value))
const buildFailures = computed(() => (props.cloudAlerts || []).filter(alert => alert.state === 'failed'))
const buildBadge = computed(() => buildFailures.value.length ? tr('构建失败') : tr('构建待确认'))

function chooseGroup(event: Event) {
  const select = event.target as HTMLSelectElement
  const groupId = select.value
  select.value = a.value.groupId || ''
  emit('move-group', a.value.id, groupId)
}

// 服务角色 → 图标/颜色/标签
const ROLE_META = computed<Record<ServiceRole, { icon: string; label: string }>>(() => ({
  frontend: { icon: 'globe', label: tr("前端") },
  backend: { icon: 'server', label: tr("后端") },
  database: { icon: 'database', label: tr("数据库") },
  unknown: { icon: 'help', label: tr("未识别") },
}))
const ROLE_OPTIONS: ServiceRole[] = ['frontend', 'backend', 'database', 'unknown']

// 当前展开切换菜单的 service id（null = 无）
const roleMenuOpen = ref<string | null>(null)
const roleMenuStyle = ref<Record<string, string>>({})
const cardElement = ref<HTMLElement | null>(null)
const manageDetails = ref<HTMLDetailsElement | null>(null)
const manageSummary = ref<HTMLElement | null>(null)
type CopyTarget = 'startup' | 'directory'
type CopyState = 'idle' | 'copying' | 'copied' | 'failed'
const pathCopyState = ref<Record<CopyTarget, CopyState>>({ startup: 'idle', directory: 'idle' })
const manualPath = ref<HTMLTextAreaElement | null>(null)
const manualDirectoryPath = ref<HTMLTextAreaElement | null>(null)
const pathCopyRevision = { startup: 0, directory: 0 }
const projectDirectory = computed(() => {
  if (a.value.cwd) return a.value.cwd
  // Match open-dir's fallback to the startup script's parent directory.
  const script = a.value.entryScript || ''
  const separator = Math.max(script.lastIndexOf('/'), script.lastIndexOf('\\'))
  if (separator < 0) return ''
  if (separator === 0 || (separator === 2 && script[1] === ':')) return script.slice(0, separator + 1)
  return script.slice(0, separator)
})

function resetPathCopy() {
  for (const target of ['startup', 'directory'] as const) {
    pathCopyRevision[target]++
    pathCopyState.value[target] = 'idle'
  }
}
watch(() => [a.value.entryScript, a.value.cwd], resetPathCopy)
onBeforeUnmount(resetPathCopy)

async function copyPath(target: CopyTarget) {
  const path = target === 'directory' ? projectDirectory.value : a.value.entryScript
  if (!path || pathCopyState.value[target] === 'copying') return
  const revision = ++pathCopyRevision[target]
  pathCopyState.value[target] = 'copying'
  try {
    await navigator.clipboard.writeText(path)
    if (revision === pathCopyRevision[target]) pathCopyState.value[target] = 'copied'
  } catch {
    if (revision !== pathCopyRevision[target]) return
    pathCopyState.value[target] = 'failed'
    await nextTick()
    if (revision === pathCopyRevision[target]) {
      const field = target === 'directory' ? manualDirectoryPath.value : manualPath.value
      field?.focus()
      field?.select()
    }
  }
}

const nameInput = ref<HTMLInputElement | null>(null)
const nameButton = ref<HTMLButtonElement | null>(null)
let roleTrigger: HTMLButtonElement | null = null
// role 可能为 undefined（老数据/未填充），默认回退到 unknown，避免 ROLE_META[undefined] 崩溃。
function roleMeta(role?: ServiceRole) {
  return ROLE_META.value[role ?? 'unknown']
}
async function toggleRoleMenu(svcId: string, event: MouseEvent) {
  const opening = roleMenuOpen.value !== svcId
  closeMenus()
  if (!opening) return
  roleTrigger = event.currentTarget as HTMLButtonElement
  const anchor = roleTrigger.getBoundingClientRect()
  roleMenuStyle.value = { left: `${anchor.left}px`, top: `${anchor.bottom + 5}px` }
  roleMenuOpen.value = svcId
  await nextTick()
  const menu = cardElement.value?.querySelector<HTMLElement>('.role-menu')
  if (menu) {
    const bounds = menu.getBoundingClientRect()
    roleMenuStyle.value = {
      left: `${Math.max(8, Math.min(anchor.left, document.documentElement.clientWidth - bounds.width - 8))}px`,
      top: `${Math.max(8, anchor.bottom + 5 + bounds.height <= window.innerHeight - 8 ? anchor.bottom + 5 : anchor.top - bounds.height - 5)}px`,
    }
    menu.querySelector<HTMLButtonElement>('button')?.focus({ preventScroll: true })
  }
}
function pickRole(svcId: string, role: ServiceRole) {
  closeMenus(true)
  emit('set-role', a.value.id, svcId, role)
}
function reidentify(svcId: string) {
  closeMenus(true)
  emit('reidentify', a.value.id, svcId)
}

function closeMenus(restoreFocus = false) {
  const wasRoleOpen = !!roleMenuOpen.value
  const wasManageOpen = !!manageDetails.value?.open
  roleMenuOpen.value = null
  colorMenuOpen.value = false
  linksMenuOpen.value = false
  if (manageDetails.value) manageDetails.value.open = false
  if (restoreFocus) {
    if (wasRoleOpen) roleTrigger?.focus()
    else if (wasManageOpen) manageSummary.value?.focus()
  }
}
function onEscape(event: KeyboardEvent) {
  if (event.key !== 'Escape' || (!roleMenuOpen.value && !manageDetails.value?.open)) return
  event.preventDefault()
  event.stopPropagation()
  closeMenus(true)
}
function onOutsidePointer(event: PointerEvent) {
  const target = event.target as Node
  if (roleMenuOpen.value && !cardElement.value?.querySelector('.role-menu')?.contains(target) && !roleTrigger?.contains(target)) closeMenus()
  if (manageDetails.value?.open && !manageDetails.value.contains(target)) closeMenus()
}
function onMenuFocusOut(event: FocusEvent) {
  const container = event.currentTarget as HTMLElement
  if (!event.relatedTarget || container.contains(event.relatedTarget as Node)) return
  closeMenus()
}
function onManageToggle() {
  if (manageDetails.value?.open) roleMenuOpen.value = null
  else {
    colorMenuOpen.value = false
    linksMenuOpen.value = false
    resetPathCopy()
  }
}
function onPageScroll(event: Event) {
  if (roleMenuOpen.value && !cardElement.value?.querySelector('.role-menu')?.contains(event.target as Node)) closeMenus()
}
function onResize() { closeMenus() }
onMounted(() => {
  document.addEventListener('pointerdown', onOutsidePointer)
  document.addEventListener('scroll', onPageScroll, true)
  window.addEventListener('resize', onResize)
})
onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onOutsidePointer)
  document.removeEventListener('scroll', onPageScroll, true)
  window.removeEventListener('resize', onResize)
})

// 服务列表变化时，若当前打开菜单的 service 已不存在，则关闭菜单并清除幻影遮罩。
watch(
  () => a.value.services?.map((s) => s.id),
  (ids) => {
    if (roleMenuOpen.value && ids && !ids.includes(roleMenuOpen.value)) {
      roleMenuOpen.value = null
    }
  }
)

// 重命名
const editingName = ref(false)
const nameDraft = ref('')
async function startRename() {
  closeMenus()
  nameDraft.value = a.value.name
  editingName.value = true
  await nextTick()
  nameInput.value?.focus()
  nameInput.value?.select()
}
async function commitRename(restoreFocus = false) {
  if (!editingName.value) return
  const n = nameDraft.value.trim()
  if (n && n !== a.value.name) {
    emit('rename', a.value.id, n)
  }
  editingName.value = false
  if (restoreFocus) { await nextTick(); nameButton.value?.focus() }
}
async function cancelRename() {
  nameDraft.value = a.value.name
  editingName.value = false
  await nextTick()
  nameButton.value?.focus()
}

// 一句话用途 / 工作便签（设备本地轻量持久化）
const editingNote = ref(false)
const noteDraft = ref('')
const noteInput = ref<HTMLInputElement | null>(null)
const noteButton = ref<HTMLButtonElement | null>(null)
const currentNote = computed(() => projectNotes[a.value.id] || '')
async function startNoteEdit() {
  closeMenus()
  noteDraft.value = currentNote.value
  editingNote.value = true
  await nextTick()
  noteInput.value?.focus()
  noteInput.value?.select()
}
async function commitNote(restoreFocus = false) {
  if (!editingNote.value) return
  saveProjectNote(a.value.id, noteDraft.value)
  editingNote.value = false
  if (restoreFocus) { await nextTick(); noteButton.value?.focus() }
}
async function cancelNote() {
  noteDraft.value = currentNote.value
  editingNote.value = false
  await nextTick()
  noteButton.value?.focus()
}

const isActive = computed(
  () => ['starting', 'running', 'degraded', 'stopping'].includes(a.value.status)
)

// 服务健康状态文本
function healthText(h: string): string {
  const m: Record<string, string> = {
    healthy: tr("健康"),
    unhealthy: tr("不健康"),
    unknown: tr("检测中"),
  }
  return m[h] || h
}

const sortedServices = computed(() => cardServices(a.value))
const serviceDetails = computed(() => cardServiceDetails(a.value))
// Only current services with page evidence can supply the open-page action.
// Saved shortcuts and lastUrl alone are not proof of a live project page.
const primaryBrowserURL = computed(() => {
  if (!['starting', 'running', 'degraded'].includes(a.value.status)) return ''
  const entries = sortedServices.value.filter(svc => svc.statusScope !== 'auxiliary').map(browserEntry).filter(Boolean)
  return entries.find(url => url === a.value.lastUrl) || entries[0] || ''
})
const serviceState = (svc: ReturnType<typeof cardServices>[number]) => a.value.runtimeCheck?.state === 'running' && svc.source === 'current' ? tr('正在监听') : svc.source === 'current'
  ? healthText(svc.health) : svc.source === 'history' ? tr('上次发现') : tr('配置端口')

// 空态判定：未运行、无活跃服务与错误/监测提示时，启用精致空态构图。
const hasMetaContent = computed(() =>
  sortedServices.value.length > 0
  || !!a.value.temporaryPort
  || !!recovery.value
  || runtimeLocked.value
  || !!startupIssue.value
  || checkingIssue.value
  || (a.value.status === 'failed')
)
const isIdleEmpty = computed(() => statusState.value === 'stopped' && !hasMetaContent.value)
const isStageIdle = computed(() => cardDesign.value === 'icon' && isIdleEmpty.value)

// ===== Git 摘要与直达外链胶囊 =====
const gitVersion = computed(() => props.gitSummary?.version || '')
const gitDirtyCount = computed(() => props.gitSummary?.dirtyCount || 0)

interface DisplayQuickLink {
  id: string
  name: string
  url: string
  icon: 'github' | 'globe'
  auto: boolean
}

const customQuickLinks = computed(() => quickLinksFor(a.value))
const displayQuickLinks = computed<DisplayQuickLink[]>(() => {
  const items: DisplayQuickLink[] = []
  const seen = new Set<string>()
  const repoUrl = props.gitSummary?.repoUrl || ''
  if (repoUrl) {
    const key = repoUrl.replace(/\/+$/, '').toLowerCase()
    seen.add(key)
    items.push({
      id: 'auto-repo',
      name: tr(props.gitSummary?.repoLabel || '代码仓库'),
      url: repoUrl,
      icon: /github\.com/i.test(repoUrl) ? 'github' : 'globe',
      auto: true,
    })
  }
  for (const item of customQuickLinks.value) {
    const key = item.url.replace(/\/+$/, '').toLowerCase()
    if (seen.has(key)) continue
    seen.add(key)
    items.push({
      id: item.id,
      name: item.name,
      url: item.url,
      icon: /github\.com/i.test(item.url) ? 'github' : 'globe',
      auto: false,
    })
  }
  return items
})

const linksMenuOpen = ref(false)
const addingInlineLink = ref(false)
const linkNameDraft = ref('')
const linkUrlDraft = ref('')
const linkError = ref('')
const savingLink = ref(false)
const linkNameInput = ref<HTMLInputElement | null>(null)

function toggleLinksMenu() {
  linksMenuOpen.value = !linksMenuOpen.value
  linkError.value = ''
}
async function openInlineLinkAdd() {
  closeMenus()
  addingInlineLink.value = true
  linkNameDraft.value = ''
  linkUrlDraft.value = ''
  linkError.value = ''
  await nextTick()
  linkNameInput.value?.focus()
}
function closeInlineLinkAdd() {
  addingInlineLink.value = false
  linkError.value = ''
}
async function submitQuickLink() {
  if (savingLink.value) return
  const normalizedUrl = normalizeExternalUrl(linkUrlDraft.value)
  if (!normalizedUrl) {
    linkError.value = tr('请输入有效的 http/https 网址')
    return
  }
  let name = linkNameDraft.value.trim()
  if (!name) {
    try { name = new URL(normalizedUrl).hostname.replace(/^www\./, '') } catch { name = normalizedUrl }
  }
  savingLink.value = true
  try {
    const id = `ql-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`
    await saveQuickLinks(a.value, current => [...current, { id, name, url: normalizedUrl }])
    linkNameDraft.value = ''
    linkUrlDraft.value = ''
    closeInlineLinkAdd()
  } catch {
    linkError.value = tr('外链未保存，请重试。')
  } finally {
    savingLink.value = false
  }
}
async function deleteQuickLinkItem(linkId: string) {
  if (savingLink.value) return
  savingLink.value = true
  linkError.value = ''
  try {
    await saveQuickLinks(a.value, current => current.filter(link => link.id !== linkId))
  } catch {
    linkError.value = tr('外链未删除，请重试。')
  } finally {
    savingLink.value = false
  }
}
function openQuickLink(url: string) {
  emit('open-external', url)
}

// 打开某个服务的 URL（通过 open-url 事件，后端会用系统浏览器打开）
function openServiceUrl(url: string) {
  emit('open-url', a.value.id, url)
}

// ===== 卡片背景色 =====
// 只持久化背景色；文字色按背景亮度自动计算（深底浅字 / 浅底深字）。
const colorMenuOpen = ref(false)
function toggleColorMenu() {
  colorMenuOpen.value = !colorMenuOpen.value
}
function chooseColor(color: string) {
  closeMenus(true)
  emit('set-color', a.value.id, color)
}
function clearColor() {
  closeMenus(true)
  emit('set-color', a.value.id, '')
}
const cardStyle = computed(() => getCardVisualStyle(a.value.cardColor, a.value.status === 'stopped'))

</script>

<template>
  <article
    ref="cardElement"
    class="card card-motion"
    :class="['s-' + statusState, 'design-' + cardDesign, 'handle-' + cardHandlePosition, { 'is-idle-empty': isIdleEmpty, 'is-stage-idle': isStageIdle }]"
    :data-motion="statusState === 'running' ? runningEffect : 'none'"
    :style="cardStyle"
    :aria-busy="['starting', 'stopping', 'checking'].includes(statusState) || undefined"
    @keydown="onEscape"
  >
    <div class="card-backdrop" aria-hidden="true">
      <span class="backdrop-ambient"></span>
      <span v-if="cardDesign === 'watermark'" class="backdrop-dots"></span>
      <div v-if="cardDesign === 'watermark'" class="project-decoration"><ProjectLogo :src="logoURL" variant="watermark" /></div>
    </div>
    <span v-if="(a.status === 'starting' || a.restarting) && startingEffect !== 'none'" class="startup-wake" aria-hidden="true"></span>

    <header class="head">
      <span v-if="isStageIdle && gitVersion && !handleOnTitle" class="stage-version mono">{{ gitVersion }}</span>
      <div class="name-row">
        <button type="button" class="ghost icon drag-handle" :title="tr('拖动排序或移到分组；Alt + 左右方向键调整顺序')" :aria-label="tr('拖动项目')" :disabled="moving" @pointerdown.stop.prevent="emit('drag-start', $event, a.id)" @keydown.alt.left.stop.prevent="emit('reorder-key', a.id, -1)" @keydown.alt.right.stop.prevent="emit('reorder-key', a.id, 1)">
          <svg :width="handleOnTitle ? 4 : 16" :height="handleOnTitle ? 16 : 4" :viewBox="handleOnTitle ? '0 0 4 16' : '0 0 16 4'" fill="currentColor" aria-hidden="true"><circle v-for="n in 3" :key="n" :cx="handleOnTitle ? 2 : 3 + (n - 1) * 5" :cy="handleOnTitle ? 3 + (n - 1) * 5 : 2" r="1.2" /></svg>
        </button>
        <ProjectLogo :src="logoURL" :variant="isStageIdle ? 'stage' : 'icon'" />
        <div class="title-block">
          <div v-if="!editingName" class="name-and-links">
            <h3><button ref="nameButton" type="button" class="name-trigger" :title="tr('单击修改名称')" @click="startRename">{{ a.name }}</button></h3>
            <div v-if="!isIdleEmpty && customQuickLinks.length" class="active-links" role="group" :aria-label="tr('直达外链')">
              <button
                v-for="link in customQuickLinks"
                :key="link.id"
                type="button"
                class="active-link"
                :aria-label="tr('打开外链「{0}」', [link.name])"
                @click.stop="openQuickLink(link.url)"
              >
                <UiIcon name="globe" :size="15" />
                <span class="active-link-label" aria-hidden="true">{{ link.name }}</span>
              </button>
            </div>
          </div>
          <input v-else ref="nameInput" v-model="nameDraft" class="name-edit" :aria-label="tr('项目名称')" @keydown.enter.prevent="commitRename(true)" @keydown.esc.stop.prevent="cancelRename" @blur="commitRename()" />
          <div v-if="cardDesign === 'watermark' && (gitVersion || gitDirtyCount > 0)" class="git-subline mono">
            <span v-if="gitVersion">{{ gitVersion }}</span>
            <span v-if="gitVersion && gitDirtyCount > 0" class="git-sep" aria-hidden="true">·</span>
            <button v-if="gitDirtyCount > 0" type="button" class="git-dirty-trigger" :title="tr('有 {0} 处本地改动，点击发布', [gitDirtyCount])" @click.stop="emit('release', a.id)">{{ tr('{0} 处改动', [gitDirtyCount]) }}</button>
          </div>
        </div>
        <button v-if="cloudAlerts?.length" class="build-alert-badge" :class="{ failed: buildFailures.length }" :aria-label="tr('查看 {0} 的构建提醒（{1}）', [a.name, cloudAlerts.length])" :title="tr('点击查看失败版本和构建详情')" aria-haspopup="dialog" @click.stop="emit('cloud-details', a.id)"><UiIcon name="alert-circle" :size="13" /><span>{{ buildBadge }}</span><span v-if="cloudAlerts.length > 1" class="build-alert-count">{{ cloudAlerts.length }}</span></button>
      </div>
      <span class="project-status" :class="statusState" role="status">
        <span class="status-symbol" aria-hidden="true">
          <UiIcon v-if="statusState === 'failed'" name="close" :size="14" />
          <UiIcon v-else-if="statusState === 'degraded'" name="alert-circle" :size="14" />
          <UiIcon v-else-if="statusState === 'unknown'" name="help" :size="14" />
          <span v-else class="status-dot" :class="{ still: startingEffect === 'none' }"></span>
        </span>
        <span class="status-text">{{ statusLabel }}</span>
      </span>
    </header>

    <div v-if="isIdleEmpty" class="idle-center" :class="{ centered: isStageIdle }">
      <div v-if="isStageIdle || currentNote || editingNote" class="idle-note" :class="{ 'has-note': !!currentNote, centered: isStageIdle }">
        <input
          v-if="editingNote"
          ref="noteInput"
          v-model="noteDraft"
          class="note-input"
          maxlength="60"
          :placeholder="tr('记一句项目用途或待办，回车保存')"
          :aria-label="tr('项目用途便签')"
          @keydown.enter.prevent="commitNote(true)"
          @keydown.esc.stop.prevent="cancelNote"
          @blur="commitNote()"
        />
        <button
          v-else
          ref="noteButton"
          type="button"
          class="note-trigger"
          :class="{ empty: !currentNote }"
          :title="tr('单击编辑项目用途或便签')"
          @click="startNoteEdit"
        >
          <span>{{ currentNote || tr('添加一句话用途…') }}</span>
        </button>
      </div>

      <div v-if="addingInlineLink" class="inline-link-form" @keydown.esc.stop.prevent="closeInlineLinkAdd">
        <div class="inline-link-fields">
          <input ref="linkNameInput" v-model="linkNameDraft" class="link-input" maxlength="20" :placeholder="tr('名称（如 线上正式站）')" @keydown.enter.prevent="submitQuickLink" />
          <input v-model="linkUrlDraft" class="link-input mono" :placeholder="tr('网址（如 https://...）')" @keydown.enter.prevent="submitQuickLink" />
        </div>
        <div class="inline-link-actions">
          <span v-if="linkError" class="link-error" role="alert">{{ linkError }}</span>
          <button type="button" class="link-submit" :disabled="savingLink" @click="submitQuickLink">{{ tr('添加') }}</button>
          <button type="button" class="link-cancel" :aria-label="tr('关闭')" @click="closeInlineLinkAdd"><UiIcon name="close" :size="12" /></button>
        </div>
      </div>

      <div v-else class="quick-links-bar" :class="{ empty: !displayQuickLinks.length, centered: isStageIdle }">
        <button
          v-for="link in displayQuickLinks"
          :key="link.id"
          type="button"
          class="quick-link-pill"
          :title="link.url"
          @click.stop="openQuickLink(link.url)"
        >
          <UiIcon :name="link.icon" :size="12" />
          <span class="pill-label">{{ link.name }}</span>
          <UiIcon name="external-link" :size="11" class="pill-ext" />
        </button>
        <button
          type="button"
          class="quick-link-add"
          :class="{ compact: displayQuickLinks.length > 0 }"
          :title="tr('添加外链')"
          :aria-label="tr('添加外链')"
          @click.stop="openInlineLinkAdd"
        >
          <UiIcon name="plus" :size="12" />
          <span v-if="!displayQuickLinks.length">{{ tr('添加外链') }}</span>
        </button>
      </div>
    </div>

    <div class="meta">
      <div v-if="sortedServices.length" class="services" :tabindex="sortedServices.length > 2 ? 0 : undefined" role="region" :aria-label="tr('服务与端口')">
        <div v-for="svc in sortedServices" :key="svc.id" class="svc-row">
          <div class="role-wrap" @focusout="onMenuFocusOut">
            <button class="role-btn" :disabled="svc.source === 'configured' || a.runtimeCheck?.state === 'running'" :class="{ locked: svc.roleSource === 'manual' }" :title="roleMeta(svc.role).label + (svc.roleSource === 'manual' ? tr('（已锁定）') : '') + tr(' — 点击切换')" :aria-label="roleMeta(svc.role).label + tr(' — 点击切换')" :aria-expanded="roleMenuOpen === svc.id" :aria-controls="`role-menu-${a.id}-${svc.id}`" @click.stop="toggleRoleMenu(svc.id, $event)">
              <UiIcon :name="roleMeta(svc.role).icon" :size="15" />
            </button>
            <div v-if="roleMenuOpen === svc.id" :id="`role-menu-${a.id}-${svc.id}`" class="role-menu" :style="roleMenuStyle" @click.stop>
              <button v-for="r in ROLE_OPTIONS" :key="r" :aria-pressed="(svc.role || 'unknown') === r" @click="pickRole(svc.id, r)">
                <UiIcon :name="ROLE_META[r].icon" :size="15" />
                <span>{{ ROLE_META[r].label }}</span>
                <UiIcon v-if="(svc.role || 'unknown') === r" name="check" :size="14" class="selected-role" />
              </button>
              <button class="reidentify" @click="reidentify(svc.id)"><UiIcon name="refresh" :size="14" />{{ tr('重新识别') }}</button>
            </div>
          </div>
          <span class="svc-dot" :class="svc.source === 'current' && svc.statusScope !== 'auxiliary' ? svc.health : 'inactive'" :title="svc.statusScope === 'auxiliary' ? tr('辅助端口，不参与项目运行状态判定') : serviceState(svc)" role="img" :aria-label="svc.statusScope === 'auxiliary' ? tr('辅助端口，不参与项目运行状态判定') : serviceState(svc)"></span>
          <a v-if="browserEntry(svc)" class="svc-url mono" :href="browserEntry(svc)" :title="browserEntry(svc) + ' · ' + tr('网页可用')" @click.prevent="openServiceUrl(browserEntry(svc))">{{ browserEntry(svc) }}</a>
          <span v-else class="svc-url" :title="svc.url">{{ tr(browserEntryLabel(svc)) }}</span>
          <span v-if="svc.source !== 'current'" class="svc-source">{{ serviceState(svc) }}</span>
          <span v-else-if="svc.statusScope === 'auxiliary'" class="svc-source" :title="tr('辅助端口，不参与项目运行状态判定')">{{ tr('辅助') }}</span>
          <span class="svc-port mono">:{{ svc.port }}</span>
        </div>
      </div>
      <p v-if="a.temporaryPort" class="temporary-port-note" role="status">{{ tr('本次临时端口：{0} → {1}（原配置未修改）', [a.temporaryPort.originalPort, a.temporaryPort.port]) }}</p>
      <div v-if="recovery" class="recovery-notice" :class="{ failed: !recoveryLocked }" role="status">
        <UiIcon :name="recoveryLocked ? 'refresh' : 'alert-circle'" :size="16" />
        <span>{{ tr(recovery.message) }}</span>
        <button v-if="!recoveryLocked" class="ghost" @click="emit('log', a.id)">{{ tr('查看日志') }}</button>
      </div>
      <AppStartupNotice v-else :app="a" :locked="runtimeLocked" :issue="startupIssue" :checking="checkingIssue" @log="emit('log', a.id)" />
    </div>

    <fieldset class="actions" :disabled="operationBusy">
      <div class="run-actions">
        <button v-if="recoveryLocked" class="recovery-action" disabled><UiIcon name="refresh" :size="14" />{{ statusLabel }}</button>
        <button v-else-if="canInspectConflict" :disabled="checkingIssue" aria-haspopup="dialog" @click="portDialog?.open()">{{ tr(a.runtimeCheck?.state === 'reserved' ? '处理端口问题' : '处理端口占用') }}</button>
        <button v-else-if="runtimeLocked && (a.runtimeCheck?.state === 'running' || isActive)" aria-haspopup="dialog" @click="restartDialog?.open()"><UiIcon name="refresh" :size="14" />{{ tr('重启') }}</button>
        <template v-else-if="!runtimeLocked && a.restarting">
          <button class="stop-btn" disabled><UiIcon name="square" :size="14" />{{ tr('停止') }}</button>
          <button disabled><UiIcon name="refresh" :size="14" />{{ tr('重启中…') }}</button>
        </template>
        <template v-else-if="!runtimeLocked && isActive">
          <button class="stop-btn" :disabled="appsStore.operationBusy?.[a.id]" @click="emit('stop', a.id)"><UiIcon name="square" :size="14" />{{ tr('停止') }}</button>
          <button :disabled="appsStore.operationBusy?.[a.id]" @click="emit('restart', a.id)"><UiIcon name="refresh" :size="14" />{{ tr('重启') }}</button>
        </template>
        <button v-else-if="!runtimeLocked" class="primary launch-primary" :disabled="checkingIssue || appsStore.operationBusy?.[a.id]" @click="emit('start', a.id)"><UiIcon class="play-glyph" :name="a.status === 'failed' ? 'refresh' : 'play'" :size="14" />{{ appsStore.operationBusy?.[a.id] ? tr('正在检查') : a.status === 'failed' ? tr('重新启动') : tr('启动') }}</button>
      </div>
      <div class="utility-actions">
        <button type="button" class="ghost icon" :disabled="!projectDirectory" :title="tr('打开项目文件夹')" :aria-label="tr('打开项目文件夹')" @click="emit('open-dir', a.id)"><UiIcon name="folder" :size="15" /></button>
        <button class="ghost icon" :title="tr('查看日志')" :aria-label="tr('查看日志')" @click="emit('log', a.id)"><UiIcon name="log" :size="15" /></button>
        <button class="ghost icon" :class="{ 'url-ready': !!primaryBrowserURL }" :title="primaryBrowserURL ? tr('打开 URL') : tr('暂无 URL')" :aria-label="tr('打开 URL')" :disabled="!primaryBrowserURL" @click="emit('open-url', a.id, primaryBrowserURL)"><UiIcon name="external-link" :size="15" /></button>
        <button class="ghost release-btn" :disabled="recoveryLocked" :title="tr('Git 版本发布')" @click="emit('release', a.id)">
          <UiIcon name="upload" :size="14" />
          <span>{{ tr('发布') }}</span>
        </button>
        <details ref="manageDetails" class="manage" @toggle="onManageToggle" @focusout="onMenuFocusOut">
          <summary ref="manageSummary" :title="tr('更多操作')" :aria-label="tr('更多操作')" :aria-disabled="operationBusy || undefined" @click="operationBusy && $event.preventDefault()"><UiIcon name="more-vertical" :size="17" /></summary>
          <div class="manage-menu">
            <label class="menu-group" :for="`group-${a.id}`">
              <span>{{ tr('所在分组') }}</span>
              <select :id="`group-${a.id}`" class="group-select" :aria-label="tr('更改分组')" :value="a.groupId || ''" :disabled="moving" @change="chooseGroup">
                <option value="">{{ tr('未分组') }}</option>
                <option v-for="group in groups" :key="group.id" :value="group.id">{{ group.name }}</option>
              </select>
            </label>
            <div v-if="projectDirectory" class="menu-path">
              <span>{{ tr('项目文件夹') }}</span>
              <button type="button" class="path-value mono" :title="projectDirectory" :aria-label="tr('复制文件夹路径')" :disabled="pathCopyState.directory === 'copying'" @click="copyPath('directory')">{{ projectDirectory }}</button>
              <span v-if="pathCopyState.directory === 'copying' || pathCopyState.directory === 'copied'" class="path-copy-status" role="status">{{ pathCopyState.directory === 'copied' ? tr('已复制') : tr('复制中…') }}</span>
              <div v-if="pathCopyState.directory === 'failed'" class="path-copy-fallback">
                <p role="alert">{{ tr('未能自动复制，请选中下方内容手动复制。') }}</p>
                <textarea ref="manualDirectoryPath" :value="projectDirectory" readonly rows="2" :aria-label="tr('项目文件夹路径')" @focus="manualDirectoryPath?.select()"></textarea>
              </div>
            </div>
            <div v-if="a.entryScript" class="menu-path">
              <span>{{ tr('启动脚本') }}</span>
              <button type="button" class="path-value mono" :title="a.entryScript" :aria-label="tr('复制路径')" :disabled="pathCopyState.startup === 'copying'" @click="copyPath('startup')">{{ a.entryScript }}</button>
              <span v-if="pathCopyState.startup === 'copying' || pathCopyState.startup === 'copied'" class="path-copy-status" role="status">{{ pathCopyState.startup === 'copied' ? tr('已复制') : tr('复制中…') }}</span>
              <div v-if="pathCopyState.startup === 'failed'" class="path-copy-fallback">
                <p role="alert">{{ tr('未能自动复制，请选中下方内容手动复制。') }}</p>
                <textarea ref="manualPath" :value="a.entryScript" readonly rows="3" :aria-label="tr('启动脚本')" @focus="manualPath?.select()"></textarea>
              </div>
            </div>
            <details class="runtime-details">
              <summary><UiIcon name="server" :size="15" />{{ tr('运行详情') }}<UiIcon name="chevron-down" :size="13" /></summary>
              <dl><dt>{{ tr('状态') }}</dt><dd>{{ statusLabel }}</dd><dt>{{ tr('进程编号（PID）') }}</dt><dd class="mono">{{ a.pid || '—' }}</dd></dl>
              <div v-if="serviceDetails.history.length || serviceDetails.configured.length" class="service-details">
                <div v-if="serviceDetails.history.length" class="service-detail-group">
                  <span>{{ tr('历史端口（非本次运行）') }}</span>
                  <span class="mono">{{ serviceDetails.history.map(svc => `:${svc.port}`).join(' · ') }}</span>
                </div>
                <div v-if="serviceDetails.configured.length" class="service-detail-group">
                  <span>{{ tr('配置候选（未发现服务）') }}</span>
                  <span class="mono">{{ serviceDetails.configured.map(svc => `:${svc.port}`).join(' · ') }}</span>
                </div>
              </div>
            </details>
            <button @click="startRename"><UiIcon name="edit" :size="15" />{{ tr('改名') }}</button>
            <button :aria-expanded="linksMenuOpen" :aria-controls="`links-${a.id}`" @click="toggleLinksMenu"><UiIcon name="globe" :size="15" />{{ tr('管理直达外链') }}</button>
            <div v-if="linksMenuOpen" :id="`links-${a.id}`" class="links-menu">
              <div v-if="customQuickLinks.length" class="links-list">
                <div v-for="item in customQuickLinks" :key="item.id" class="links-list-row">
                  <span class="links-list-name" :title="item.url">{{ item.name }}</span>
                  <button type="button" class="links-del-btn" :disabled="savingLink" :title="tr('删除外链')" :aria-label="tr('删除外链')" @click.stop="deleteQuickLinkItem(item.id)"><UiIcon name="close" :size="13" /></button>
                </div>
              </div>
              <p v-else class="links-empty-hint">{{ tr('暂无自定义外链') }}</p>
              <div class="links-menu-form">
                <input v-model="linkNameDraft" class="link-input" maxlength="20" :placeholder="tr('名称（如 线上正式站）')" @keydown.enter.prevent="submitQuickLink" />
                <input v-model="linkUrlDraft" class="link-input mono" :placeholder="tr('网址（如 https://...）')" @keydown.enter.prevent="submitQuickLink" />
                <p v-if="linkError" class="link-error" role="alert">{{ linkError }}</p>
                <button type="button" class="link-submit full" :disabled="savingLink" @click="submitQuickLink">{{ tr('添加外链') }}</button>
              </div>
            </div>
            <button :aria-expanded="colorMenuOpen" :aria-controls="`colors-${a.id}`" @click="toggleColorMenu"><UiIcon name="palette" :size="15" />{{ tr('卡片背景色') }}</button>
            <div v-if="colorMenuOpen" :id="`colors-${a.id}`" class="color-menu">
              <div class="palette">
                <button v-for="c in CARD_COLOR_PALETTE" :key="c" class="swatch" :class="{ active: normalizeHexColor(a.cardColor) === c }" :style="{ background: c }" :title="c" :aria-label="c" :aria-pressed="normalizeHexColor(a.cardColor) === c" @click="chooseColor(c)"></button>
              </div>
              <label class="custom-color">
                <input type="color" :value="normalizeHexColor(a.cardColor) || '#1e293b'" @input="chooseColor(($event.target as HTMLInputElement).value)" />
                <span>{{ tr('自定义') }}</span>
              </label>
              <button v-if="a.cardColor" class="clear-color" @click="clearColor">{{ tr('清除颜色') }}</button>
            </div>
            <button class="delete-action" :disabled="recoveryLocked" @click="closeMenus(true); emit('delete', a.id)"><UiIcon name="trash" :size="15" />{{ tr('删除') }}</button>
          </div>
        </details>
      </div>
    </fieldset>
    <PortResolutionDialog ref="portDialog" :app-id="a.id" :app-name="a.name" @busy="resolvingPorts = $event" @start="emit('start', a.id)" />
    <RestartDialog ref="restartDialog" :app-id="a.id" :app-name="a.name" @busy="resolvingPorts = $event" @managed-restart="emit('restart', a.id)" />
  </article>
</template>

<style scoped>
.recovery-notice { display: flex; align-items: flex-start; gap: 8px; padding: 10px; border: 1px solid var(--card-border, var(--border)); border-radius: 9px; font-size: 12px; line-height: 1.6; background: color-mix(in srgb, var(--card-fg, var(--accent)) 6%, transparent); }
.recovery-notice > svg { flex-shrink: 0; margin-top: 2px; }
.recovery-notice > span { flex: 1; }
.recovery-notice.failed { color: var(--card-status-amber, var(--amber)); }
.recovery-notice button { flex-shrink: 0; padding: 0; font-size: inherit; }
.recovery-action:disabled { opacity: 1; color: var(--card-muted, var(--text-dim)); cursor: wait; }

.menu-group { display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 8px; font-size: 12px; border-bottom: 1px solid var(--card-border, var(--border)); }
.menu-group .group-select:focus-visible { outline: 2px solid var(--card-fg, var(--accent)); outline-offset: 2px; }
.svc-source { margin-left: auto; white-space: nowrap; font-size: 10px; color: var(--card-muted, var(--text-faint)); }
.svc-dot.inactive { background: var(--card-muted, var(--text-faint)); }

.card {
  position: relative;
  isolation: isolate;
  background: var(--card-bg, #13161d);
  color: var(--card-fg, var(--text));
  border: 1px solid var(--card-border, rgba(255, 255, 255, 0.09));
  border-radius: 14px;
  padding: 26px 16px 12px;
  min-width: 0;
  min-height: 228px;
  display: flex;
  flex-direction: column;
  gap: 0;
  box-shadow: inset 0 1px 0 0 rgba(255, 255, 255, 0.07), 0 8px 24px -12px rgba(0, 0, 0, 0.5);
  transition: border-color 180ms ease-out, background-color 240ms ease-out;
}
.card.handle-top-left { padding-top: 16px; }
.card.s-stopped { background: var(--card-bg, #11141b); }

/* 内部装饰层：独立裁切，不阻挡外部 card-motion 环绕/外溢特效 */
.card-backdrop {
  position: absolute;
  inset: 0;
  z-index: -1;
  border-radius: inherit;
  overflow: hidden;
  pointer-events: none;
}
.backdrop-ambient {
  position: absolute;
  inset: 0;
  background: radial-gradient(120% 75% at 12% 0%, color-mix(in srgb, var(--card-aura, var(--accent)) 22%, transparent), transparent 68%);
  transition: opacity 220ms ease-out;
}
.design-icon.is-stage-idle .backdrop-ambient {
  background: radial-gradient(88% 68% at 50% 16%, color-mix(in srgb, var(--card-aura, #64748b) 32%, transparent), transparent 72%);
}
.design-watermark .backdrop-ambient {
  background: linear-gradient(142deg, color-mix(in srgb, var(--card-aura, #2b3447) 36%, transparent) 0%, transparent 78%);
}
.backdrop-dots {
  position: absolute;
  inset: 0;
  background-image: radial-gradient(color-mix(in srgb, var(--card-fg, #fff) 10%, transparent) 1px, transparent 1px);
  background-size: 16px 16px;
  opacity: 0.65;
}
.project-decoration {
  position: absolute;
  inset: 0;
  pointer-events: none;
}
.card:not(.is-idle-empty) .project-decoration :deep(.project-logo-watermark) {
  opacity: 0.09;
}

.startup-wake { position: absolute; inset: 0; border-radius: inherit; pointer-events: none; background: linear-gradient(120deg, color-mix(in srgb, var(--card-glow, var(--accent)) 16%, transparent), transparent 70%); animation: startup-wake .65s ease-out both; }
@keyframes startup-wake { from { opacity: 1; } to { opacity: 0; } }

@media (hover: hover) {
  .card:hover { border-color: var(--card-muted, rgba(255, 255, 255, 0.2)); }
}
@media (prefers-reduced-motion: reduce) {
  .card { transition: none; }
  .startup-wake { display: none; animation: none; }
}
.card.s-degraded { --card-state-color: var(--card-status-amber, var(--amber)); }
.card.s-failed { --card-state-color: #ef4444; }
.card:is(.s-degraded, .s-failed) { border-color: var(--card-state-color); }
@media (hover: hover) {
  .card:is(.s-degraded, .s-failed):hover { border-color: var(--card-state-color); }
}
.card :is(button, a, summary, select, input):focus-visible { outline: 2px solid var(--card-fg, var(--accent)); outline-offset: 2px; }

/* 头部：常规态横向排布；V3-01 光感舞台空态时居中大图标构图（不设 position:relative，让顶部拖动手柄稳居卡片最顶边） */
.head {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  align-items: start;
  gap: 12px;
  min-height: 40px;
  margin-bottom: 10px;
}
.head :deep(.project-logo:not(.loaded):not(.project-logo-stage)) { background: transparent; }

.name-row {
  display: grid;
  grid-template-columns: 38px minmax(0, 1fr);
  align-items: center;
  gap: 8px 10px;
  min-width: 0;
  min-height: 40px;
}
.handle-top-left .name-row { grid-template-columns: 24px 38px minmax(0, 1fr); column-gap: 8px; }
.title-block {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.name-row h3 { margin: 0; font-size: 15px; line-height: 1.38; font-weight: 600; letter-spacing: -0.01em; overflow-wrap: anywhere; color: var(--card-fg, var(--text)); }
.name-row h3, .name-row .name-edit { flex: 1; min-width: 0; }
.name-row .name-trigger { display: block; width: 100%; padding: 0; border: 0; border-radius: 4px; background: transparent; color: inherit; font: inherit; text-align: left; overflow-wrap: anywhere; }
.name-row .name-trigger:hover:not(:disabled) { background: transparent; text-decoration: none; }
.name-and-links { min-width: 0; max-width: 100%; }
.name-and-links:has(.active-links) {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 2px 6px;
}
.name-and-links:has(.active-links) h3 { flex: 0 1 auto; }
.active-links { display: flex; flex-wrap: wrap; align-items: center; }
.active-link {
  position: relative;
  display: inline-grid;
  place-items: center;
  width: 26px;
  height: 26px;
  border: 0;
  border-radius: 6px;
  padding: 0;
  color: var(--card-link, var(--accent));
  background: transparent;
}
.active-link:is(:hover, :focus-visible) {
  background: color-mix(in srgb, currentColor 10%, transparent);
  z-index: 3;
}
.active-link-label {
  display: none;
  pointer-events: none;
  position: absolute;
  bottom: calc(100% + 4px);
  left: 50%;
  transform: translateX(-50%);
  width: max-content;
  max-width: 160px;
  overflow-wrap: anywhere;
  background: var(--bg-elev);
  color: var(--text);
  padding: 5px 9px;
  border: 1px solid var(--border);
  box-shadow: var(--shadow);
  border-radius: 6px;
  font-size: 12px;
  line-height: 1.4;
}
.active-link:is(:hover, :focus-visible) .active-link-label { display: block; }

.stage-version {
  position: absolute;
  top: 16px;
  left: 16px;
  font-size: 11px;
  line-height: 20px;
  color: var(--card-muted, var(--text-dim));
  opacity: 0.72;
  pointer-events: none;
}
.git-subline {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px;
  font-size: 11px;
  line-height: 1.35;
  color: var(--card-muted, var(--text-dim));
}
.git-sep { opacity: 0.45; }
.git-dirty-trigger {
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--card-status-amber, var(--amber));
  font: inherit;
  cursor: pointer;
}
@media (hover: hover) {
  .git-dirty-trigger:hover { text-decoration: underline; background: transparent; border-color: transparent; }
}

/* V3-01 弥散光感主舞台 · 空态居中大舞台 */
.card.is-stage-idle .head {
  grid-template-columns: minmax(0, 1fr);
  justify-items: center;
  margin-top: auto;
  margin-bottom: 4px;
  padding-top: 10px;
}
.card.is-stage-idle .project-status {
  position: absolute;
  top: 14px;
  right: 16px;
  min-height: 24px;
}
.card.is-stage-idle .name-row {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  width: 100%;
  text-align: center;
}
.card.is-stage-idle.handle-top-left .drag-handle {
  position: absolute;
  top: 14px;
  left: 12px;
}
.card.is-stage-idle .title-block {
  width: 100%;
  align-items: center;
}
.card.is-stage-idle .name-row h3 {
  width: 100%;
  max-width: 100%;
  text-align: center;
}
.card.is-stage-idle .name-row .name-trigger {
  text-align: center;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.card.is-stage-idle .name-row .name-edit {
  width: min(220px, 100%);
  text-align: center;
}
.card.is-stage-idle .name-row .build-alert-badge {
  margin-left: 0;
  justify-self: center;
}

.card .build-alert-badge { flex: 0 0 auto; margin-left: auto; display: inline-flex; align-items: center; gap: 5px; padding: 4px 7px; border-radius: 6px; border: 1px solid var(--card-status-amber, var(--amber)); background: var(--card-panel, var(--bg)); color: var(--card-status-amber, var(--amber)); font-size: 11px; line-height: 16px; white-space: nowrap; }
.card .build-alert-badge.failed { color: var(--card-status-red, var(--red)); border-color: var(--card-status-red, var(--red)); }
.name-row .build-alert-badge { grid-column: 2; justify-self: start; margin-left: 0; max-width: 100%; }
.handle-top-left .name-row .build-alert-badge { grid-column: 3; }
@media (hover: hover) {
  .card .build-alert-badge:hover { background: var(--card-panel, var(--bg-elev)); text-decoration: underline; }
}
.build-alert-count { font-weight: 700; }

.drag-handle { cursor: grab; user-select: none; touch-action: none; color: var(--card-muted, var(--text-dim)); }
.card .drag-handle { position: absolute; z-index: 2; top: 2px; left: calc(50% - 14px); display: inline-flex; align-items: center; justify-content: center; width: 28px; height: 20px; padding: 0; border: 1px solid transparent; border-radius: 6px; margin: 0; opacity: 0.65; }
.card.handle-top-left .drag-handle { position: static; grid-column: 1; grid-row: 1; width: 24px; height: 28px; }
.card .drag-handle, .card .drag-handle:hover:not(:disabled) { background: transparent; border-color: transparent; box-shadow: none; }
.card .drag-handle:focus-visible { outline: 2px solid var(--card-fg, var(--accent)); outline-offset: 0; opacity: 1; }
@media (hover: hover) {
  .card .drag-handle:hover:not(:disabled) { opacity: 1; color: var(--card-fg, var(--text)); background: color-mix(in srgb, var(--card-fg, var(--text)) 12%, var(--card-bg, var(--bg-elev))); }
}
.drag-handle:active { cursor: grabbing; }

.name-edit { flex: 1; min-width: 0; font-size: 15px; font-weight: 600; padding: 3px 6px; color: var(--card-fg, var(--text)); background: var(--card-panel, var(--bg)); border-color: var(--card-border, var(--border)); border-radius: 6px; }
.temporary-port-note { margin: 8px 0; color: var(--card-fg, var(--text)); font-size: 12px; line-height: 1.5; }
.card :is(.name-edit, .group-select):focus { border-color: var(--card-muted, var(--text-dim)); outline: none; box-shadow: none; }
.card :is(.name-edit, .group-select):focus-visible { outline: none; box-shadow: none; }

/* 状态点：严格保留原有简洁静态绿点与启动旋转点，不加绿点发光/呼吸特效 */
.project-status { display: inline-flex; align-items: center; justify-self: end; gap: 6px; max-width: 140px; min-height: 38px; margin: 0; padding: 0; border: 0; background: transparent; color: var(--card-muted, var(--text-dim)); font-size: 12px; line-height: 1.6; cursor: default; }
.project-status.running { color: var(--card-running-text, var(--green)); }
.project-status:is(.starting, .stopping, .checking, .unknown, .degraded) { color: var(--card-status-amber, var(--amber)); }
.project-status.failed { color: var(--card-status-red, var(--red)); }
.status-symbol { display: grid; place-items: center; width: 14px; height: 16px; flex: 0 0 14px; }
.status-text { min-width: 0; overflow-wrap: anywhere; color: var(--card-muted, var(--text-dim)); }
.project-status:is(.failed, .degraded, .unknown) .status-text { color: inherit; }
.status-dot { display: block; width: 8px; height: 8px; border-radius: 50%; background: currentColor; }
.project-status.stopped .status-dot { background: transparent; border: 1.5px solid currentColor; }
.project-status:is(.starting, .stopping, .checking) .status-dot { width: 13px; height: 13px; border: 1.5px solid currentColor; border-right-color: transparent; background: transparent; animation: card-status-spin 1.1s linear infinite; }
.project-status.stopping .status-dot { border-radius: 4px; animation-direction: reverse; }
.project-status .status-dot.still { animation: none; }
@keyframes card-status-spin { to { transform: rotate(360deg); } }
@media (prefers-reduced-motion: reduce) {
  .project-status .status-dot { animation: none; }
}

/* 空态中部容器：承载一句话便签与磨砂直达外链胶囊 */
.idle-center {
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 8px;
  margin: auto 0;
  padding: 6px 0 10px;
}
.idle-center.centered {
  align-items: center;
  margin: 0 0 auto;
  padding: 0 2px 8px;
  gap: 6px;
}
.design-watermark .idle-center {
  padding-right: 54px;
}

/* 空态一句话用途 / 便签（可原地单击编辑；未填时仅在悬停轻现，不打扰视觉） */
.idle-note {
  display: flex;
  align-items: center;
  min-height: 22px;
}
.idle-note.centered {
  justify-content: center;
  width: 100%;
}
.note-trigger {
  max-width: 100%;
  padding: 3px 8px;
  margin-inline: -8px;
  border: 1px solid transparent;
  border-radius: 7px;
  background: transparent;
  color: var(--card-muted, var(--text-dim));
  font-size: 12px;
  line-height: 1.45;
  text-align: left;
  transition: opacity 150ms ease-out, background-color 150ms ease-out, color 150ms ease-out;
}
.idle-note.centered .note-trigger {
  margin-inline: 0;
  text-align: center;
}
.note-trigger > span {
  display: -webkit-box;
  -webkit-line-clamp: 1;
  -webkit-box-orient: vertical;
  overflow: hidden;
  overflow-wrap: anywhere;
}
.note-trigger.empty {
  opacity: 0;
}
.note-trigger.empty:focus-visible {
  opacity: 0.9;
}
@media (hover: hover) {
  .card:hover .note-trigger.empty { opacity: 0.56; }
  .note-trigger:hover {
    opacity: 1 !important;
    color: var(--card-fg, var(--text));
    background: color-mix(in srgb, var(--card-fg, #fff) 8%, transparent);
    border-color: transparent;
  }
}
.note-input {
  width: 100%;
  max-width: 260px;
  padding: 4px 8px;
  font-size: 12px;
  line-height: 1.45;
  color: var(--card-fg, var(--text));
  background: var(--card-panel, rgba(0, 0, 0, 0.3));
  border: 1px solid var(--card-muted, var(--border));
  border-radius: 7px;
}
.idle-note.centered .note-input { text-align: center; }

/* 磨砂直达外链胶囊 */
.quick-links-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 7px;
  min-height: 28px;
}
.quick-links-bar.centered {
  justify-content: center;
}
.quick-link-pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  padding: 5px 11px;
  border-radius: 999px;
  border: 1px solid color-mix(in srgb, var(--card-fg, #fff) 16%, transparent);
  background: color-mix(in srgb, var(--card-fg, #fff) 7%, transparent);
  backdrop-filter: blur(6px);
  color: var(--card-fg, var(--text));
  font-size: 12px;
  line-height: 1.3;
  -webkit-tap-highlight-color: transparent;
  transition: transform 150ms ease-out, background-color 150ms ease-out, border-color 150ms ease-out;
}
.quick-links-bar.centered .quick-link-pill {
  padding: 4px 10px;
  font-size: 11.5px;
}
.pill-label {
  max-width: 136px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pill-ext {
  opacity: 0.55;
}
.quick-link-add {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  height: 27px;
  padding: 0 10px;
  border-radius: 999px;
  border: 1px dashed color-mix(in srgb, var(--card-fg, #fff) 20%, transparent);
  background: transparent;
  color: var(--card-muted, var(--text-dim));
  font-size: 11.5px;
  transition: opacity 150ms ease-out, background-color 150ms ease-out, border-color 150ms ease-out, color 150ms ease-out, transform 150ms ease-out;
}
.quick-link-add.compact {
  width: 27px;
  padding: 0;
}
/* 仅在能可靠悬停的设备上收起入口，键盘聚焦时仍可见。 */
@media (hover: hover) and (pointer: fine) {
  .card:not(:hover) .quick-link-add:not(:focus-visible) {
    opacity: 0;
    pointer-events: none;
  }
}
@media (prefers-reduced-motion: no-preference) {
  .quick-link-pill:active,
  .quick-link-add:active {
    transform: scale(0.96);
  }
}
@media (hover: hover) {
  .quick-link-pill:hover {
    background: color-mix(in srgb, var(--card-fg, #fff) 14%, transparent);
    border-color: color-mix(in srgb, var(--card-fg, #fff) 28%, transparent);
  }
  .quick-link-pill:hover .pill-ext { opacity: 0.9; }
  .quick-link-add:hover {
    color: var(--card-fg, var(--text));
    border-style: solid;
    border-color: color-mix(in srgb, var(--card-fg, #fff) 26%, transparent);
    background: color-mix(in srgb, var(--card-fg, #fff) 10%, transparent);
  }
}

/* 卡片内联添加外链微表单 */
.inline-link-form {
  width: 100%;
  max-width: 310px;
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px;
  border-radius: 10px;
  border: 1px solid var(--card-border, rgba(255, 255, 255, 0.14));
  background: var(--card-panel, rgba(0, 0, 0, 0.32));
  backdrop-filter: blur(8px);
}
.inline-link-fields {
  display: grid;
  grid-template-columns: 0.9fr 1.3fr;
  gap: 6px;
}
.link-input {
  min-width: 0;
  width: 100%;
  padding: 5px 7px;
  font-size: 11.5px;
  color: var(--card-fg, var(--text));
  background: color-mix(in srgb, var(--card-bg, #0f1218) 82%, transparent);
  border: 1px solid var(--card-border, var(--border));
  border-radius: 6px;
}
.inline-link-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 6px;
}
.link-error {
  margin: 0 auto 0 0;
  font-size: 11px;
  color: var(--card-status-red, var(--red));
}
.link-submit {
  padding: 4px 10px;
  font-size: 11.5px;
  border-radius: 6px;
  border: 1px solid var(--card-action-bg, #2f68cb);
  background: var(--card-action-bg, #2f68cb);
  color: var(--card-action-fg, #fff);
  font-weight: 500;
}
.link-submit.full {
  width: 100%;
  padding: 6px 10px;
}
.link-cancel {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border-radius: 6px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--card-muted, var(--text-dim));
}
@media (hover: hover) {
  .link-cancel:hover {
    background: color-mix(in srgb, var(--card-fg, #fff) 10%, transparent);
    color: var(--card-fg, var(--text));
  }
}

/* 更多菜单中的外链管理区 */
.links-menu {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px;
  border-bottom: 1px solid var(--card-border, var(--border));
}
.links-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.links-list-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 6px;
  border-radius: 6px;
  background: var(--card-panel, rgba(255, 255, 255, 0.05));
  font-size: 11.5px;
}
.links-list-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.links-del-btn {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  padding: 0;
  border: 0;
  border-radius: 5px;
  background: transparent;
  color: var(--card-muted, var(--text-dim));
}
@media (hover: hover) {
  .links-del-btn:hover {
    color: var(--card-status-red, var(--red));
    background: color-mix(in srgb, var(--card-fg, #fff) 10%, transparent);
  }
}
.links-empty-hint {
  margin: 0;
  font-size: 11px;
  color: var(--card-muted, var(--text-dim));
}
.links-menu-form {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.group-select { max-width: 132px; min-width: 0; padding: 3px 4px; font-size: 11px; color: var(--card-muted, var(--text-dim)); border-color: transparent; border-radius: 4px; background: transparent; }
.group-select option { color: var(--card-fg, var(--text)); background: var(--card-bg, var(--bg-elev)); }

.meta { display: flex; flex-direction: column; gap: 6px; margin: 0 0 10px; font-size: 12px; }
.meta:empty { display: none; }
.services {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 66px;
  overflow: auto;
  padding: 8px 10px;
  margin-bottom: 0;
  background: var(--card-panel, rgba(0, 0, 0, 0.28));
  border: 1px solid color-mix(in srgb, var(--card-fg, #fff) 8%, transparent);
  border-radius: 10px;
}
.services:focus-visible { outline: 2px solid var(--card-fg, var(--accent)); outline-offset: 2px; }
.services::-webkit-scrollbar { width: 5px; }
.services::-webkit-scrollbar-track { background: transparent; }
.services::-webkit-scrollbar-thumb { background: var(--card-muted, var(--text-dim)); border: 0; border-radius: 5px; min-height: 18px; }
@supports not selector(::-webkit-scrollbar) {
  .services { scrollbar-color: var(--card-muted, var(--text-dim)) transparent; }
}
.svc-row { display: flex; align-items: center; gap: 7px; flex-shrink: 0; font-size: 11.5px; min-width: 0; }
.svc-dot { width: 5px; height: 5px; border-radius: 50%; flex-shrink: 0; background: var(--card-muted, var(--text-faint)); }
.svc-dot.healthy { background: var(--card-status-green, var(--green)); }
.svc-dot.unhealthy { background: var(--card-status-red, var(--red)); }
.svc-dot.unknown { background: var(--card-status-amber, var(--amber)); }
.role-wrap { position: relative; display: inline-flex; flex-shrink: 0; }
.role-btn { display: flex; align-items: center; background: none; border: 1px solid transparent; border-radius: 4px; padding: 2px; color: var(--card-muted, var(--text-dim)); }
.role-btn.locked { border-color: var(--card-border, var(--border)); border-style: dashed; }
.role-menu, .manage-menu { position: absolute; z-index: 10; background: var(--bg-elev); color: var(--text); border: 1px solid var(--border); border-radius: 9px; box-shadow: var(--shadow); padding: 5px; display: flex; flex-direction: column; overscroll-behavior: contain; }
.role-menu { position: fixed; z-index: 30; min-width: 158px; max-width: calc(100vw - 16px); max-height: calc(100vh - 16px); overflow: auto; }
.role-menu button, .manage-menu > button { display: flex; align-items: center; gap: 9px; background: none; border: 0; text-align: left; padding: 8px; font-size: 12px; border-radius: 5px; color: var(--text-dim); }
@media (hover: hover) {
  .role-menu button:hover, .manage-menu > button:hover { background: var(--bg-elev-2); color: var(--text); }
}
.role-menu button:focus-visible, .manage-menu :is(button, input):focus-visible { outline-color: var(--accent); }
.selected-role { margin-left: auto; }
.role-menu .reidentify { border-top: 1px solid var(--border); border-radius: 0; margin-top: 4px; padding-top: 9px; }
.svc-port { color: var(--card-muted, var(--text-dim)); flex-shrink: 0; min-width: 43px; text-align: right; }
.svc-url { flex: 1; color: var(--card-link, #a9c3ef); cursor: pointer; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; min-width: 0; text-underline-offset: 3px; text-decoration: none; }
@media (hover: hover) {
  .svc-url:hover { text-decoration: underline; }
}
.svc-url.dim { color: var(--card-muted, var(--text-dim)); }
button.dim { color: var(--card-muted, var(--text-dim)); }

/* 底栏：精炼单行（左侧主启动/停启，右侧工具组与发布） */
.actions {
  margin: auto 0 0;
  padding: 10px 0 0;
  min-width: 0;
  border: 0;
  border-top: 1px solid var(--card-border, rgba(255, 255, 255, 0.08));
  display: flex;
  flex-direction: row;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
}
.card.is-stage-idle .actions {
  border-top-color: transparent;
  padding-top: 6px;
}
.run-actions, .utility-actions {
  display: flex;
  align-items: center;
  gap: 5px;
  flex-wrap: nowrap;
}
.card.is-stage-idle .run-actions {
  flex: 1 1 auto;
  min-width: 96px;
}
.card.is-stage-idle .run-actions > button.launch-primary {
  width: 100%;
  background: color-mix(in srgb, var(--card-fg, #fff) 10%, transparent);
  border-color: color-mix(in srgb, var(--card-fg, #fff) 16%, transparent);
  color: var(--card-fg, var(--text));
  font-weight: 500;
}
.actions button {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  flex-shrink: 0;
  -webkit-tap-highlight-color: transparent;
  transition: transform 150ms ease-out, background-color 150ms ease-out, border-color 150ms ease-out, color 150ms ease-out, opacity 150ms ease-out;
}
@media (prefers-reduced-motion: no-preference) {
  .actions button:not(:disabled):active { transform: scale(0.96); }
}
.play-glyph { transform: translateX(1px); }

.run-actions > button {
  min-height: 32px;
  padding: 6px 12px;
  border-radius: 9px;
  font-size: 12px;
  font-weight: 500;
}
.run-actions > button.primary {
  background: var(--card-action-bg, #2f68cb);
  border-color: var(--card-action-bg, #2f68cb);
  color: var(--card-action-fg, #fff);
  font-weight: 600;
}
.s-failed .run-actions > button.primary {
  color: var(--card-fg, var(--text));
  background: transparent;
  border-color: var(--card-muted, var(--text-dim));
}
.run-actions > button:focus-visible { outline-color: var(--card-fg, var(--accent-hover)); }
.run-actions > button:not(.primary) {
  color: var(--card-fg, var(--text));
  background: var(--card-panel, rgba(255, 255, 255, 0.07));
  border-color: var(--card-border, rgba(255, 255, 255, 0.12));
}
.run-actions > button.stop-btn { border-color: var(--card-muted, var(--text-dim)); }

.utility-actions {
  margin-left: auto;
  gap: 2px;
}
.utility-actions > button.icon {
  width: 30px;
  height: 30px;
  padding: 5px;
  border-radius: 8px;
  color: var(--card-muted, var(--text-dim));
}
.utility-actions > button.icon.url-ready {
  color: var(--card-link, #93c5fd);
}
.utility-actions > button.release-btn {
  height: 30px;
  padding: 4px 8px;
  border-radius: 8px;
  font-size: 12px;
  color: var(--card-muted, var(--text-dim));
  background: transparent;
  border-color: transparent;
}
.card.is-stage-idle .utility-actions > button.icon,
.card.is-stage-idle .utility-actions > button.release-btn,
.card.is-stage-idle .manage > summary {
  background: color-mix(in srgb, var(--card-fg, #fff) 4%, transparent);
  border-color: color-mix(in srgb, var(--card-fg, #fff) 8%, transparent);
}
.card.is-stage-idle .utility-actions { gap: 4px; }
.card.is-stage-idle .utility-actions > button.release-btn span { display: none; }
.card.is-stage-idle .utility-actions > button.release-btn { width: 30px; padding: 5px; }

@media (hover: hover) {
  .run-actions > button.primary:hover:not(:disabled) {
    background: var(--card-action-hover, #3b77df);
    border-color: var(--card-action-hover, #3b77df);
  }
  .card.is-stage-idle .run-actions > button.launch-primary:hover:not(:disabled) {
    background: var(--card-action-bg, #2f68cb);
    border-color: var(--card-action-bg, #2f68cb);
    color: var(--card-action-fg, #fff);
  }
  .s-failed .run-actions > button.primary:hover:not(:disabled) {
    background: var(--card-panel, var(--bg-elev-2));
    border-color: var(--card-fg, var(--text));
  }
  .run-actions > button:not(.primary):hover:not(:disabled) {
    border-color: var(--card-muted, var(--accent));
    background: color-mix(in srgb, var(--card-fg, #fff) 10%, var(--card-panel, transparent));
  }
  .card .role-btn:hover:not(:disabled),
  .card .utility-actions > button:hover:not(:disabled) {
    background: color-mix(in srgb, var(--card-fg, #fff) 10%, transparent);
    color: var(--card-fg, var(--text));
    border-color: color-mix(in srgb, var(--card-fg, #fff) 16%, transparent);
  }
  .manage > summary:hover {
    background: color-mix(in srgb, var(--card-fg, #fff) 10%, transparent);
    border-color: color-mix(in srgb, var(--card-fg, #fff) 16%, transparent);
    color: var(--card-fg, var(--text));
  }
}

.manage { position: relative; }
.manage summary { display: flex; align-items: center; justify-content: center; color: var(--card-muted, var(--text-dim)); font-size: 11px; cursor: pointer; list-style: none; border-radius: 8px; }
.manage > summary { width: 30px; height: 30px; padding: 5px; border: 1px solid transparent; transition: background-color 150ms ease-out, border-color 150ms ease-out, color 150ms ease-out; }
.manage[open] > summary { background: var(--card-panel, var(--bg-elev-2)); border-color: var(--card-muted, var(--text-dim)); color: var(--card-fg, var(--text)); }
.manage > summary:focus-visible { outline-color: var(--card-fg, var(--accent-hover)); }
.manage summary::-webkit-details-marker { display: none; }
.manage summary[aria-disabled='true'] { opacity: .45; cursor: not-allowed; }
.manage-menu { right: 0; bottom: calc(100% + 6px); width: 280px; max-width: calc(100vw - 32px); background: var(--card-bg, var(--bg-elev)); color: var(--card-fg, var(--text)); border-color: var(--card-border, var(--border)); }
.menu-path { display: grid; grid-template-columns: auto minmax(0, 1fr); align-items: baseline; gap: 4px 10px; padding: 8px; font-size: 12px; border-bottom: 1px solid var(--card-border, var(--border)); }
.menu-path .path-value { display: block; min-width: 0; padding: 2px 4px; border: 0; border-radius: 3px; background: transparent; color: var(--card-link, #a9c3ef); text-align: left; font-size: 11px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
@media (hover: hover) {
  .menu-path .path-value:hover { background: var(--card-panel, var(--bg-elev-2)); text-decoration: underline; }
}
.path-copy-status { grid-column: 2; font-size: 11px; color: var(--card-muted, var(--text-dim)); }
.path-copy-fallback { grid-column: 1 / -1; min-width: 0; }
.path-copy-fallback p { margin: 4px 0 6px; }
.path-copy-fallback textarea { box-sizing: border-box; width: 100%; min-width: 0; font-size: 11px; resize: vertical; }
.manage-menu > button, .runtime-details > summary { justify-content: flex-start; gap: 9px; text-align: left; color: var(--card-fg, var(--text)); }
.runtime-details > summary { padding: 8px; font-size: 12px; }
@media (hover: hover) {
  .manage-menu > button:hover, .runtime-details > summary:hover { background: var(--card-panel, var(--bg-elev-2)); color: var(--card-fg, var(--text)); }
}
.manage-menu :is(button, input, summary):focus-visible { outline-color: var(--card-fg, var(--accent)); }
.runtime-details > summary > :last-child { margin-left: auto; }
.runtime-details[open] > summary > :last-child { transform: rotate(180deg); }
.runtime-details dl { display: grid; grid-template-columns: 1fr auto; gap: 8px 12px; margin: 4px 8px 10px; font-size: 11px; }
.runtime-details dt { color: var(--card-muted, var(--text-dim)); }
.runtime-details dd { margin: 0; color: var(--card-fg, var(--text)); }
.service-details { max-height: 140px; overflow-y: auto; overscroll-behavior: contain; margin: 8px; padding-top: 8px; border-top: 1px solid var(--card-border, var(--border)); }
.service-detail-group { display: grid; gap: 4px; font-size: 11px; color: var(--card-muted, var(--text-dim)); }
.service-detail-group + .service-detail-group { margin-top: 10px; }
.service-detail-group .mono { max-width: 210px; overflow-wrap: anywhere; color: var(--card-fg, var(--text)); }
.manage-menu > button.delete-action { color: #ff0000; background: transparent; border: 0; margin-top: 4px; padding: 8px; border-radius: 4px; }
@media (hover: hover) {
  .manage-menu > button.delete-action:hover { color: #ff0000; background: var(--card-panel, var(--bg-elev-2)); }
}
.color-menu { display: flex; flex-direction: column; gap: 9px; padding: 8px; }
.palette { display: grid; grid-template-columns: repeat(7, 1fr); gap: 5px; }
.actions .swatch { width: 21px; height: 21px; border-radius: 4px; border: 1px solid rgba(255,255,255,.25); cursor: pointer; padding: 0; }
.swatch.active { outline: 2px solid var(--accent); outline-offset: 2px; }
.custom-color { display: flex; align-items: center; gap: 7px; font-size: 12px; color: var(--card-muted, var(--text-dim)); cursor: pointer; }
.custom-color input[type='color'] { width: 28px; height: 22px; padding: 0; border: 1px solid var(--border); border-radius: 4px; cursor: pointer; background: none; }
.color-menu .clear-color { justify-content: flex-start; text-align: left; background: none; border: 0; padding: 4px; font-size: 12px; color: var(--card-muted, var(--text-dim)); }
@media (hover: hover) {
  .color-menu .clear-color:hover { background: var(--card-panel, var(--bg-elev-2)); border-color: var(--card-border, var(--border)); }
}
@media (max-width: 420px) {
  .card { padding: 24px 14px 12px; }
  .card.handle-top-left { padding-top: 16px; }
  .group-select { max-width: 112px; }
}
</style>
