<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { api, type BranchSyncView } from '@/api/http'
import { tr } from '@/i18n'
import CopyErrorButton from './CopyErrorButton.vue'

const props = defineProps<{ appId: string; appName: string; target: { branch: string; remote: string; runId?: string; undo?: string } }>()
const emit = defineEmits<{ close: []; done: [backup?: string] }>()
const dialog = ref<HTMLDialogElement>()
const plan = ref<BranchSyncView>()
const checking = ref(false)
const applying = ref(false)
const error = ref('')
const controller = new AbortController()
const issues = computed(() => plan.value?.conflicts.filter(block => !block.resolution) ?? [])
const canSync = computed(() => !!plan.value?.token && !issues.value.length && !plan.value.ahead && plan.value.behind > 0)
const labels = computed(() => [...new Set(plan.value?.conflicts.flatMap(block => block.labels ?? []) ?? [])])
const hasCopies = computed(() => plan.value?.conflicts.some(block => block.resolution === 'copy'))
const help = computed(() => [
  tr('请在本地检查项目「{0}」的同步问题，保留双方功能并验证，不要推送或发布。', [props.appName]),
  props.target.remote + '/' + props.target.branch,
  error.value || (plan.value?.ahead ? tr('双方都有独立提交。') : tr('以下文件的修改需要合并。')),
  ...issues.value.map(block => block.path + ' L' + block.line),
].join('\n'))

async function compare() {
  if (props.target.undo) return
  checking.value = true
  plan.value = undefined
  error.value = ''
  try {
    plan.value = await api.syncBranch(props.appId, props.target, controller.signal)
  } catch (reason) {
    error.value = reason instanceof Error ? reason.message : String(reason)
  } finally {
    checking.value = false
  }
}
async function apply() {
  if (applying.value || (!props.target.undo && !canSync.value)) return
  applying.value = true
  try {
    const result = await api.syncBranch(props.appId, { ...props.target, confirm: plan.value?.token })
    if (props.target.undo ? !result.undone : !result.applied || !result.backup) {
      throw new Error(tr('同步结果待确认，请重新检查。'))
    }
    emit('done', props.target.undo ? undefined : result.backup)
  } catch (reason) {
    plan.value = undefined
    error.value = reason instanceof Error ? reason.message : String(reason)
  } finally {
    applying.value = false
  }
}
onMounted(() => {
  dialog.value?.showModal()
  void compare()
})
onBeforeUnmount(() => {
  controller.abort()
  dialog.value?.close()
})
</script>

<template>
  <dialog ref="dialog" aria-labelledby="branch-title" @cancel.prevent="!applying && emit('close')">
    <header>
      <h2 id="branch-title">{{ target.undo ? tr('撤销本次同步') : tr('同步代码') }}</h2>
      <code>{{ appName }} · {{ target.branch }}</code>
    </header>
    <main>
      <p v-if="checking" role="status">{{ tr('正在比较远端和本地文件，尚未修改项目…') }}</p>
      <p v-else-if="error" class="warning" role="alert">{{ error }}</p>
      <p v-else-if="target.undo">{{ tr('将恢复同步前的本地文件和分支位置。远端不受影响。若检测到新的修改，将停止撤销。') }}</p>
      <template v-else-if="plan">
        <p v-if="!plan.behind" role="status">{{ tr('当前分支已包含远端的所有提交。') }}</p>
        <template v-else>
          <strong v-if="!canSync" class="warning">{{ tr('已暂停同步，项目文件保持原样') }}</strong>
          <strong v-else>{{ tr('可以合并，保留两边的改动') }}</strong>
          <p>{{ tr('远端新增 {0} 次提交，本地有 {1} 个文件尚未提交。', [plan.behind, plan.localFiles]) }}</p>
          <p v-if="plan.ahead">{{ tr('本地也有新提交，需要先合并两边的提交记录。') }}</p>
          <p v-else-if="issues.length">{{ tr('有 {0} 处修改无法判断该保留哪一方。请复制问题交给开发者或 AI 处理，完成后重新检查。', [issues.length]) }}</p>
          <template v-else-if="plan.conflicts.length">
            <p>{{ tr('已在预览中处理全部 {0} 处冲突。', [plan.conflicts.length]) }}</p>
            <p v-if="labels.length">{{ tr('同时保留「{0}」。', [labels.join('」「')]) }}</p>
            <p v-if="hasCopies">{{ tr('生成的文档副本与同源文件保持一致。') }}</p>
          </template>
          <details v-if="issues.length">
            <summary>{{ tr('查看需要处理的文件') }}</summary>
            <ul><li v-for="file in new Set(issues.map(item => item.path))" :key="file"><code>{{ file }}</code></li></ul>
          </details>
          <details v-if="plan.remoteFiles.length">
            <summary>{{ tr('查看远端改动的 {0} 个文件', [plan.remoteFiles.length]) }}</summary>
            <ul><li v-for="file in plan.remoteFiles" :key="file"><code>{{ file }}</code></li></ul>
          </details>
        </template>
      </template>
    </main>
    <footer>
      <div v-if="canSync" role="status">{{ tr('同步前保存已跟踪文件快照。不会提交、上传或发布。') }}</div>
      <CopyErrorButton v-if="error || (plan?.behind && !canSync)" :text="help" />
      <button type="button" :disabled="applying" @click="emit('close')">{{ tr('取消') }}</button>
      <button v-if="target.undo && !error" type="button" class="primary" :disabled="applying" @click="apply">
        {{ applying ? tr('正在撤销…') : tr('确认撤销') }}
      </button>
      <button v-else-if="canSync" type="button" class="primary" :disabled="applying" @click="apply">
        {{ applying ? tr('正在同步…') : tr('一键同步') }}
      </button>
      <button v-else-if="plan && !plan.behind" type="button" class="primary" @click="emit('done')">{{ tr('返回检查') }}</button>
      <button v-else-if="!checking && !target.undo" type="button" class="primary" @click="compare">{{ tr('重新检查') }}</button>
    </footer>
  </dialog>
</template>

<style scoped>
dialog { width: min(590px, 94vw); max-height: 86vh; padding: 0; border: 1px solid var(--border); border-radius: 14px; color: var(--text); background: var(--bg-elev); box-shadow: 0 20px 65px #0006; }
dialog[open] { display: flex; flex-direction: column; }
dialog::backdrop { background: #05080db5; }
header, footer { display: flex; align-items: center; gap: 10px; padding: 16px 20px; flex-wrap: wrap; }
header { border-bottom: 1px solid var(--border); }
h2 { margin: 0; font-size: 18px; }
header code { color: var(--text-dim); }
main { padding: 20px; overflow: auto; overscroll-behavior: contain; line-height: 1.6; font-size: 14px; }
code, main { overflow-wrap: anywhere; }
details { margin: 10px 0 16px; }
summary { color: #99bfff; cursor: pointer; }
ul { max-height: 160px; overflow: auto; padding-left: 20px; font-size: 12px; }
p { margin: 0; white-space: pre-wrap; }
.warning, footer strong { color: var(--amber); }
strong { display: block; font-size: 16px; margin-bottom: 8px; }
p + p { margin-top: 8px; }
header code { font-size: 12px; }
footer { border-top: 1px solid var(--border); justify-content: flex-end; }
footer div[role="status"] { flex: 1 1 210px; font-size: 13px; color: var(--text-dim); }
footer button { min-height: 36px; }
</style>
