<script setup lang="ts">
import { tr } from '@/i18n'

import { computed, nextTick, onMounted, ref } from 'vue'
import { useGroupsStore } from '@/stores/groups'
import { useAppsStore } from '@/stores/apps'
import UiIcon from '@/components/UiIcon.vue'
import { getAppVersion, isTauri, openProjectGitHub } from '@/tauri/window'
import pkg from '../../package.json'
import { appUpdate, installedUpdateCopy, openAppUpdate } from '@/stores/appUpdate'

const props = defineProps<{ selected: string | null; dropGroupId?: string | null }>()
const emit = defineEmits<{
  (e: 'select', id: string | null): void
  (e: 'settings'): void
}>()

const groups = useGroupsStore()
const apps = useAppsStore()
const githubURL = 'https://github.com/oooing/rundock'
const openingGitHub = ref(false)
async function visitGitHub() {
  if (openingGitHub.value) return
  openingGitHub.value = true
  try { await openProjectGitHub() }
  catch { prompt(tr('未能打开 GitHub，请复制链接到浏览器查看。'), githubURL) }
  finally { openingGitHub.value = false }
}

const countAll = computed(() => apps.apps.length)
const countsReady = computed(() => !apps.loading || apps.apps.length > 0)
const countByGroup = (id: string) => apps.apps.filter((a) => a.groupId === id).length

// 版本号：Tauri 壳里读打包版本，浏览器开发模式回退到 package.json
const appVersion = ref(pkg.version)
const updateVersion = computed(() => appUpdate.phase === 'finished' || (appUpdate.phase === 'installed' && ['backend_pending', 'active'].includes(appUpdate.report?.activationState || ''))
  ? (appUpdate.report?.currentVersion || appVersion.value) : appUpdate.info?.version)
const updateIcon = computed(() => {
  if (appUpdate.error || appUpdate.report?.statusError || appUpdate.report?.remaining.length
      || ['backend_pending', 'unconfirmed'].includes(appUpdate.report?.activationState || '')) return 'alert-circle'
  return ['ready', 'installed', 'finished'].includes(appUpdate.phase) ? 'check-circle' : 'refresh'
})
onMounted(() => {
  getAppVersion().then((v) => {
    appVersion.value = v
  })
})

const groupFormOpen = ref(false)
const groupName = ref('')
const groupError = ref('')
const creatingGroup = ref(false)
const groupNameInput = ref<HTMLInputElement | null>(null)
const newGroupButton = ref<HTMLButtonElement | null>(null)

async function newGroup() {
  groupFormOpen.value = true
  await nextTick()
  groupNameInput.value?.focus()
}

async function closeGroupForm() {
  if (creatingGroup.value) return
  groupFormOpen.value = false
  groupName.value = ''
  groupError.value = ''
  await nextTick()
  newGroupButton.value?.focus()
}

async function createGroup() {
  const name = groupName.value.trim()
  if (!name || creatingGroup.value) return
  creatingGroup.value = true
  groupError.value = ''
  try {
    await groups.create(name)
    creatingGroup.value = false
    await closeGroupForm()
  } catch (error) {
    groupError.value = tr('创建分组失败：') + (error instanceof Error ? error.message : String(error))
    creatingGroup.value = false
    await nextTick()
    groupNameInput.value?.focus()
  }
}
</script>

