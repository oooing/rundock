import assert from 'node:assert/strict'
import test from 'node:test'
import { readFileSync } from 'node:fs'
import { parse, compileScript } from '@vue/compiler-sfc'
import ts from 'typescript'
import * as vue from 'vue'

function compile(source, modules = {}) {
  const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText
  const exports = {}
  new Function('exports', 'require', js)(exports, id => { assert.ok(id in modules, id); return modules[id] })
  return exports
}

test('failed card has a direct icon button for this project log, outside collapsed details', async () => {
  const documentBefore = globalThis.document, windowBefore = globalThis.window
  const navigatorBefore = Object.getOwnPropertyDescriptor(globalThis, 'navigator')
  const copiedPaths = [], openedFolders = []
  Object.defineProperty(globalThis, 'navigator', { configurable: true, value: { clipboard: {
    async writeText(value) { copiedPaths.push(value) },
  } } })
  const listeners = new Set()
  let scrollListener
  globalThis.document = {
    addEventListener(name, fn) { listeners.add(fn); if (name === 'scroll') scrollListener = fn },
    removeEventListener(name, fn) { listeners.delete(fn) },
  }
  globalThis.window = { ...globalThis.document, innerHeight: 800 }
  const calls = [], opened = []
  const read = path => readFileSync(new URL('../../' + path, import.meta.url), 'utf8')
  const common = {
    vue, '@/i18n': { tr: (text, values = []) => text.replace(/\{(\d+)\}/g, (_, index) => String(values[index])) },
    '@/stores/apps': { useAppsStore: () => ({ operationBusy: {}, load() {} }) },
    '@/api/http': { api: { startupIssue: async () => ({ code: 'port_in_use', ports: [3000], conflicts: [], canRecover: true }) } },
  }
  common['@/stores/appUpdate'] = compile(read('src/stores/appUpdate.ts'), { vue, '@tauri-apps/api/core': {} })
  const icon = { default: { props: ['name'], setup: p => () => vue.h('svg', { 'data-icon': p.name }) } }
  const notice = parse(read('src/components/AppStartupNotice.vue')).descriptor
  const noticeComponent = compile(compileScript(notice, { id: 'startup-notice-test', inlineTemplate: true }).content, {
    ...common, './UiIcon.vue': icon,
    '@/utils/serviceHealth': compile(read('src/utils/serviceHealth.ts'), common),
  }).default
  const quickLinks = compile(read('src/stores/quickLinks.ts'), common)
  const external = []
  const releases = []
  const { descriptor } = parse(read('src/components/AppCard.vue'))
  const component = compile(compileScript(descriptor, { id: 'app-card-test', inlineTemplate: true }).content, {
    ...common, '@/components/UiIcon.vue': icon,
    '@/stores/quickLinks': quickLinks,
    './QuickLinksDialog.vue': { default: { render: () => null } },
    '@/api/base': { getBaseURL: () => 'http://127.0.0.1:17655' },
    './ProjectLogo.vue': { default: { props: ['src'], setup: props => () => vue.h('span', { class: 'project-logo', 'data-src': props.src }) } },
    '@/composables/useCardEditor': compile(read('src/composables/useCardEditor.ts'), common),
    '@/composables/useCardMenus': compile(read('src/composables/useCardMenus.ts'), common),
    '@/composables/useAppStartup': compile(read('src/composables/useAppStartup.ts'), common),
    './AppStartupNotice.vue': { default: noticeComponent },
    './PortResolutionDialog.vue': { default: { setup: () => () => null } },
    './RestartDialog.vue': { default: { setup: () => () => null } },
    '@/utils/cardServices': compile(read('src/utils/cardServices.ts')),
    '@/utils/cardColors': compile(read('src/utils/cardColors.ts')),
    '@/stores/motion': { runningEffect: vue.ref('breathe'), startingEffect: vue.ref('sweep') },
    '@/stores/cardAppearance': { cardDesign: vue.ref('icon'), cardHandlePosition: vue.ref('top-center') },
  }).default
  const node = (type, text = '') => ({ type, text, props: {}, children: [], parent: null })
  const renderer = vue.createRenderer({
    createElement: type => node(type), createText: text => node('text', text), createComment: () => node('comment'),
    setText(el,text) { el.text=text }, setElementText(el,text) { el.text=text;el.children=[] },
    patchProp(el,key,old,value) { el.props[key]=value },
    insert(el,parent,anchor) { el.parent=parent;const i=parent.children.indexOf(anchor);parent.children.splice(i<0?parent.children.length:i,0,el) },
    remove(el) { el.parent.children.splice(el.parent.children.indexOf(el),1) },
    parentNode: el=>el.parent, nextSibling: el=>el.parent?.children[el.parent.children.indexOf(el)+1],
  })
  const fixture = vue.reactive({ id: 'failed-project', name: 'Fixture', status: 'failed',
    cardColor: '', entryScript: 'C:\\fixture\\start.bat', services: [], portHints: [3000,8000], lastUrl: 'http://localhost:3000' })
  const gitSummary = vue.reactive({ repoUrl: '', repoLabel: 'GitHub 仓库' })
  const app = renderer.createApp(component, { app: fixture, gitSummary,
    onOpenExternal: url => external.push(url),
    onRelease: id => releases.push(id),
    groups: [], onLog: id => calls.push(id), onOpenUrl: (id, url) => opened.push({ id, url }), onOpenDir: id => openedFolders.push(id) })
  try {
    const root=node('root');app.mount(root)
    await Promise.resolve();await vue.nextTick()
    const all=el=>[el,...el.children.flatMap(all)], nodes=all(root)
    const direct=nodes.find(el=>el.type==='button'&&el.props.class==='failure-log-link')
    assert.ok(direct)
    for(let p=direct.parent;p;p=p.parent)assert.notEqual(p.type,'details')
    assert.ok(all(direct).some(el=>el.props['data-icon']==='alert-circle'))
    assert.ok(all(direct).some(el=>el.text==='查看失败日志'))
    direct.props.onClick()
    assert.deepEqual(calls,['failed-project'])
    assert.ok(nodes.some(el=>el.text==='启动脚本'))
    assert.ok(!nodes.some(el => el.props.class === 'group-row'), 'group is managed only in the more menu')
    const cardBody = nodes.find(el => el.props.class === 'meta')
    assert.ok(!all(cardBody).some(el => el.text === fixture.entryScript), 'startup path is not shown in the card body')
    const menu = nodes.find(el => el.props.class === 'manage-menu')
    assert.equal(listeners.size, 0, 'closed cards do not listen to global events')
    const manage = nodes.find(el => el.props.class === 'manage')
    let focusRestored = false
    manage.children.find(child => child.type === 'summary').focus = () => { focusRestored = true }
    Object.assign(manage, {
      open: true, closest: () => null, getBoundingClientRect: () => ({top: 450, bottom: 480}),
      classList: { toggle() {} }, style: { setProperty() {} },
    })
    manage.props.onToggle()
    assert.equal(listeners.size, 3)
    const viewport = { getBoundingClientRect: () => ({top: 75, bottom: 800}) }
    manage.closest = () => viewport
    manage.querySelector = () => menu
    menu.getBoundingClientRect = () => ({top: 90, bottom: 440})
    scrollListener({target: viewport})
    assert.equal(manage.open, true, 'native focus scroll inside the viewport must not swallow a click')
    menu.getBoundingClientRect = () => ({top: 35, bottom: 385})
    scrollListener({target: viewport})
    assert.equal(manage.open, false, 'dismiss a clipped menu')
    assert.equal(listeners.size, 0)
    manage.open = true
    manage.props.onToggle()
    const menuLog = () => all(root).find(el => el.parent?.props.class === 'manage-menu' && el.type === 'button' && all(el).some(child => child.text === '查看日志'))
    assert.ok(menuLog(), 'regular log action belongs in the more menu')
    menuLog().props.onClick()
    assert.equal(focusRestored, true)
    assert.equal(listeners.size, 0, 'choosing a menu action detaches its listeners')
    assert.equal(calls.pop(), fixture.id)
    const copyPath = all(menu).find(el => el.props['aria-label'] === '复制路径')
    assert.equal(copyPath.type, 'button')
    assert.equal(copyPath.text, fixture.entryScript, 'the path value itself is clickable')
    fixture.cwd = 'C:\\资料 目录\\项目'
    await vue.nextTick()
    const folderOpen = () => all(root).find(el => el.props['aria-label'] === '打开项目文件夹')
    const folderCopy = () => all(root).find(el => el.props['aria-label'] === '复制文件夹路径')
    assert.equal(folderCopy().props.title, fixture.cwd, 'copy uses the saved working directory')
    folderOpen().props.onClick()
    assert.deepEqual(openedFolders, [fixture.id])
    await folderCopy().props.onClick()
    assert.equal(copiedPaths.at(-1), fixture.cwd, 'copy the full folder path including spaces and Unicode')
    await copyPath.props.onClick()
    assert.equal(copiedPaths.at(-1), fixture.entryScript, 'the more menu still copies the script path separately')
    const utilityActions = all(root).find(el => el.props.class === 'utility-actions')
    assert.equal(utilityActions.children.find(el => el.type === 'button'), folderOpen(), 'folder is the first footer icon')
    const toolbarButtons = utilityActions.children.filter(el => el.type === 'button')
    const releaseButton = toolbarButtons.find(el => el.props['aria-label'] === '发布')
    assert.ok(all(releaseButton).some(el => el.props['data-icon'] === 'upload'))
    assert.ok(!all(releaseButton).some(el => el.text === '发布'), 'release stays icon-only')
    releaseButton.props.onClick()
    assert.deepEqual(releases, [fixture.id])
    assert.ok(!toolbarButtons.flatMap(all).some(el => el.props['data-icon'] === 'log'), 'no standalone footer log button')
    assert.equal(all(utilityActions).filter(el => el.props['data-icon'] === 'folder').length, 1, 'one folder icon only')
    assert.ok(all(menu).includes(folderCopy()), 'folder path copying is kept in the more menu')
    fixture.cwd = ''
    const originalScript = fixture.entryScript
    fixture.entryScript = 'C:\\start.bat'
    await vue.nextTick()
    await folderCopy().props.onClick()
    assert.equal(copiedPaths.at(-1), 'C:\\', 'fallback retains the Windows drive root separator')
    fixture.entryScript = originalScript
    await vue.nextTick()
    assert.equal(nodes.filter(el=>el.props.class==='svc-row').length,0, 'configured hints are not discovered services')
    assert.ok(!nodes.some(el => el.type === 'a' && el.props.href === fixture.lastUrl), 'failed card must not expose a stale URL')
    assert.ok(!nodes.some(el => el.props['aria-label'] === '打开 URL'))
    assert.ok(!nodes.some(el=>el.text==='可以重新启动'), 'free port must not make a failed start look successful')
    const statusNode = () => all(root).find(el => String(el.props.class).split(' ').includes('project-status'))
    assert.equal(statusNode().parent.props.class, 'head', 'status belongs beside the project title')
    assert.equal(statusNode().props.role, 'status')
    assert.ok(all(statusNode()).some(el => el.props['data-icon'] === 'close'), 'failure uses a cross instead of the running dot')
    const service = (port, role = 'unknown') => ({ id: String(port), port, role, url: `http://localhost:${port}`, health: 'healthy' })
    const liveServices = [service(9100, 'frontend'), service(18009, 'backend'), service(8081)]
    fixture.knownServices = [service(8009, 'backend'), ...liveServices]
    fixture.portHints = [18009, 9100, 8081, 7890]
    for (const status of ['starting', 'running', 'degraded', 'stopping']) {
      fixture.status = status
      fixture.services = liveServices
      await vue.nextTick()
      const rendered = all(root)
      const rows = rendered.filter(el => el.props.class === 'svc-row')
      assert.equal(rows.length, 3, status + ' counts only current services')
      assert.ok(!rendered.some(el => el.props.class === 'services-heading'), 'service rows need no visible heading')
      assert.ok(rendered.some(el => el.props.role === 'region' && el.props['aria-label'] === '服务与端口'), 'service region keeps its accessible name')
      const details = rendered.find(el => el.props.class === 'runtime-details')
      const detailNodes = all(details), detailText = detailNodes.map(el => el.text).join(' ')
      assert.match(detailText, /8009/)
      assert.match(detailText, /7890/)
      assert.ok(!detailNodes.some(el => el.type === 'a'), 'historical and candidate ports are not live links')
      fixture.services = []
      await vue.nextTick()
      assert.equal(all(root).filter(el => el.props.class === 'svc-row').length, 0, status + ' must not fall back to stale ports')
    }
    const savedLinks = [{ name: '博客首页', url: 'http://localhost:17653/' }, { name: '管理后台', url: 'http://localhost:17653/admin' }]
    fixture.accessLinks = savedLinks
    fixture.lastUrl = savedLinks[0].url
    for (const status of ['stopped', 'failed', 'running']) {
      fixture.status = status
      fixture.services = []
      await vue.nextTick()
      const current = all(root)
      assert.doesNotMatch(current.map(el => el.text).join(' '), /博客首页|管理后台|添加访问入口|编辑访问入口/)
      assert.ok(!current.some(el => el.type === 'a'), 'saved links and lastUrl are not live page evidence')
      assert.ok(!current.some(el => el.props['aria-label'] === '打开 URL'), status + ' has no separate open-page button')
      assert.deepEqual(JSON.parse(JSON.stringify(fixture.accessLinks)), savedLinks, 'hiding must preserve saved links')
    }
    fixture.services = [{ ...service(9100), webState: 'available', webUrl: 'http://localhost:9100/' }]
    await vue.nextTick()
    const serviceLinks = all(root).filter(el => el.type === 'a' && el.props.href === 'http://localhost:9100/')
    assert.equal(serviceLinks.length, 1)
    assert.ok(!all(utilityActions).some(el => el.props['data-icon'] === 'external-link'), 'no duplicate footer shortcut')
    serviceLinks[0].props.onClick({ preventDefault() {} })
    assert.deepEqual(opened, [{ id: fixture.id, url: 'http://localhost:9100/' }], 'open the verified page instead of the saved shortcut')
    const link = { id: 'saved', name: '生产服', url: 'https://example.org:8443/code/ui/' }
    common['@/api/http'].api.getSettings = async () => ({
      ['rundock.ui.quickLinks.' + fixture.id]: JSON.stringify([link]),
    })
    common['@/api/http'].api.setSettings = async () => {}
    await quickLinks.loadQuickLinks([fixture])
    await vue.nextTick()
    const shortcut = all(utilityActions).find(el => el.props.class === 'active-link')
    assert.equal(shortcut.props['aria-label'], '打开链接「生产服」')
    assert.ok(all(shortcut).some(el => el.props['data-icon'] === 'globe'))
    assert.ok(all(shortcut).some(el => el.props.class === 'active-link-label' && el.text === link.name))
    shortcut.props.onClick({ stopPropagation() {} })
    assert.deepEqual(external, [link.url])
    assert.equal(opened.length, 1, 'custom links are separate from local services')
    gitSummary.repoUrl = 'https://github.com/example/project'
    await quickLinks.saveQuickLinks(fixture, current => [
      ...current,
      { id: 'admin', name: '管理后台', url: 'https://example.org/admin' },
      { id: 'test', name: '测试服', url: 'https://example.org/test', icon: 'server' },
    ])
    await vue.nextTick()
    const linkOrder = ['生产服', '管理后台', '测试服', 'GitHub 仓库'].map(name => '打开链接「' + name + '」')
    const footerLinks = all(utilityActions).filter(el => el.props.class === 'active-link')
    const toolOrder = () => utilityActions.children
      .filter(el => ['button', 'div', 'details'].includes(el.type))
      .map(el => el.props['aria-label'] || el.props.class)
    assert.deepEqual(toolOrder(), ['链接', '打开项目文件夹', '发布', 'manage'])
    assert.deepEqual(footerLinks.map(el => el.props['aria-label']), linkOrder)
    assert.deepEqual(footerLinks.map(el => all(el).find(node => node.type === 'svg').props['data-icon']), ['globe', 'grid', 'server', 'github'])
    fixture.services[0].webState = 'unavailable'
    await vue.nextTick()
    assert.ok(!all(root).some(el => el.type === 'a'))
    assert.ok(!all(root).some(el => el.props['aria-label'] === '打开 URL'))
    fixture.status = 'degraded'
    fixture.services = [{ ...service(17655, 'backend'), health: 'unhealthy', healthReason: 'http_status:503', healthProbeUrl: 'http://localhost:17655/api/health' },
      { ...service(5284), health: 'unhealthy', statusScope: 'auxiliary', healthReason: 'http_status:400' }]
    await vue.nextTick()
    const healthNotice = all(root).find(el => el.props.class === 'health-notice')
    assert.equal(healthNotice.props.role, 'status')
    const noticeText = all(healthNotice).map(el => el.text).join(' ')
    assert.match(noticeText, /17655.*HTTP 503/)
    assert.doesNotMatch(noticeText, /5284|HTTP 400/)
    all(healthNotice).find(el => el.type === 'button').props.onClick()
    assert.deepEqual(calls, ['failed-project', 'failed-project'])
    fixture.status = 'running'
    await vue.nextTick()
    assert.ok(!all(root).some(el => el.props.class === 'health-notice'), 'recovery removes the warning')
    fixture.services = []
    fixture.status = 'stopped'
    await vue.nextTick()
    assert.ok(menuLog(), 'stopped projects keep their menu log entry')
    assert.deepEqual(toolOrder(), ['打开项目文件夹', '发布', 'manage'])
    const stoppedRows = all(root).filter(el => el.props.class === 'svc-row')
    assert.equal(stoppedRows.length, 0, 'last-known addresses belong only in runtime details')
    const pills = all(root).filter(el => el.props.class === 'quick-link-pill')
    assert.deepEqual(pills.map(el => el.props['aria-label']), linkOrder)
    assert.ok(!all(root).some(el => el.props['aria-label'] === '新建链接'), 'hide add after the third custom link')
    await quickLinks.saveQuickLinks(fixture, current => current.slice(0, 2))
    await vue.nextTick()
    assert.ok(all(root).some(el => el.props['aria-label'] === '新建链接'), 'repository does not consume a custom link slot')
    for (const state of ['checking', 'unknown', 'running', 'conflict']) {
      fixture.runtimeCheck = { state, message: 'Runtime check fixture', conflicts: state === 'conflict' ? [{port:3000,pid:99,name:'other.exe'}] : [] }
      fixture.status = state === 'running' ? 'running' : state === 'conflict' ? 'stopped' : state
      await vue.nextTick()
      const current = all(root)
      const labels = current.filter(el => el.type === 'button').map(el => all(el).map(n => n.text).join('').trim())
      const unsafe = state === 'running' ? ['启动', '停止', '重新启动', '释放端口并重试'] : ['启动', '停止', '重启', '重新启动', '释放端口并重试']
      assert.ok(!labels.some(text => unsafe.includes(text)), state + ' must not offer unsafe controls')
      if (state === 'running') assert.ok(labels.includes('重启'), 'observed running projects retain the verified restart dialog entry')
      assert.ok(current.some(el => el.props.class === 'runtime-notice'))
      assert.ok(menuLog(), state + ' keeps logs available in the more menu')
    }

    fixture.runtimeCheck = { state: 'running' }
    for (const status of ['stopped', 'starting', 'running']) {
      fixture.status = status
      fixture.updateRecovery = { pending: true, message: '更新后自动恢复中，确认结果后即可操作' }
      await vue.nextTick()
      const current = all(root)
      assert.equal(current.find(el => el.type === 'article').props['aria-busy'], true)
      const action = current.find(el => el.props.class === 'recovery-action')
      assert.notEqual(action.props.disabled, undefined)
      assert.ok(all(action).some(el => el.text === (status === 'stopped' ? '等待恢复' : '正在恢复，等待结果')))
      assert.ok(!current.some(el => el.props.class === 'runtime-notice'), 'hide contradictory external restart instruction')
      assert.match(statusNode().props.class, /starting/, 'recovery marker must match the waiting label even if the process is running')
      const log = menuLog()
      assert.ok(!log.props.disabled)
      for (let parent = log.parent; parent; parent = parent.parent) assert.ok(!parent.props.disabled, 'logs remain usable')
      assert.ok(!current.filter(el => el.type === 'button').some(el => ['启动', '停止', '重启'].includes(all(el).map(n => n.text).join('').trim())))
    }
    fixture.updateRecovery = { pending: false, message: '启动超过 60 秒仍未就绪' }
    await vue.nextTick()
    assert.match(all(root).map(el => el.text).join(' '), /恢复未完成.*启动超过 60 秒仍未就绪/)
    assert.match(statusNode().props.class, /failed/, 'incomplete recovery must not keep a green running dot')
    assert.ok(!all(root).some(el => el.props.class === 'recovery-action'))
    fixture.updateRecovery = null
    await vue.nextTick()
    assert.ok(!all(root).some(el => String(el.props.class).includes('recovery-notice')))
    fixture.runtimeCheck = { state: 'clear' }
    for (const state of ['running', 'starting', 'stopping', 'stopped', 'failed', 'degraded', 'checking', 'unknown']) {
      fixture.status = state
      await vue.nextTick()
      assert.ok(String(statusNode().props.class).split(' ').includes(state), state + ' marker follows the current state')
      assert.equal(all(root).find(el => el.type === 'article').props['aria-busy'], ['starting', 'stopping', 'checking'].includes(state) || undefined)
    }
    fixture.status = 'running'
    fixture.runtimeCheck = { state: 'reserved' }
    await vue.nextTick()
    assert.match(statusNode().props.class, /degraded/)
    assert.ok(all(statusNode()).some(el => el.text === '系统保留端口'), 'a reserved port overrides stale running state')
  } finally {
    app.unmount();globalThis.document=documentBefore;globalThis.window=windowBefore
    if (navigatorBefore) Object.defineProperty(globalThis, 'navigator', navigatorBefore)
    else delete globalThis.navigator
  }
})
