import { onScopeDispose, ref, shallowRef, watch } from 'vue'
import { api } from '@/api/http'
import { summarizeGit, type CardGitSummary } from '@/utils/cardGit'
import type { AppView } from '@/types'

// Reordering, status events and edits to labels don't change the checkout.
// Closing the release panel invalidates sibling cards in the same worktree too.
export function useCardGit(ready: () => boolean, apps: () => Pick<AppView, 'id' | 'cwd'>[]) {
  const gitSummaries = shallowRef<Record<string, CardGitSummary>>({})
  const revision = ref(0)
  const projects = () => JSON.stringify(apps().map(a => [a.id, a.cwd]).sort())
  let roots = new Map<string, string>()

  const pending = new Set<string>()
  let active: AbortController | undefined

  function cancel() {
    active?.abort()
    active = undefined
    pending.clear()
  }
  onScopeDispose(cancel)

  async function readPending() {
    if (active || !pending.size) return
    const controller = new AbortController()
    active = controller
    const batch = new Set(pending)
    pending.clear()
    const missing = new Set(batch)
    try {
      for await (const group of api.gitSummaries([...batch], controller.signal)) {
        if (controller.signal.aborted) return
        const next = { ...gitSummaries.value }
        for (const [id, summary] of Object.entries(group)) {
          if (!batch.has(id)) continue
          next[id] = summarizeGit(summary)
          missing.delete(id)
        }
        gitSummaries.value = next
      }
    } catch {
      // An interrupted stream only verifies the groups already received.
    } finally {
      if (active === controller) {
        active = undefined
        if (missing.size) {
          const next = { ...gitSummaries.value }
          for (const id of missing) delete next[id]
          gitSummaries.value = next
        }
        void readPending()
      }
    }
  }

  watch([ready, projects, revision], ([connected, , version], previous) => {
    if (!connected) {
      cancel()
      return
    }
    const current = new Map(apps().map(a => [a.id, a.cwd]))
    const refreshAll = !previous?.[0] || version !== previous[2]
      || [...roots].some(([id, cwd]) => !current.has(id) || current.get(id) !== cwd)
    if (refreshAll) {
      cancel()
      gitSummaries.value = Object.fromEntries(Object.entries(gitSummaries.value)
        .filter(([id]) => current.has(id) && roots.get(id) === current.get(id)))
    }
    // Pure additions can wait for the current scan and share its next batch.
    for (const id of current.keys()) if (refreshAll || !roots.has(id)) pending.add(id)
    roots = current
    void readPending()
  }, { immediate: true })

  return { gitSummaries, refreshGit: () => { revision.value++ } }
}
