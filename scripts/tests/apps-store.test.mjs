import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import vm from 'node:vm'
import ts from 'typescript'
import * as vue from 'vue'

// Run the actual store with controlled HTTP/WS ordering, without a browser framework.
function setup() {
  let handler
  const timers = new Set()
  const flush = () => {
    for (const fn of [...timers]) {
      timers.delete(fn)
      fn()
    }
  }
  let current = { id: 'app', status: 'stopped', runId: '', pid: 0, services: [], lastUrl: '' }
  let read = async () => structuredClone(current)
  const api = {
    getApp: () => read(), listApps: async () => [structuredClone(current)],
    start: async () => ({ ok: true, data: { configUpdated: false } }),
    restart: async () => ({ ok: true, data: { configUpdated: false } }),
    stop: async () => ({ stopped: true }),
  }
  const updateExports = {}
  const updateJS = ts.transpileModule(readFileSync(new URL('../../src/stores/appUpdate.ts', import.meta.url), 'utf8'), { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 } }).outputText
  vm.runInNewContext(updateJS, { exports: updateExports, require: name => ({ vue, '@tauri-apps/api/core': {} })[name] })
  const exports = {}
  const source = readFileSync(new URL('../../src/stores/apps.ts', import.meta.url), 'utf8')
  const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 } }).outputText
  vm.runInNewContext(js, { exports,
    setTimeout: fn => { timers.add(fn); return fn }, clearTimeout: fn => timers.delete(fn),
    require: name => ({
    pinia: { defineStore: (_, setup) => setup }, vue: { ref: value => ({ value }) },
    '@/stores/appUpdate': updateExports,
    '@/api/http': { api }, '@/api/ws': { wsClient: { on: fn => { handler = fn; return () => { handler = undefined } } } },
    '@/i18n': { tr: x => x }, '@/utils/cardColors': { pickNextCardColor: () => '' },
  })[name] })
  const store = exports.useAppsStore()
  store.apps.value = [structuredClone(current)]
  const unbind = store.bindWS()
  const queue = msg => handler?.({ appId: 'app', ...msg })
  return { store, api, update: updateExports.appUpdate, queue, flush, unbind,
    emit: msg => { queue(msg); flush() },
    set: value => { current = { ...current, ...value } },
    read: fn => { read = fn }, view: () => store.apps.value[0] }
}
const tick = () => new Promise(resolve => setImmediate(resolve))

test('ordinary start refreshes PID, restart switches run, stop clears live services', async () => {
  const h = setup()
  h.set({ status: 'running', pid: 100, runId: 'first', lastUrl: 'http://localhost:4310/library', services: [{ appRunId: 'first', health: 'healthy' }] })
  await h.store.start('app')
  assert.equal(h.view().pid, 100)
  assert.equal(h.view().status, 'running') // Must not regress to starting after response.
  h.set({ status: 'starting', pid: 200, runId: 'second', services: [] })
  await h.store.restart('app')
  assert.equal(h.view().pid, 200)
  assert.equal(h.view().runId, 'second')
  assert.equal(h.view().services.length, 0)
  h.set({ status: 'stopped', pid: 0, runId: '', services: [] })
  await h.store.stop('app')
  assert.equal(h.view().pid, 0)
  assert.equal(h.view().services.length, 0)
})

test('late old-run events cannot revive services or overwrite the main URL', async () => {
  const h = setup()
  h.set({ lastUrl: 'http://localhost:4310/library' })
  h.emit({ type: 'app:services', runId: 'old', services: [{ health: 'healthy' }] })
  h.emit({ type: 'app:url', url: 'http://localhost:4311' })
  h.emit({ type: 'app:status', status: 'running', runId: 'old' })
  await tick()
  assert.equal(h.view().status, 'stopped')
  assert.equal(h.view().pid, 0)
  assert.equal(h.view().services.length, 0)
  assert.equal(h.view().lastUrl, 'http://localhost:4310/library')
})

