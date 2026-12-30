<script setup lang="ts">
import { computed } from 'vue'
import { tr } from '@/i18n'
import type { ReleaseCandidate } from '@/types'
import { releaseCheckPresentation } from '@/utils/releaseIssues'
import CopyErrorButton from './CopyErrorButton.vue'

const props = defineProps<{
  candidate: ReleaseCandidate
  project: string
  branch: string
  tags: string[]
  remaining: number
  busy: boolean
  deliveryMissing: boolean
}>()
const sync = computed(() => props.candidate.sync!)
const resolution = computed(() => sync.value.resolution!)
const generic = computed(() => !!(resolution.value.aiBlocks || resolution.value.ruleBlocks))
const checks = computed(() => props.candidate.checkResults.filter(check => check.id.startsWith('rundock:merge-')
  || (generic.value && check.id.startsWith('target:'))))
const failed = computed(() => !props.busy && !props.candidate.accepted)
const heading = computed(() => {
  if (props.busy) return tr('正在验证合并结果')
  if (failed.value) return tr('合并验证未通过，已暂停发布')
  if (props.candidate.checksSkipped) return tr('已在副本中整理页面，未运行项目测试')
  return props.deliveryMissing ? tr('合并验证通过，待配置 GitHub 交付') : tr('合并验证通过，等待确认')
})
const description = computed(() => tr('已在副本中合并远端的 {0} 次提交，本地分支保持不变。', [sync.value.behind]))
// Keep diagnostics useful without copying file contents, full logs or credentials.
const diagnostic = computed(() => [
  props.project, props.branch, ...props.tags, heading.value,
  'Local ' + sync.value.localHead, 'Remote ' + sync.value.remoteHead,
  ...resolution.value.conflicts,
  ...(resolution.value.pages ?? []).map(page => page.path + ' · ' + tr('已去除 {0} 个重复 ID，保留 {1} 个唯一 ID。', [page.duplicateIds, page.uniqueIds])),
  ...props.candidate.checkResults.filter(check => check.required && check.status !== 'passed')
    .map(check => [check.name, tr(releaseCheckPresentation(check).label), check.reason].filter(Boolean).join(' · ')),
].join('\n'))
</script>

<template>
  <section class="release-resolution" :class="{ failed }" aria-live="polite">
    <strong>{{ heading }}</strong>
    <span v-if="generic">{{ tr('已在副本中合并 {0} 个文件。规则处理 {1} 处，本机 AI 辅助 {2} 处。', [resolution.conflicts.length, resolution.ruleBlocks || 0, resolution.aiBlocks || 0]) }}</span>
    <span v-else-if="resolution.conflicts.length">{{ tr('{0} 个文件有冲突，副本中的冲突部分采用本地新版。', [resolution.conflicts.length]) }}</span>
    <span v-for="page in resolution.pages" :key="page.path">
      <code>{{ page.path.split('/').pop() }}</code>
      {{ tr('已去除 {0} 个重复 ID，保留 {1} 个唯一 ID。', [page.duplicateIds, page.uniqueIds]) }}
    </span>
    <ul v-if="checks.length">
      <li v-for="check in checks" :key="check.id" :class="check.status">
        <span>{{ check.name }}</span>
        <span>{{ check.status === 'passed' && check.reason && check.id !== 'rundock:merge-build' ? check.reason : tr(releaseCheckPresentation(check).label) }}</span>
        <small v-if="check.reason && ['failed', 'unverified', 'blocked'].includes(check.status)">{{ check.reason }}</small>
      </li>
    </ul>
    <p>{{ description }} {{ tr('选入 {0} 项改动，{1} 项留在本机。尚未发布。', [candidate.selectedPaths.length, remaining]) }}</p>
    <details>
      <summary>{{ tr('查看合并详情') }}</summary>
      <code v-for="path in resolution.conflicts" :key="path">{{ path }}</code>
      <code v-for="page in resolution.pages" :key="page.path">{{ page.path }}</code>
    </details>
    <CopyErrorButton v-if="failed" :text="diagnostic" />
  </section>
</template>

<style scoped>
.release-resolution { display: grid; gap: 6px; margin-top: 12px; padding: 13px 15px; font-size: 13px; line-height: 1.55; border: 1px solid var(--border); border-radius: 10px; background: var(--surface); overflow-wrap: anywhere; }
strong { font-size: 14px; }
ul { list-style: none; padding: 7px 0; border-block: 1px solid var(--border); margin: 3px 0; }
li { display: flex; justify-content: space-between; flex-wrap: wrap; gap: 2px 12px; padding: 2px 0; }
.passed span:last-child { color: var(--green); }
.failed strong, li.failed span:last-of-type, .blocked span:last-of-type, .unverified span:last-of-type { color: var(--red); }
li small { flex-basis: 100%; color: var(--text-dim); font-size: 12px; }
.running span:last-child, summary { color: var(--accent); }
p, .pending span:last-child { margin: 0; color: var(--text-dim); }
summary { cursor: pointer; width: fit-content; }
details code { display: block; font-size: 12px; }
</style>
