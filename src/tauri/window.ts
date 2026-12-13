// Tauri 窗口/事件能力封装。集中隔离平台差异：
// - 打包后（Tauri 壳）：真实调用 @tauri-apps/api
// - 开发模式（vite dev，无壳）：降级为 no-op / 浏览器行为，避免 import 失败
//
// 全项目首次引入 @tauri-apps/api，统一从此文件导出，其它地方不直接 import。

import { getCurrentWindow } from '@tauri-apps/api/window'
import { listen, type UnlistenFn } from '@tauri-apps/api/event'
import { invoke } from '@tauri-apps/api/core'
import { getVersion } from '@tauri-apps/api/app'
import pkg from '../../package.json'
import { open } from '@tauri-apps/plugin-shell'
import type { Locale } from '@/i18n'

export type FileDragDropEvent =
  | { type: 'enter'; paths: string[] }
  | { type: 'over' }
  | { type: 'drop'; paths: string[] }
  | { type: 'leave' }

/** 是否看起来运行在 Tauri 壳内。只用于 UI 提示，不再作为调用 Tauri API 的硬门禁。 */
export const isTauri =
  !!(window as any).__TAURI_INTERNALS__ ||
  !!(window as any).__TAURI__ ||
  window.location.protocol === 'tauri:' ||
  window.location.hostname === 'tauri.localhost'

/** 隐藏主窗口（最小化到托盘）。非 Tauri 环境为 no-op。 */
export async function hideMainWindow(): Promise<void> {
  await getCurrentWindow().hide().catch(() => {})
}

/** 显示并聚焦主窗口。非 Tauri 环境为 no-op。 */
export async function showMainWindow(): Promise<void> {
  const w = getCurrentWindow()
  await w.unminimize().catch(() => {})
  await w.show().catch(() => {})
  await w.setFocus().catch(() => {})
}

/** 退出桌面壳；保留项目时让后台继续托管，重开窗口可继续管理。 */
export async function quitApp(keepProjects: boolean): Promise<void> {
  await invoke('quit_app', { keepProjects })
}

/** 应用版本号。Tauri 中读取打包版本；开发浏览器中回退到 package.json。 */
export async function getAppVersion(): Promise<string> {
  return getVersion().catch(() => pkg.version)
}

/** Open the project repository in the desktop's default browser. */
export async function openProjectGitHub(): Promise<void> {
  await open('https://github.com/oooing/rundock')
}

export async function openProjectReleases(): Promise<void> {
  await open('https://github.com/oooing/rundock/releases')
}

export async function recoverLegacyLinks(): Promise<string | null> {
  if (!isTauri) return null
  return invoke('recover_legacy_links')
}

/** Open a user-configured or repository http/https URL in the system browser. */
export async function openExternalURL(url: string): Promise<void> {
  const trimmed = url.trim()
  let parsed: URL
  try {
    parsed = new URL(trimmed)
  } catch {
    throw new Error('Invalid URL')
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    throw new Error('Unsupported URL protocol')
  }
  if (isTauri) {
    await open(parsed.toString())
    return
  }
  window.open(parsed.toString(), '_blank', 'noopener,noreferrer')
}

/** Native path chooser returns a real path, unlike a browser file input. */
export async function selectProjectPath(kind: 'script' | 'folder'): Promise<string | null> {
  return invoke('select_project_path', { kind })
}

/** Read the OS display language, independent of browser language or regional formats. */
export async function getSystemLocale(): Promise<string | null> {
  if (!isTauri) return null
  return invoke<string | null>('system_locale')
}

/** Sync native window/tray labels without restarting the app or its projects. */
export async function setNativeLanguage(locale: Locale): Promise<void> {
  if (!isTauri) return
  await invoke('set_ui_language', { locale }).catch((error) => {
    console.warn('Could not update native language:', error)
  })
}

/**
 * 监听后端 emit 的事件，返回卸载函数。非 Tauri 环境返回 no-op。
 * 用于 close-requested（点 X）和 tray-quit-requested（托盘右键退出）。
 */
export async function onTauriEvent<T = unknown>(
  name: string,
  handler: (payload: T) => void,
): Promise<UnlistenFn | null> {
  return listen<T>(name, (e) => handler(e.payload)).catch(() => null)
}

/** 监听 Tauri 原生文件拖放；桌面端开启 dragDropEnabled 后不会触发浏览器 DOM file drop。 */
export async function onFileDragDrop(
  handler: (event: FileDragDropEvent) => void,
): Promise<UnlistenFn | null> {
  if (!isTauri) return null
  return getCurrentWindow()
    .onDragDropEvent((event) => handler(event.payload as FileDragDropEvent))
    .catch(() => null)
}
