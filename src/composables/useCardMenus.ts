import { computed, nextTick, onBeforeUnmount, ref, watch, type ComputedRef } from 'vue'
import type { AppView } from '@/types'

export function useCardMenus(a: ComputedRef<AppView>) {
  // 当前展开切换菜单的 service id（null = 无）
  const roleMenuOpen = ref<string | null>(null)
  const roleMenuStyle = ref<Record<string, string>>({})
  const cardElement = ref<HTMLElement | null>(null)
  const manageDetails = ref<HTMLDetailsElement | null>(null)
  const manageSummary = ref<HTMLElement | null>(null)
  type CopyTarget = 'startup' | 'directory'
  type CopyState = 'idle' | 'copying' | 'copied' | 'failed'
  const pathCopyState = ref<Record<CopyTarget, CopyState>>({ startup: 'idle', directory: 'idle' })
  const manualPath = ref<HTMLTextAreaElement | null>(null)
  const manualDirectoryPath = ref<HTMLTextAreaElement | null>(null)
  const pathCopyRevision = { startup: 0, directory: 0 }
  const projectDirectory = computed(() => {
    if (a.value.cwd) return a.value.cwd
    // Match open-dir's fallback to the startup script's parent directory.
    const script = a.value.entryScript || ''
    const separator = Math.max(script.lastIndexOf('/'), script.lastIndexOf('\\'))
    if (separator < 0) return ''
    if (separator === 0 || (separator === 2 && script[1] === ':')) return script.slice(0, separator + 1)
    return script.slice(0, separator)
  })

  function resetPathCopy() {
    for (const target of ['startup', 'directory'] as const) {
      pathCopyRevision[target]++
      pathCopyState.value[target] = 'idle'
    }
  }
  watch([() => a.value.entryScript, () => a.value.cwd], resetPathCopy)

  async function copyPath(target: CopyTarget) {
    const path = target === 'directory' ? projectDirectory.value : a.value.entryScript
    if (!path || pathCopyState.value[target] === 'copying') return
    const revision = ++pathCopyRevision[target]
    pathCopyState.value[target] = 'copying'
    try {
      await navigator.clipboard.writeText(path)
      if (revision === pathCopyRevision[target]) pathCopyState.value[target] = 'copied'
    } catch {
      if (revision !== pathCopyRevision[target]) return
      pathCopyState.value[target] = 'failed'
      await nextTick()
      if (revision === pathCopyRevision[target]) {
        const field = target === 'directory' ? manualDirectoryPath.value : manualPath.value
        field?.focus()
        field?.select()
      }
    }
  }

  const colorMenuOpen = ref(false)
  let roleTrigger: HTMLButtonElement | null = null

  async function toggleRoleMenu(svcId: string, event: MouseEvent) {
    const opening = roleMenuOpen.value !== svcId
    closeMenus()
    if (!opening) return
    roleTrigger = event.currentTarget as HTMLButtonElement
    const anchor = roleTrigger.getBoundingClientRect()
    roleMenuStyle.value = { left: `${anchor.left}px`, top: `${anchor.bottom + 5}px` }
    roleMenuOpen.value = svcId
    listen()
    await nextTick()
    if (roleMenuOpen.value !== svcId) return
    const menu = cardElement.value?.querySelector<HTMLElement>('.role-menu')
    if (menu) {
      const bounds = menu.getBoundingClientRect()
      roleMenuStyle.value = {
        left: `${Math.max(8, Math.min(anchor.left, document.documentElement.clientWidth - bounds.width - 8))}px`,
        top: `${Math.max(8, anchor.bottom + 5 + bounds.height <= window.innerHeight - 8 ? anchor.bottom + 5 : anchor.top - bounds.height - 5)}px`,
      }
      menu.querySelector<HTMLButtonElement>('button')?.focus({ preventScroll: true })
    }
  }

  function closeMenus(restoreFocus = false) {
    const wasRoleOpen = !!roleMenuOpen.value
    const wasManageOpen = !!manageDetails.value?.open
    unlisten()
    roleMenuOpen.value = null
    colorMenuOpen.value = false
    if (manageDetails.value) manageDetails.value.open = false
    if (restoreFocus) {
      if (wasRoleOpen) roleTrigger?.focus()
      else if (wasManageOpen) manageSummary.value?.focus()
    }
    roleTrigger = null
  }
  function onEscape(event: KeyboardEvent) {
    if (event.key !== 'Escape' || (!roleMenuOpen.value && !manageDetails.value?.open)) return
    event.preventDefault()
    event.stopPropagation()
    closeMenus(true)
  }
  function onOutsidePointer(event: PointerEvent) {
    const target = event.target as Node
    if (roleMenuOpen.value && !cardElement.value?.querySelector('.role-menu')?.contains(target) && !roleTrigger?.contains(target)) closeMenus()
    if (manageDetails.value?.open && !manageDetails.value.contains(target)) closeMenus()
  }
  function onMenuFocusOut(event: FocusEvent) {
    const container = event.currentTarget as HTMLElement
    if (!event.relatedTarget || container.contains(event.relatedTarget as Node)) return
    closeMenus()
  }
  function onManageToggle() {
    const details = manageDetails.value
    if (!details?.open) {
      colorMenuOpen.value = false
      if (!roleMenuOpen.value) unlisten()
      resetPathCopy()
      return
    }
    roleMenuOpen.value = null
    roleTrigger = null
    listen()
    // The dashboard scrolls below a fixed header, which clips upward menus.
    const bounds = details.closest('.content')?.getBoundingClientRect()
    const trigger = details.getBoundingClientRect()
    const above = trigger.top - Math.max(0, bounds?.top ?? 0) - 12
    const below = Math.min(window.innerHeight, bounds?.bottom ?? window.innerHeight) - trigger.bottom - 12
    const openBelow = below > above
    details.classList.toggle('opens-below', openBelow)
    details.style.setProperty('--menu-space', `${Math.max(0, above, below)}px`)
  }
  function onPageScroll(event: Event) {
    const details = manageDetails.value
    if (details?.open) {
      const viewport = details.closest('.content')
      if (!viewport || event.target !== viewport) return
      // The browser can scroll a focused item into view before its click.
      // The menu moves with its card. Only dismiss it if clipped.
      const bounds = viewport.getBoundingClientRect()
      const trigger = details.getBoundingClientRect()
      const menu = details.querySelector('.manage-menu')?.getBoundingClientRect()
      if (!menu || Math.min(trigger.top, menu.top) < bounds.top || Math.max(trigger.bottom, menu.bottom) > bounds.bottom)
        closeMenus()
      return
    }
    if (roleMenuOpen.value && !cardElement.value?.querySelector('.role-menu')?.contains(event.target as Node)) closeMenus()
  }
  function onResize() { closeMenus() }

  // Only the open menu needs global events, regardless of the number of cards.
  function listen() {
    document.addEventListener('pointerdown', onOutsidePointer)
    document.addEventListener('scroll', onPageScroll, true)
    window.addEventListener('resize', onResize)
  }
  function unlisten() {
    document.removeEventListener('pointerdown', onOutsidePointer)
    document.removeEventListener('scroll', onPageScroll, true)
    window.removeEventListener('resize', onResize)
  }
  onBeforeUnmount(() => {
    unlisten()
    resetPathCopy()
  })

  watch(() => {
    const id = roleMenuOpen.value
    return !!id && !a.value.services?.some(service => service.id === id)
  }, missing => {
    if (missing) closeMenus()
  })

  return {
    cardElement, manageDetails, manageSummary, manualPath, manualDirectoryPath,
    projectDirectory, pathCopyState, copyPath, roleMenuOpen, roleMenuStyle, toggleRoleMenu,
    colorMenuOpen, closeMenus, onManageToggle, onEscape, onMenuFocusOut,
  }
}