test('a status change during an HTTP read discards that old snapshot', async () => {
  const h = setup()
  let release, reads = 0
  h.read(async () => {
    if (++reads === 1) return new Promise(resolve => { release = resolve })
    return { id: 'app', status: 'stopped', pid: 0, runId: '', services: [] }
  })
  h.emit({ type: 'app:status', status: 'running' })
  h.emit({ type: 'app:status', status: 'stopped' })
  release({ id: 'app', status: 'running', pid: 123, runId: 'old', services: [{ health: 'healthy' }] })
  await tick()
  assert.equal(reads, 2)
  assert.equal(h.view().status, 'stopped')
  assert.equal(h.view().pid, 0)
})

test('WS reconnect refreshes runtime without a page reload', async () => {
  const h = setup()
  h.set({ status: 'running', pid: 300, runId: 'third' })
  h.emit({ type: 'hello' })
  await tick()
  assert.equal(h.view().pid, 300)
})


test('recovery guards manual controls and only releases after a confirmed result', async () => {
  const h = setup()
  h.store.apps.value[0].updateRecovery = { pending: true, message: '恢复中' }
  let calls = 0
  h.api.start = async () => { calls++; return { ok: true, data: {} } }
  h.api.stop = h.api.restart = async () => { calls++; throw Error('must not execute') }
  for (const operation of ['start', 'stop', 'restart']) await assert.rejects(h.store[operation]('app'), /自动恢复/)
  assert.equal(calls, 0)
  h.read(async () => { throw Error('offline') })
  await h.store.refreshRecovering()
  assert.equal(h.view().updateRecovery.pending, true, 'network loss must retain lock')
  h.read(async () => ({ id: 'app', status: 'failed', updateRecovery: { pending: false, message: '启动超时' } }))
  await h.store.refreshRecovering()
  assert.equal(h.view().updateRecovery.pending, false)
  await h.store.start('app')
  assert.equal(calls, 1)
})

test('native recovery intent blocks every queued project before HTTP catches up', async () => {
  const h = setup()
  h.update.phase = 'restoring'
  h.update.report = { remaining: [{ id: 'other' }, { id: 'app' }] }
  await assert.rejects(h.store.restart('app'), /自动恢复/)
  assert.equal(h.view().restarting, undefined)
  h.update.report.remaining = [{ id: 'other' }]
  await h.store.start('app')
})


test('new imports ignore guessed shortcuts from older backends without changing existing saved links', async () => {
  const h = setup()
  const links = [{ name: '管理后台', url: 'http://localhost:3000/admin' }]
  h.store.apps.value[0].accessLinks = links
  let body
  h.api.createApp = async value => { body = value; return { ...value, id: 'new' } }
  await h.store.createFromCandidate({ name: 'New project', accessLinks: links })
  assert.equal(body.accessLinks.length, 0)
  assert.deepEqual(h.store.apps.value.find(app => app.id === 'app').accessLinks, links)
})

test('reconnect uses one list and keeps a newer card or an optimistic edit', async () => {
  const h = setup()
  let lists = 0, details = 0, finish
  const rows = Array.from({ length: 36 }, (_, i) => ({ ...h.view(), id: 'card-' + i }))
  h.store.apps.value = rows
  h.api.listApps = () => { lists++; return new Promise(resolve => { finish = resolve }) }
  h.api.getApp = () => { details++; throw new Error('unexpected detail request') }
  h.emit({ type: 'hello' })
  h.store.patch('card-1', { name: 'New name' })
  finish(rows.map(row => ({ ...row, name: 'stale', status: 'running' })))
  await tick()
  assert.deepEqual([lists,details], [1,0])
  assert.equal(h.store.apps.value[1].name, 'New name')
  assert.equal(h.store.apps.value[2].status, 'running')
})

test('reconnect reconciles additions and removals even during a local edit', async () => {
  const h = setup()
  h.store.apps.value.push({ id: 'gone' })
  h.api.listApps = async () => [{id: 'app', name:'old'}, { id:'added' }]
  h.emit({type:'hello'})
  h.store.patch('app', {name:'edited'})
  await tick()
  assert.equal(h.view().name, 'edited')
  assert.equal(h.store.apps.value[1].id, 'added')
  assert.equal(h.store.apps.value.length, 2)
})

