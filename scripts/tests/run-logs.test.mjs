import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import vm from 'node:vm'
import ts from 'typescript'
import * as vue from 'vue'
import { setTimeout as delay } from 'node:timers/promises'

const source = readFileSync(new URL('../../src/composables/useRunLogs.ts', import.meta.url), 'utf8')
const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText

function fixture(t) {
  const requests = []
  const sockets = []
  const scope = vue.effectScope()
  const app = vue.ref({ id: 'a', runId: 'one' })
  const body = vue.ref({ scrollHeight: 500, scrollTop: 0 })
  const api = { logs: (id, opts) => new Promise(resolve => requests.push({ id, ...opts, resolve })) }
  class WSClient {
    constructor(query) { this.query = query; sockets.push(this) }
    connect() {}
    disconnect() { this.closed = true }
    on(fn) { this.send = fn; return () => { this.send = () => {} } }
    hello() { this.send({ type: 'hello' }) }
    log(id, run = 'one', appId = 'a') { this.send({ type: 'app:log', appId, log: row(id, run) }) }
  }
  const exports = {}
  vm.runInNewContext(js, { exports, setTimeout, clearTimeout, require: name => ({
    vue: { ...vue, onUnmounted: vue.onScopeDispose }, '@/api/http': { api }, '@/api/ws': { WSClient }
  })[name] })
  const logs = scope.run(() => exports.useRunLogs(() => app.value.id, app, body))
  t.after(() => scope.stop())
  return { ...logs, app, body, requests, sockets, socket: sockets[0], stop: () => scope.stop(),
    ids: () => Array.from(logs.filtered.value, line => line.id) }
}
const row = (id, appRunId = 'one') => ({ id, appRunId, text: 'row-' + id })
const reply = async (req, ids, runId = 'one') => {
  req.resolve({ runId, logs: ids.map(id => row(id, runId)) })
  await delay(0)
}

test('log drawer merges initial history and live batches once, reconnects and releases the subscription', async t => {
  const { socket, requests, ids, stop } = fixture(t)
  assert.equal(socket.query, 'logs=a')
  socket.hello()
  socket.log(2)
  socket.log(3)
  socket.log(4, 'two', 'other')
  await reply(requests[0], [1, 2])
  await delay(80)
  assert.deepEqual(ids(), [1, 2, 3])
  assert.equal(requests.length, 1)
  socket.hello()
  await reply(requests[1], [1, 2, 3, 4])
  assert.deepEqual(ids(), [1, 2, 3, 4])
  stop()
  assert.equal(socket.closed, true)
  socket.hello()
  assert.equal(requests.length, 2)
})

test('late history and search never replace a newer project/run, clearing search restores the tail', async t => {
  const { app, socket, sockets, keyword, requests, ids, clearAndReload } = fixture(t)
  socket.hello()
  keyword.value = 'row-2'
  await delay(220)
  assert.equal(requests[1].keyword, 'row-2')
  clearAndReload()
  await vue.nextTick()
  await reply(requests[2], [2, 3])
  await reply(requests[1], [2])
  assert.deepEqual(ids(), [2, 3])
  app.value = { id: 'b', runId: 'two' }
  await vue.nextTick()
  assert.equal(socket.closed, true)
  sockets[1].hello()
  assert.equal(requests[3].id, 'b')
  await reply(requests[3], [10], 'two')
  await reply(requests[0], [1])
  assert.deepEqual(ids(), [10])
  app.value.runId = 'three'
  await vue.nextTick()
  assert.deepEqual(ids(), [])
  await reply(requests[4], [11], 'three')
  assert.deepEqual(ids(), [11])
})

test('short-lived new run during history load is recovered even without a status message', async t => {
  const { socket, requests, ids } = fixture(t)
  socket.hello()
  socket.log(2, 'two')
  socket.log(3, 'two')
  await reply(requests[0], [1])
  await delay(85)
  assert.equal(requests.length, 2)
  await reply(requests[1], [2, 3], 'two')
  assert.deepEqual(ids(), [2, 3])
})

test('older pages have an exclusive cursor and a paused window resyncs on resume', async t => {
  const { socket, requests, ids, body, autoScroll, previousPage } = fixture(t)
  socket.hello()
  await reply(requests[0], Array.from({ length: 500 }, (_, i) => i + 2))
  body.value.scrollTop = 0
  previousPage()
  assert.equal(requests[1].before, 2)
  await reply(requests[1], [1])
  autoScroll.value = false
  for (let i = 502; i <= 2100; ++i) socket.log(i)
  await delay(90)
  assert.equal(ids().length, 501)
  autoScroll.value = true
  await vue.nextTick()
  await reply(requests[2], [2099, 2100])
  assert.deepEqual(ids(), [2099, 2100])
})
