<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { tr } from '@/i18n'
import type { AppView } from '@/types'
import {
  MAX_QUICK_LINKS, linkIcons, normalizeExternalUrl, quickLinkIcon, quickLinksFor,
  saveQuickLinks, suggestLinkIcon, type LinkIcon, type QuickExternalLink,
} from '@/stores/quickLinks'
import UiIcon from './UiIcon.vue'

const props = defineProps<{ app: AppView; create: boolean; repoUrl?: string }>()
const emit = defineEmits<{ close: []; open: [url: string] }>()
const dialog = ref<HTMLDialogElement>()
const nameInput = ref<HTMLInputElement>()
const links = computed(() => quickLinksFor(props.app))
const editing = ref(props.create)
const editId = ref('')
const name = ref('')
const url = ref('')
const icon = ref<LinkIcon>()
const suggestion = computed(() => suggestLinkIcon(name.value, url.value))
const busy = ref(false)
const error = ref('')
const confirming = ref('')
const title = computed(() => !editing.value ? tr('管理链接') : editId.value ? tr('编辑链接') : tr('新建链接'))

onMounted(() => {
  dialog.value?.showModal()
  nameInput.value?.focus()
})

async function edit(item?: QuickExternalLink) {
  editId.value = item?.id ?? ''
  name.value = item?.name ?? ''
  url.value = item?.url ?? ''
  icon.value = item?.icon
  confirming.value = ''
  error.value = ''
  editing.value = true
  await nextTick()
  nameInput.value?.focus()
}

function back() {
  if (busy.value) return
  if (editing.value && !props.create) {
    editing.value = false
    error.value = ''
  } else {
    dialog.value?.close()
  }
}

async function save() {
  if (busy.value) return
  const address = normalizeExternalUrl(url.value)
  if (!address) {
    error.value = tr('请输入有效的 http/https 网址')
    return
  }
  if (links.value.some(item => item.id !== editId.value && item.url === address)
      || (props.repoUrl && normalizeExternalUrl(props.repoUrl) === address)) {
    error.value = tr('这个网址已在卡片上')
    return
  }
  const item: QuickExternalLink = {
    id: editId.value || crypto.randomUUID(),
    name: name.value.trim() || new URL(address).hostname.replace(/^www\./, ''),
    url: address,
  }
  if (icon.value) item.icon = icon.value
  busy.value = true
  try {
    await saveQuickLinks(props.app, current => editId.value
      ? current.map(link => link.id === editId.value ? item : link)
      : [...current, item])
    error.value = ''
    if (props.create) dialog.value?.close()
    else editing.value = false
  } catch {
    error.value = tr('链接未保存，请重试。')
  } finally {
    busy.value = false
  }
}