test('an old detail response must not undo a later rename', async () => {
  const h = setup()
  let complete
  h.read(() => new Promise(resolve => { complete = resolve }))
  h.emit({ type:'app:status' })
  h.store.patch('app', { name:'edited' })
  h.read(async () => ({id:'app',name:'edited', status:'running'}))
  complete({id:'app',name:'old',status:'starting'})
  await tick()
  assert.equal(h.view().name,'edited')
  assert.equal(h.view().status,'running')
})

test('restart suppresses only its intermediate stop, including an immediate exit of the new run', async () => {
  const h = setup()
  h.store.patch('app', { status: 'running', pid: 33 })
  let finish
  h.api.restart = () => new Promise(resolve => { finish = resolve })
  const restarting = h.store.restart('app')
  await assert.rejects(h.store.start('app'), /进行中/)
  h.emit({ type: 'app:status', status: 'stopped' })
  await tick()
  assert.equal(h.view().status, 'stopped')
  assert.equal(h.view().restarting, true)
  h.set({ runId: 'instant', status: 'stopped' })
  finish({ ok: true, data: {app:{id:'app', status:'starting'}} })
  await restarting
  assert.equal(h.view().status, 'stopped')
  assert.equal(h.view().runId, 'instant')
  assert.equal(h.view().restarting, false)
  assert.equal(h.store.operationBusy.value.app, undefined)
})

test('uses the confirmed view if no newer event occurred and never retries a successful command on a failed read', async () => {
  const h = setup()
  let commands = 0, reads = 0
  h.api.start = async () => {
    commands++
    return { ok: true, data: { app: { id: 'app', status: 'running', pid: 22 } } }
  }
  h.read(async () => { reads++; throw Error('offline') })
  await h.store.start('app')
  assert.equal(h.view().pid, 22)
  assert.equal(reads, 0)
  h.api.stop = async () => { commands++; return {stopped: true} }
  await h.store.stop('app')
  assert.equal(commands, 2)
  assert.equal(h.view().status, 'unknown')
  assert.equal(h.view().lastUrl, '')
  assert.equal(h.store.operationBusy.value.app, undefined)
  h.emit({type:'hello'})
  await tick()
  assert.equal(h.view().status, 'stopped')
})

test('restart confirmation never drops running state, and repeated confirmations use the selected operation and hash', async () => {
  const h = setup(), hashes = []
  h.store.patch('app', { status: 'running' })
  h.api.restart = async (_, hash) => {
    hashes.push(hash)
    return hash === 'fresh' ? { ok: true, data: { configUpdated: true } }
      : { ok: false, confirmation: { candidate: { scriptHash: hash ? 'fresh' : 'old' } } }
  }
  const first = await h.store.restart('app')
  assert.equal(h.view().restarting, false)
  assert.equal(h.view().status, 'running')
  const second = await h.store.resumeAfterConfirm('app', 'restart', first.confirmation.candidate.scriptHash)
  const result = await h.store.restart('app', second.confirmation.candidate.scriptHash)
  assert.deepEqual(hashes, [undefined, 'old', 'fresh'])
  assert.equal(result.configUpdatedToast, true)
})

test('a failed reorder restores only positions, keeping the new runtime and name', async () => {
  const h = setup()
  h.store.apps.value.push({id: 'other', sortOrder: 7})
  let fail
  h.api.reorderApps = () => new Promise((_, reject) => { fail = reject })
  const save = h.store.reorderCards(['other','app'])
  h.set({ status: 'running', name: 'new name' })
  h.emit({ type:'app:status' })
  await tick()
  fail(Error('failed'))
  await assert.rejects(save,/failed/)
  assert.equal(h.view().id, 'app')
  assert.equal(h.view().status, 'running')
  assert.equal(h.view().name, 'new name')
  assert.equal(h.store.apps.value[1].sortOrder, 7)
})

test('many queued recoveries refresh together while an unrelated busy project retains its state', async () => {
  const h = setup()
  let lists = 0
  const pending = { updateRecovery: {pending: true} }
  h.store.patch('app', pending)
  h.store.apps.value.push({id:'second',...pending}, {id:'third', status:'stopping'})
  h.store.operationBusy.value.third = true
  h.api.listApps = async () => {
    lists++
    return [{id:'app',status:'running'}, {id:'second',...pending}, {id:'third',status:'running'}]
  }
  await h.store.refreshRecovering()
  assert.equal(lists,1)
  assert.equal(h.view().status, 'running')
  assert.equal(h.store.apps.value[1].updateRecovery.pending,true)
  assert.equal(h.store.apps.value[2].status,'stopping')
})

