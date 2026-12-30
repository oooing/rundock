<script setup lang="ts">
import { tr } from '@/i18n'
import type { ReleaseMergeReview } from '@/types'

defineProps<{ review: ReleaseMergeReview; busy: boolean }>()
defineEmits<{ (event: 'approve'): void }>()
</script>

<template>
  <section class="merge-review" role="region" :aria-label="tr('合并预览')">
    <strong>{{ tr('发现 {0} 个文件冲突，可以在副本中尝试合并', [review.files.length]) }}</strong>
    <p>{{ tr('规则可处理 {0} 处，本机 AI 辅助判断 {1} 处。验证通过后仍需确认发布。', [review.ruleBlocks, review.aiBlocks]) }}</p>
    <p v-if="review.aiBlocks">
      {{ review.downloadBytes
        ? tr('需从 GitHub 和 Hugging Face 下载约 {0} MB 的本机 AI 组件。代码只在本机处理。', [Math.ceil(review.downloadBytes / 1000000)])
        : tr('使用已缓存的本机模型，冲突代码不会发送给 AI 服务。') }}
    </p>
    <p v-if="review.samples?.length">{{ tr('仅在测试期间复制本机样本，不会加入发布文件。') }}</p>
    <code v-for="name in review.samples" :key="name">{{ name }}</code>
    <details>
      <summary>{{ tr('查看冲突文件和检查命令') }}</summary>
      <code v-for="file in review.files" :key="file">{{ file }}</code>
      <code v-for="entry in review.python" :key="entry">{{ entry }}</code>
      <code v-for="(command, index) in review.commands" :key="index">{{ command }}</code>
    </details>
    <div class="merge-approve">
      <span>{{ tr('会在本机运行项目脚本，请仅验证可信项目。') }}</span>
      <button class="primary" type="button" :disabled="busy" @click="$emit('approve')">
        {{ review.downloadBytes ? tr('下载并合并验证') : tr('合并并验证') }}
      </button>
    </div>
  </section>
</template>

<style scoped>
.merge-review {
  display: grid;
  gap: 8px;
  margin: 0 0 16px;
  padding: 16px;
  border: 1px solid var(--border);
  border-left: 3px solid var(--accent);
  border-radius: 10px;
  background: var(--bg);
  font-size: 13px;
  line-height: 1.55;
  overflow-wrap: anywhere;
}
.merge-review strong { font-size: 15px; }
p { margin: 0; }
summary { cursor: pointer; color: var(--accent); }
code { display: block; margin-top: 3px; font-size: 12px; }
.merge-approve { display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
.merge-approve span { color: var(--text-dim); }
button { min-height: 36px; }
</style>