async function remove(id: string) {
  if (busy.value) return
  if (confirming.value !== id) {
    confirming.value = id
    return
  }
  busy.value = true
  try {
    await saveQuickLinks(props.app, current => current.filter(item => item.id !== id))
    error.value = ''
    confirming.value = ''
  } catch {
    error.value = tr('链接未删除，请重试。')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <dialog ref="dialog" :aria-label="title" @cancel.prevent="back" @close="emit('close')">
    <header>
      <h2>{{ title }}</h2>
      <span class="count">{{ links.length }} / {{ MAX_QUICK_LINKS }}</span>
      <button class="ghost icon" :aria-label="tr('关闭')" :disabled="busy" @click="dialog?.close()"><UiIcon name="close" /></button>
    </header>
    <form v-if="editing" @submit.prevent="save" @input="error = ''">
      <label>{{ tr('名称') }}
        <input ref="nameInput" v-model="name" maxlength="20" :placeholder="tr('例如，生产服')" />
      </label>
      <label>{{ tr('网址') }}
        <input v-model="url" inputmode="url" placeholder="https://" :aria-invalid="!!error" required />
      </label>
      <div class="icon-heading">
        <span>{{ tr('图标') }}</span>
        <button type="button" class="auto" :aria-pressed="!icon" @click="icon = undefined">
          <UiIcon v-if="!icon" name="check" :size="14" />{{ tr('自动匹配') }}
        </button>
      </div>
      <div class="icons" role="group" :aria-label="tr('图标')">
        <button v-for="(label, key) in linkIcons" :key="key" type="button"
          :aria-pressed="(icon ?? suggestion) === key" @click="icon = key">
          <UiIcon :name="key" :size="19" /><span>{{ tr(label) }}</span>
        </button>
      </div>
      <p v-if="error" role="alert">{{ error }}</p>
      <footer>
        <button type="button" class="ghost" :disabled="busy" @click="back">{{ tr('取消') }}</button>
        <button class="primary" :disabled="busy || !url.trim()">{{ tr('保存') }}</button>
      </footer>
    </form>
    <template v-else>
      <p v-if="!links.length">{{ tr('暂无自定义链接') }}</p>
      <div v-for="item in links" :key="item.id" class="row">
        <button class="ghost destination" :title="item.url" @click="emit('open', item.url)">
          <UiIcon :name="quickLinkIcon(item)" :size="18" />
          <span>{{ item.name }}<small>{{ item.url }}</small></span>
        </button>
        <template v-if="confirming === item.id">
          <button class="ghost" :disabled="busy" @click="confirming = ''">{{ tr('取消') }}</button>
          <button class="danger" :disabled="busy" @click="remove(item.id)">{{ tr('确认删除') }}</button>
        </template>
        <template v-else>
          <button class="ghost icon" :disabled="busy" :title="tr('编辑链接')" :aria-label="tr('编辑链接「{0}」', [item.name])" @click="edit(item)"><UiIcon name="edit" /></button>
          <button class="ghost icon" :disabled="busy" :title="tr('删除链接')" :aria-label="tr('删除链接「{0}」', [item.name])" @click="remove(item.id)"><UiIcon name="trash" /></button>
        </template>
      </div>
      <p v-if="error" role="alert">{{ error }}</p>
      <footer>
        <span v-if="links.length >= MAX_QUICK_LINKS">{{ tr('最多添加 {0} 个链接', [MAX_QUICK_LINKS]) }}</span>
        <button v-else class="primary" :disabled="busy" @click="edit()"><UiIcon name="plus" :size="14" />{{ tr('新建链接') }}</button>
      </footer>
    </template>
  </dialog>
</template>

<style scoped>
dialog {
  width: min(420px, calc(100vw - 32px));
  max-height: calc(100dvh - 40px);
  margin: auto;
  padding: 20px 22px;
  border: 1px solid var(--border);
  border-radius: 14px;
  background: var(--bg-elev);
  box-shadow: 0 18px 60px #0006;
  color: var(--text);
  font-size: 13px;
}
dialog::backdrop { background: rgb(0 0 0 / 54%); }
header, footer, .row, .icon-heading, button { display: flex; align-items: center; gap: 8px; }
header { margin-bottom: 18px; }
h2 { margin: 0; font-size: 17px; }
.count { font-size: 12px; font-variant-numeric: tabular-nums; color: var(--text-faint); }
header button, .auto { margin-left: auto; }
label { display: grid; gap: 7px; margin-bottom: 14px; }
input { width: 100%; min-width: 0; height: 36px; }
.auto { padding: 4px 6px; color: var(--text-dim); font-size: 12px; gap: 4px; border-color: transparent; background: none; }
.auto[aria-pressed=true] { color: #91baff; }
.icons { display: grid; grid-template-columns: repeat(5, minmax(0, 1fr)); gap: 6px; margin-top: 8px; }
.icons button { flex-direction: column; gap: 5px; padding: 9px 1px 7px; font-size: 11px; color: var(--text-dim); background: var(--bg); }
.icons button[aria-pressed=true] { color: #b5d1ff; border-color: var(--accent); background: #233552; }
.row { gap: 4px; border-top: 1px solid var(--border); padding: 8px 0; }
.row button { flex-shrink: 0; }
.row .destination { flex: 1; min-width: 0; gap: 12px; text-align: left; padding: 6px 4px; }
.destination span, small { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
small { margin-top: 4px; color: var(--text-faint); font-size: 11px; }
footer { justify-content: flex-end; gap: 10px; margin-top: 20px; }
footer button { min-height: 34px; padding-inline: 17px; }
footer span, p { color: var(--text-dim); }
p[role=alert] { color: var(--red); }
</style>