test('a detail event during list refresh does not discard or repeatedly refetch the whole dashboard', async () => {
  const h = setup()
  let lists = 0, finish
  h.api.listApps = () => { lists++; return new Promise(resolve => { finish = resolve }) }
  const snapshot = h.store.load()
  h.set({ status: 'running', pid: 50 })
  h.emit({type:'app:status'})
  await tick()
  finish([{ id:'app', status:'stopped' }, {id:'new'}])
  await snapshot
  assert.equal(lists,1)
  assert.equal(h.view().pid, 50)
  assert.equal(h.store.apps.value[1].id, 'new')
})

test('a burst uses one snapshot per card or one list for many cards and cleanup cancels the timer', async () => {
  const h = setup()
  let reads = 0, lists = 0
  const rows = Array.from({ length: 100 }, (_, i) => ({ ...h.view(), id: 'c' + i }))
  h.store.apps.value = rows
  h.api.getApp = async id => { reads++; return { id, status: 'starting' } }
  h.api.listApps = async () => { lists++; return rows.map(a => ({ ...a, status: 'running' })) }
  for (let i = 0; i < 30; i++) h.queue({ appId: 'c0', type: 'app:services' })
  h.flush()
  await tick()
  assert.equal(reads, 1)
  assert.equal(h.view().status, 'starting')
  for (const app of rows) h.queue({ appId: app.id, type: 'app:status' })
  h.flush()
  await tick()
  assert.deepEqual([lists, reads], [1, 1])
  assert.ok(h.store.apps.value.every(a => a.status === 'running'))
  h.queue({ appId: 'c0', type: 'app:services' })
  h.unbind()
  h.flush()
  assert.equal(reads, 1)
})

test('failure of the old request does not discard an invalidation or a newer reconnect', async () => {
  const h = setup()
  let details = 0, lists = 0
  h.api.getApp = async () => {
    if (++details === 1) throw Error('temporary disconnect')
    return { id: 'app', status: 'running' }
  }
  h.emit({ type: 'app:services' })
  h.emit({ type: 'app:status' })
  await tick()
  assert.equal(h.view().status, 'running')
  assert.equal(details, 2)
  h.api.listApps = async () => {
    if (++lists === 1) throw Error('offline')
    return [{ id: 'app', status: 'stopped' }]
  }
  h.emit({ type: 'hello' })
  h.emit({ type: 'hello' })
  await tick()
  assert.equal(h.view().status, 'stopped')
  assert.equal(lists, 2)
})

test('manual and automatic role replies work without WS and do not revive the previous run', async () => {
  const h = setup()
  h.store.patch('app', { runId: 'first', services: [{ id: 's', role: 'unknown' }] })
  h.api.setServiceRole = async () => ({ role: 'frontend', roleSource: 'manual' })
  h.api.reidentifyService = async () => ({ role: 'backend', roleSource: 'auto' })
  await h.store.setServiceRole('app','s','frontend')
  assert.equal(h.view().services[0].roleSource, 'manual')
  await h.store.reidentifyService('app','s')
  assert.equal(h.view().services[0].role, 'backend')
  assert.equal(h.view().services[0].roleSource, 'auto')
  const late = h.store.setServiceRole('app','s','frontend')
  h.store.patch('app', { runId: 'second', services: [{ id: 's', role: 'database' }] })
  await late
  assert.equal(h.view().services[0].role, 'database')
})

test('saving settings or a slow runtime check cannot overwrite a later stop', async () => {
  const h = setup()
  h.api.updateApp = h.api.checkRuntime = async () => ({ id: 'app', status: 'running', pid: 7 })
  for (const save of [() => h.store.update('app', {}), () => h.store.checkRuntime('app')]) {
    const pending = save()
    h.store.patch('app', { status: 'stopped', pid: 0 })
    await pending
    assert.equal(h.view().pid, 0)
    assert.equal(h.view().status, 'stopped')
  }
})
