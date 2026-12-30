import { reactive } from 'vue'
import { api } from '@/api/http'
import type { AppView } from '@/types'

export const MAX_QUICK_LINKS = 3
export const linkIcons = {
  globe: '生产服',
  flask: '测试服',
  grid: '管理后台',
  book: '文档',
  code: 'API',
  activity: '监控',
  database: '数据库',
  server: '服务器',
  github: 'GitHub',
  link: '通用',
} as const
export type LinkIcon = keyof typeof linkIcons

export interface QuickExternalLink {
  id: string
  name: string
  url: string
  icon?: LinkIcon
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

// Only infer a visual hint. Never visit a target or send a link to a remote service.
const iconRules: [LinkIcon, RegExp][] = [
  ['book', /文档|手册|指南|教程|知识库|帮助|\b(docs?|documentation|wiki|guide|help|manual|readme|notion)\b/i],
  ['activity', /监控|告警|状态页|日志|指标|\b(metrics|monitoring|monitor|status|grafana|sentry|logs?|prometheus)\b/i],
  ['grid', /后台|管理端|控制台|仪表盘|管理面板|\b(admin|dashboard|console|panel|cms|manage|management)\b/i],
  ['database', /数据库|数据源|\b(db|database|mysql|postgres|redis|mongo(db)?|phpmyadmin)\b/i],
  ['code', /接口|\b(api|swagger|openapi|postman|graphql)\b/i],
  ['flask', /测试|预发|开发环境|开发服|体验服|沙盒|预览|\b(dev|test|testing|stage|staging|uat|qa|sandbox|preview|demo)\b/i],
  ['globe', /生产|正式|线上|官网|网站|首页|主页|前台|\b(prod|production|live|www|home|homepage|website)\b/i],
  ['server', /服务器|主机|后端|运维|\b(host|server|backend|nas|ssh)\b/i],
  ['github', /\bgithub\b/i],
]

function matchIcon(text: string) {
  const words = text.replace(/_/g, ' ')
  return iconRules.find(([, pattern]) => pattern.test(words))?.[0]
}

export function suggestLinkIcon(name: string, url: string): LinkIcon {
  const named = matchIcon(name)
  if (named) return named
  const normalized = normalizeExternalUrl(url)
  if (!normalized) return 'link'
  const { hostname, pathname } = new URL(normalized)
  if (hostname === 'github.com' || hostname.endsWith('.github.com')) return 'github'
  // Ignore query strings and fragments. GitHub branding requires a matching host.
  const hint = matchIcon(pathname) || matchIcon(hostname)
  return hint && hint !== 'github' ? hint : 'link'
}

export function quickLinkIcon(link: QuickExternalLink): LinkIcon {
  return link.icon ?? suggestLinkIcon(link.name, link.url)
}

function parseLinks(value: unknown): QuickExternalLink[] {
  if (!Array.isArray(value)) throw new Error('Invalid quick link list')
  return value.map(item => {
    const name = typeof item?.name === 'string' ? item.name.trim() : ''
    const url = typeof item?.url === 'string' ? normalizeExternalUrl(item.url) : ''
    if (!name || !url || typeof item.id !== 'string' || !item.id) throw new Error('Invalid quick link')
    const link: QuickExternalLink = { id: item.id, name, url }
    if (typeof item.icon === 'string' && Object.prototype.hasOwnProperty.call(linkIcons, item.icon)) link.icon = item.icon
    return link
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
  const current = quickLinksFor(project)
  const next = change(current)
  // Preserve older lists above the new limit. Edits and deletions stay possible.
  if (next.length > MAX_QUICK_LINKS && next.length > current.length) throw new Error('Quick link limit reached')
  // An empty array is intentional. It prevents an old WebView copy from
  // bringing back the last deleted link on the next launch.
  await api.setSettings({ [prefix + key]: JSON.stringify(next) })
  links.set(key, next)
}
