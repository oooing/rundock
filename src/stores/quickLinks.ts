import { reactive } from 'vue'
import { api } from '@/api/http'
import type { AppView } from '@/types'

export interface QuickExternalLink {
  id: string
  name: string
  url: string
}

const legacyKey = 'rundock.ui.quickLinks'
const prefix = legacyKey + '.'
const migrationKey = 'rundock.migrations.quickLinks.v1'
type Project = Pick<AppView, 'id' | 'entryScript'>
const links = reactive(new Map<string, QuickExternalLink[]>())
const unreadable = new Set<string>()
let loading: Promise<boolean> | undefined
let retryLoad: (() => Promise<boolean>) | undefined

// Removing and re-adding an app assigns a new id. Import supplies an absolute,
// cleaned path. Keep different launch files (even in the same folder) separate.
function projectKey(project: Project): string {
  const path = project.entryScript?.replace(/\\/g, '/') ?? ''
  if (/^(?:[a-z]:\/|\/\/[^/]+\/)/i.test(path)) return 'file:' + path.toLowerCase()
  if (path.startsWith('/')) return 'file:' + path
  return project.id
}

export function normalizeExternalUrl(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return ''
  const withScheme = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(trimmed) ? trimmed : `https://${trimmed}`
  try {
    const parsed = new URL(withScheme)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return ''
    if (!parsed.hostname) return ''
    return parsed.toString()
  } catch {
    return ''
  }
}

function parseLinks(value: unknown): QuickExternalLink[] {
  if (!Array.isArray(value)) throw new Error('Invalid quick link list')
  return value.map(item => {
    const name = typeof item?.name === 'string' ? item.name.trim() : ''
    const url = typeof item?.url === 'string' ? normalizeExternalUrl(item.url) : ''
    if (!name || !url || typeof item.id !== 'string' || !item.id) throw new Error('Invalid quick link')
    return { id: item.id, name, url }
  })
}

function parseLegacy(raw: string | null): Record<string, unknown> | null {
  try {
    const value = raw && JSON.parse(raw)
    if (value && typeof value === 'object' && !Array.isArray(value)) return value
  } catch {
    // Try the desktop recovery path for invalid or missing WebView data.
  }
  return null
}

async function restoreLinks(projects: Project[], recover?: () => Promise<string | null>) {
  const settings = await api.getSettings()
  links.clear()
  unreadable.clear()
  for (const [key, value] of Object.entries(settings)) {
    if (!key.startsWith(prefix)) continue
    const id = key.slice(prefix.length)
    try {
      links.set(id, parseLinks(JSON.parse(value)))
    } catch {
      unreadable.add(id)
    }
  }

  let legacy: Record<string, unknown> | null = null
  const pending = !settings[migrationKey] && projects.some(project =>
    !links.has(projectKey(project)) && !links.has(project.id))
  let recoveryFailed = false
  if (pending) {
    try {
      const raw = window.localStorage.getItem(legacyKey)
      legacy = parseLegacy(raw)
      recoveryFailed = raw !== null && !legacy
    } catch {
      recoveryFailed = true
    }
    if (!legacy && recover) {
      const recovered = await recover()
      if (recovered !== null) {
        legacy = parseLegacy(recovered)
        recoveryFailed = !legacy
      }
    }
  }

  // Priority: path record (including []), old database id, WebView snapshot.
  // Never infer ownership from names, remote URLs or neighbouring folders.
  const migration: Record<string, string> = {}
  for (const project of projects) {
    const { id } = project
    const key = projectKey(project)
    if (links.has(key) || unreadable.has(key)) continue
    if (unreadable.has(id)) {
      unreadable.add(key)
      continue
    }
    let items = links.get(id)
    if (!items && legacy && Object.prototype.hasOwnProperty.call(legacy, id)) {
      try {
        items = parseLinks(legacy[id])
      } catch {
        unreadable.add(key)
        continue
      }
    }
    if (items) {
      migration[prefix + key] = JSON.stringify(items)
      links.set(key, items)
    } else if (recoveryFailed) {
      // An unreadable old list is different from a project with no links.
      unreadable.add(key)
    }
  }
  if (Object.keys(migration).length) await api.setSettings(migration)
  // The settings API commits keys separately. Write the marker last so a
  // failed or interrupted migration is retried on the next launch.
  const complete = !unreadable.size && !recoveryFailed
  if (pending && complete && legacy) {
    await api.setSettings({ [migrationKey]: '1' })
  }
  return complete
}

export function loadQuickLinks(projects: Project[], recover?: () => Promise<string | null>) {
  if (!loading) {
    retryLoad = () => loadQuickLinks(projects, recover)
    loading = restoreLinks(projects, recover).catch(error => {
      loading = undefined
      throw error
    })
  }
  return loading
}

export function quickLinksFor(project: Project): readonly QuickExternalLink[] {
  return links.get(projectKey(project)) ?? []
}

export async function saveQuickLinks(project: Project, change: (current: readonly QuickExternalLink[]) => QuickExternalLink[]) {
  if (!retryLoad) throw new Error('Quick links have not loaded')
  await (loading ?? retryLoad())
  const key = projectKey(project)
  if (unreadable.has(key)) throw new Error('Cannot overwrite unreadable links')
  const next = change(quickLinksFor(project))
  // An empty array is intentional. It prevents an old WebView copy from
  // bringing back the last deleted link on the next launch.
  await api.setSettings({ [prefix + key]: JSON.stringify(next) })
  links.set(key, next)
}
