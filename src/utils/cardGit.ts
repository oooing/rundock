export interface CardGitSnapshot {
  latestTag: string
  currentVersions?: Record<string, string>
  dirtyCount: number
  remoteUrl: string
}

export interface CardGitSummary {
  version: string
  dirtyCount: number
  repoUrl: string
  repoLabel: string
}

export function parseGitRemoteWebUrl(remoteUrl?: string | null): { url: string; label: string } {
  const raw = (remoteUrl || '').trim()
  if (!raw) return { url: '', label: '' }

  let host = ''
  let path = ''

  const scpMatch = raw.match(/^(?:[^@]+@)?([a-zA-Z0-9.-]+):(.+)$/)
  if (scpMatch && !raw.includes('://')) {
    host = scpMatch[1].toLowerCase()
    path = scpMatch[2]
  } else {
    try {
      const parsed = new URL(raw)
      if (!['http:', 'https:', 'ssh:', 'git:'].includes(parsed.protocol)) return { url: '', label: '' }
      host = parsed.hostname.toLowerCase()
      path = parsed.pathname.replace(/^\/+/, '')
    } catch {
      return { url: '', label: '' }
    }
  }

  path = path.replace(/\.git$/i, '').replace(/\/+$/, '')
  if (!host || !path || !path.includes('/')) return { url: '', label: '' }

  const url = `https://${host}/${path}`
  if (host === 'github.com' || host.endsWith('.github.com')) return { url, label: 'GitHub 仓库' }
  if (host === 'gitlab.com' || host.includes('gitlab')) return { url, label: 'GitLab 仓库' }
  if (host === 'gitee.com') return { url, label: 'Gitee 仓库' }
  return { url, label: '代码仓库' }
}

function formatVersion(raw?: string | null): string {
  const text = (raw || '').trim()
  if (!text) return ''
  // Multi-version tag like web/v2.1.0 -> v2.1.0
  const tail = text.includes('/') ? text.slice(text.lastIndexOf('/') + 1) : text
  if (/^\d+\.\d+/.test(tail)) return `v${tail}`
  return tail
}

export function summarizeGit(pf: CardGitSnapshot): CardGitSummary {
  const firstCurrent = Object.values(pf.currentVersions || {}).find(v => typeof v === 'string' && v.trim())
  const version = formatVersion(pf.latestTag) || formatVersion(firstCurrent)
  const repo = parseGitRemoteWebUrl(pf.remoteUrl)
  return {
    version,
    dirtyCount: pf.dirtyCount,
    repoUrl: repo.url,
    repoLabel: repo.label,
  }
}
