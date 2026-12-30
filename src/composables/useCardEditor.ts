import { computed, nextTick, reactive, ref, type ComputedRef } from 'vue'
import type { AppView } from '@/types'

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

export function useProjectNote(a: ComputedRef<AppView>) {
  const currentNote = computed(() => projectNotes[a.value.id] || '')
  return { currentNote, saveNote: (text: string) => saveProjectNote(a.value.id, text) }
}

export function useCardEditor(read: () => string, save: (text: string) => void, closeMenus: () => void) {
  const editing = ref(false)
  const draft = ref('')
  const input = ref<HTMLInputElement | null>(null)
  const button = ref<HTMLButtonElement | null>(null)

  async function start() {
    closeMenus()
    draft.value = read()
    editing.value = true
    await nextTick()
    input.value?.focus()
    input.value?.select()
  }

  async function finish(restoreFocus: boolean) {
    editing.value = false
    if (restoreFocus) {
      await nextTick()
      button.value?.focus()
    }
  }

  function commit(restoreFocus = false) {
    if (!editing.value) return
    save(draft.value.trim())
    return finish(restoreFocus)
  }

  function cancel() {
    draft.value = read()
    return finish(true)
  }
  return { editing, draft, input, button, start, commit, cancel }
}
