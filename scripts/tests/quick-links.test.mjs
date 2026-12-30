import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import ts from 'typescript'
import * as vue from 'vue'

const source = readFileSync(new URL('../../src/stores/quickLinks.ts', import.meta.url), 'utf8')
const js = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
}).outputText
const link = { id: 'one', name: '生产服', url: 'https://example.org:8443/code/ui/' }
const project = { id: 'project', entryScript: 'D:\\demo\\start.bat' }
const readded = { id: 'new-id', entryScript: 'd:/DEMO/Start.bat' }
const key = 'rundock.ui.quickLinks.file:d:/demo/start.bat'

function boot(settings, legacy, write = async patch => Object.assign(settings, patch)) {
  const api = { getSettings: async () => ({ ...settings }), setSettings: write }
  const modules = { vue, '@/api/http': { api } }
  const exports = {}
  const window = { localStorage: { getItem: () => legacy } }
  new Function('exports', 'require', 'window', js)(exports, id => modules[id], window)
  return exports
}

test('links survive WebView data loss and a deleted link stays deleted after migration', async () => {
  const settings = {}
  const old = JSON.stringify({ project: [link] })
  const first = boot(settings, old)
  await first.loadQuickLinks([project])
  assert.deepEqual(JSON.parse(settings[key]), [link])
  const second = boot(settings, '{broken')
  await second.loadQuickLinks([readded])
  assert.deepEqual(second.quickLinksFor(readded), [link])
  await second.saveQuickLinks(readded, () => [])
  const third = boot(settings, old)
  await third.loadQuickLinks([project])
  assert.deepEqual(third.quickLinksFor(project), [])
})

test('failed writes leave existing links intact and corrupt projects are isolated', async () => {
  const settings = { [key]: JSON.stringify([link]), 'rundock.ui.quickLinks.bad': '{' }
  const state = boot(settings, null, async () => { throw Error('write failed') })
  const bad = { id: 'bad', entryScript: 'D:/bad/start.bat' }
  assert.equal(await state.loadQuickLinks([project, bad]), false)
  await assert.rejects(state.saveQuickLinks(bad, () => []), /unreadable/)
  await assert.rejects(state.saveQuickLinks(project, () => []), /write failed/)
  assert.deepEqual(state.quickLinksFor(project), [link])
  assert.equal(settings[key], JSON.stringify([link]))
})

test('desktop recovery runs once, follows the launch file and never guesses by name', async () => {
  const settings = {}
  const snapshot = JSON.stringify({ project: [link], unknown: [link] })
  const state = boot(settings, null)
  await state.loadQuickLinks([project], async () => snapshot)
  assert.deepEqual(state.quickLinksFor(readded), [link])
  assert.deepEqual(state.quickLinksFor({ ...readded, entryScript: 'D:/other/start.bat' }), [])
  assert.deepEqual(state.quickLinksFor({ ...readded, entryScript: 'D:/demo/test.bat' }), [])
  assert.ok(!JSON.stringify(settings).includes('unknown'))
  await state.saveQuickLinks(readded, () => [])
  const next = boot(settings, null)
  await next.loadQuickLinks([readded], async () => assert.fail('already migrated'))
  assert.deepEqual(next.quickLinksFor(readded), [])
})

test('old id-based database entries take priority over stale local links, including deletions', async () => {
  for (const items of [[], [link]]) {
    const settings = { 'rundock.ui.quickLinks.project': JSON.stringify(items) }
    const state = boot(settings, JSON.stringify({ project: [{ ...link, name: 'old' }] }))
    await state.loadQuickLinks([project])
    assert.deepEqual(state.quickLinksFor(readded), items)
    assert.deepEqual(JSON.parse(settings[key]), items)
  }
})