<template>
  <aside class="sidebar">
    <div class="brand">
      <span class="logo" aria-hidden="true">⚡</span>
      <div class="brand-text">
        <span class="name">RunDock</span>
        <span class="brand-description">{{ tr('启动坞') }}</span>
      </div>
    </div>

    <nav class="nav" :aria-label="tr('项目分组')">
      <button
        class="nav-item"
        :class="{ active: props.selected === null }"
        :aria-current="props.selected === null ? 'page' : undefined"
        @click="emit('select', null)"
      >
        <UiIcon name="grid" :size="16" />
        <span class="label">{{ tr("全部应用") }}</span>
        <span class="count">{{ countsReady ? countAll : '—' }}</span>
      </button>

      <div class="section-title">
        <span>{{ tr("分组") }}</span>
        <button ref="newGroupButton" class="ghost icon" :title="tr('新建分组')" :aria-label="tr('新建分组')" :aria-expanded="groupFormOpen" aria-controls="new-group-form" :disabled="creatingGroup" @click="newGroup"><UiIcon name="plus" :size="15" /></button>
      </div>

      <form v-if="groupFormOpen" id="new-group-form" class="group-form" :aria-busy="creatingGroup" @submit.prevent="createGroup" @keydown.esc.stop.prevent="closeGroupForm">
        <input ref="groupNameInput" v-model="groupName" :aria-label="tr('分组名称')" :placeholder="tr('分组名称')" :disabled="creatingGroup" :aria-invalid="!!groupError" :aria-describedby="groupError ? 'new-group-error' : undefined" autocomplete="off" />
        <p v-if="groupError" id="new-group-error" class="group-error" role="alert">{{ groupError }}</p>
        <div class="group-form-actions">
          <button type="button" class="ghost" :disabled="creatingGroup" @click="closeGroupForm">{{ tr('取消') }}</button>
          <button type="submit" class="primary" :disabled="!groupName.trim() || creatingGroup">{{ creatingGroup ? tr('创建中…') : tr('创建') }}</button>
        </div>
      </form>

      <button class="nav-item" data-drop-group-id="" :aria-current="props.selected === '' ? 'page' : undefined" :class="{ active: props.selected === '', 'drop-target': props.dropGroupId === '' }" @click="emit('select', '')">
        <UiIcon name="folder" :size="16" /><span class="label">{{ tr('未分组') }}</span>
        <span class="count">{{ countsReady ? apps.apps.filter(a => !a.groupId).length : '—' }}</span>
      </button>

      <button
        v-for="g in groups.groups"
        :key="g.id"
        class="nav-item"
        :data-drop-group-id="g.id"
        :title="g.name"
        :aria-current="props.selected === g.id ? 'page' : undefined"
        :class="{ active: props.selected === g.id, 'drop-target': props.dropGroupId === g.id }"
        @click="emit('select', g.id)"
      >
        <span class="ico swatch" :style="{ background: g.color || 'var(--text-faint)' }"></span>
        <span class="label">{{ g.name }}</span>
        <span class="count">{{ countsReady ? countByGroup(g.id) : '—' }}</span>
      </button>
    </nav>

    <div class="footer">
      <button v-if="isTauri && (appUpdate.info || appUpdate.error)" class="update-link" :class="{ ready: appUpdate.phase === 'ready' || appUpdate.phase === 'installed', failed: !!appUpdate.error && !appUpdate.checkFailed, 'check-failed': appUpdate.checkFailed }" @click="openAppUpdate">
        <UiIcon :name="updateIcon" :size="16" />
        <span><strong>{{ appUpdate.checkFailed ? tr('检查更新失败') : appUpdate.error ? tr('更新未完成，点击查看') : appUpdate.phase === 'staging' ? tr('正在静默安装') : appUpdate.phase === 'scheduled' ? tr('下次启动安装') : appUpdate.phase === 'restoring' ? tr('正在恢复项目') : appUpdate.phase === 'finished' ? tr(appUpdate.report?.remaining.length ? '项目待恢复' : '更新结果，点击查看') : appUpdate.phase === 'installing' ? tr('正在安装…') : appUpdate.phase === 'installed' ? tr(installedUpdateCopy.title) : appUpdate.phase === 'ready' ? tr('新版已就绪，点击升级') : appUpdate.phase === 'downloading' ? tr('正在后台下载更新') : tr('有新版本，点击查看') }}</strong><small v-if="appUpdate.info">v{{ updateVersion }}<template v-if="appUpdate.phase === 'installed'"> · {{ tr(installedUpdateCopy.short) }}</template><template v-if="appUpdate.phase === 'downloading' && appUpdate.total"> · {{ Math.min(100, Math.floor(appUpdate.downloaded / appUpdate.total * 100)) }}%</template></small></span>
      </button>
      <div class="footer-row">
        <button class="ghost settings-link" @click="emit('settings')"><UiIcon name="settings" :size="16" />{{ tr('设置') }}</button>
        <button v-if="isTauri" type="button" class="github-link version" :disabled="openingGitHub" :aria-label="`GitHub · oooing/rundock · v${appVersion}`" title="GitHub · oooing/rundock" @click.stop="visitGitHub"><UiIcon name="github" :size="14" /><span>v{{ appVersion }}</span></button>
        <a v-else class="github-link version" :href="githubURL" target="_blank" rel="noopener noreferrer" :aria-label="`GitHub · oooing/rundock · v${appVersion}`" title="GitHub · oooing/rundock"><UiIcon name="github" :size="14" /><span>v{{ appVersion }}</span></a>
      </div>
    </div>
  </aside>
</template>