test('failed migration retries without treating an in-memory copy as a durable save', async () => {
  const settings = {}
  let offline = true
  const state = boot(settings, JSON.stringify({ project: [link] }), async patch => {
    if (offline) throw Error('offline')
    Object.assign(settings, patch)
  })
  await assert.rejects(state.loadQuickLinks([project]), /offline/)
  assert.deepEqual(settings, {})
  offline = false
  await state.loadQuickLinks([project])
  assert.deepEqual(JSON.parse(settings[key]), [link])
})

test('an unavailable desktop snapshot is retried before adding a link', async () => {
  const settings = {}
  const state = boot(settings, null)
  let unavailable = true
  await assert.rejects(state.loadQuickLinks([project], async () => {
    if (unavailable) throw Error('busy')
    return JSON.stringify({ project: [link] })
  }), /busy/)
  await assert.rejects(state.saveQuickLinks(project, () => []), /busy/)
  assert.deepEqual(settings, {})
  unavailable = false
  const other = { id: 'two', name: '帮助', url: 'https://example.org/help' }
  await state.saveQuickLinks(project, current => [...current, other])
  assert.deepEqual(JSON.parse(settings[key]), [link, other])
})

test('invalid old data cannot be replaced by a new single-link list', async () => {
  const settings = {}
  const state = boot(settings, '{broken')
  assert.equal(await state.loadQuickLinks([project], async () => null), false)
  await assert.rejects(state.saveQuickLinks(project, () => [link]), /unreadable/)
  assert.deepEqual(settings, {})
})

test('desktop shell opens HTTP(S) links, not local files or arbitrary protocols', () => {
  const config = JSON.parse(readFileSync(new URL('../../src-tauri/tauri.conf.json', import.meta.url)))
  const allowed = new RegExp(config.plugins.shell.open)
  for (const url of [link.url, 'http://127.0.0.1:3000/', 'https://github.com/oooing/rundock/releases']) {
    assert.ok(allowed.test(url))
  }
  for (const url of ['file:///C:/demo', 'javascript:alert(1)', 'https://', 'https://example.org/ x']) {
    assert.ok(!allowed.test(url))
  }
})

test('link icons use the name first, ignore query strings and honor manual overrides on reload', async () => {
  const settings = {}
  const state = boot(settings, null)
  for (const [name, url, expected] of [
    ['生产服', 'https://test.example.org/admin', 'globe'],
    ['预发布', '', 'flask'], ['管理后台', '', 'grid'], ['API 文档', '', 'book'],
    ['接口', '', 'code'], ['监控', '', 'activity'], ['数据库', '', 'database'],
    ['NAS', '', 'server'], ['入口', 'https://github.com/user/project', 'github'],
    ['', 'docs.example.org', 'book'], ['入口', 'example.org/admin', 'grid'],
    ['未知', 'https://example.org/?next=admin#docs', 'link'],
    ['资料', 'https://github.com.example.org', 'link'],
  ]) assert.equal(state.suggestLinkIcon(name, url), expected, name || url)
  await state.loadQuickLinks([project])
  await state.saveQuickLinks(project, () => [{ ...link, icon: 'server' }])
  const next = boot(settings, null)
  await next.loadQuickLinks([readded])
  assert.equal(next.quickLinkIcon(next.quickLinksFor(readded)[0]), 'server')
})

test('three custom links per project, without truncating legacy lists', async () => {
  const items = ['a', 'b', 'c', 'd'].map(id => ({ ...link, id, url: 'https://example.org/' + id }))
  const settings = { [key]: JSON.stringify(items) }
  const state = boot(settings, null)
  await state.loadQuickLinks([project])
  assert.deepEqual(state.quickLinksFor(project), items)
  await state.saveQuickLinks(project, current => current.slice(1))
  await assert.rejects(state.saveQuickLinks(project, () => items), /limit/)
  assert.deepEqual(JSON.parse(settings[key]), items.slice(1))
  await state.saveQuickLinks(project, current => current.slice(1))
  await state.saveQuickLinks(project, current => [...current, items[0]])
  assert.equal(state.quickLinksFor(project).length, 3)
})