<style scoped>
.nav-item.drop-target { outline: 2px solid var(--accent); outline-offset: -2px; background: rgba(79,140,255,.2); }
.sidebar {
  width: 208px;
  flex-shrink: 0;
  background: #15181d;
  border-right: 1px solid var(--border);
  display: flex;
  flex-direction: column;
  padding: 0 12px 16px;
}
.brand {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  flex-shrink: 0;
  min-height: var(--workspace-header-height);
  padding: var(--workspace-header-top) 8px var(--workspace-header-bottom);
}
.brand .logo {
  display: grid;
  place-items: center;
  font-size: 18px;
  flex: 0 0 auto;
  width: 36px;
  height: 36px;
  margin-top: calc((var(--workspace-title-line) + var(--workspace-heading-gap) + var(--workspace-subtitle-line) - 36px) / 2);
}
.brand-text {
  display: flex;
  flex-direction: column;
  min-width: 0;
  gap: var(--workspace-heading-gap);
}
.brand .name {
  color: #eef3fa;
  font-size: 17px;
  font-weight: 650;
  letter-spacing: -0.035em;
  line-height: var(--workspace-title-line);
}
.brand-description {
  color: var(--text-faint);
  font-size: 11px;
  font-weight: 400;
  letter-spacing: 0.06em;
  line-height: var(--workspace-subtitle-line);
  white-space: nowrap;
}
.nav {
  flex: 1;
  overflow: auto;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.nav-item {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  text-align: left;
  background: transparent;
  border: 1px solid transparent;
  padding: 10px;
  border-radius: 8px;
  color: var(--text-dim);
}
.nav-item:hover {
  background: var(--bg-elev-2);
  color: var(--text);
}
.nav-item.active {
  background: rgba(79, 140, 255, 0.15);
  color: #abcaff;
}
.ico {
  width: 16px;
  text-align: center;
}
.ico.swatch {
  width: 12px;
  height: 12px;
  border-radius: 3px;
  margin: 0 2px;
  flex-shrink: 0;
  display: inline-block;
}
.label {
  flex: 1;
  font-size: 13px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.count {
  font-size: 11px;
  color: var(--text-faint);
  width: 24px;
  flex-shrink: 0;
  text-align: center;
  font-variant-numeric: tabular-nums;
}
.section-title {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 26px 11px 6px;
  font-size: 11px;
  text-transform: uppercase;
  letter-spacing: 0.05em;
  color: var(--text-faint);
}
.section-title > button { display: grid; place-items: center; width: 24px; height: 24px; padding: 0; flex-shrink: 0; }
.group-form { display: flex; flex-direction: column; gap: 8px; padding: 8px; border: 1px solid var(--border); border-radius: 8px; background: var(--bg); }
.group-form input { width: 100%; min-width: 0; }
.group-form-actions { display: flex; justify-content: flex-end; gap: 4px; }
.group-form-actions button { padding: 5px 8px; font-size: 12px; }
.group-error { margin: 0; color: var(--red); font-size: 12px; line-height: 1.5; overflow-wrap: anywhere; }
.footer {
  padding-top: 10px;
  border-top: 1px solid var(--border);
}
.footer-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.footer button {
  text-align: left;
  justify-content: flex-start;
  flex: 1;
}
.footer .update-link { display: flex; align-items: center; gap: 8px; width: 100%; padding: 10px; margin-bottom: 8px; border: 1px solid var(--border); background: var(--bg); color: var(--text-dim); border-radius: 8px; }
.footer .update-link.ready { color: var(--accent); border-color: var(--accent); background: color-mix(in srgb, var(--accent) 8%, var(--bg)); }
.footer .update-link.check-failed { color: var(--text-dim); border-color: var(--border); background: transparent; }
.footer .update-link.failed { color: var(--red); border-color: var(--red); }
.update-link strong { display: block; font-size: 12px; font-weight: 500; line-height: 1.5; }.update-link small { display: block; font-size: 11px; margin-top: 3px; color: var(--text-faint); }
.update-link:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.footer .github-link { display: inline-flex; align-items: center; gap: 6px; flex: 0 0 auto; margin-left: auto; border: 0; background: transparent; padding: 6px 4px; border-radius: 6px; color: var(--text-dim); text-decoration: none; white-space: nowrap; }
.footer .github-link:hover { background: var(--bg-elev-2); color: var(--text); }
.github-link:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.settings-link { display: flex; align-items: center; gap: 10px; }
@media (max-width: 1000px) {
  .sidebar { width: 180px; padding-inline: 8px; }
  .brand { gap: 8px; }
}
@media (max-width: 600px) {
  .sidebar { width: 144px; }
  .brand { padding-inline: 3px; gap: 7px; }
  .brand .logo { width: 30px; height: 30px; margin-top: calc((var(--workspace-title-line) + var(--workspace-heading-gap) + var(--workspace-subtitle-line) - 30px) / 2); }
  .brand .name { font-size: 16px; }
  .brand-description { font-size: 10px; letter-spacing: 0.025em; }
  .nav-item { gap: 7px; padding-inline: 7px; }
  .section-title { padding-inline: 8px; }
  .footer-row { flex-wrap: wrap; }
}
.version {
  flex-shrink: 0;
  font-size: 11px;
  color: var(--text-faint);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}
</style>
