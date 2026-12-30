import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import vm from 'node:vm'
import ts from 'typescript'
import * as vue from 'vue'
import { setImmediate as turn } from 'node:timers/promises'

function load(name, imports = {}, globals = {}) {
  const source = readFileSync(new URL('../../src/' + name + '.ts', import.meta.url), 'utf8')
  const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText
  const exports = {}
  vm.runInNewContext(js, { exports, require: name => imports[name], AbortController, TextDecoder, ...globals })
  return exports
}
const utils = load('utils/cardGit')
const app = { id: 'a', cwd: 'project' }
const sample = { latestTag: 'v1.2.3', remoteUrl: 'github.com:owner/repo.git', dirtyCount: 2 }
const second = { remoteUrl: 'https://example.invalid/owner/中文.git', dirtyCount: 0,
  currentVersions: { package: '', 'versionGroup:web': '2.4.6' } }

test('incremental card results preserve UTF-8, missing newline and version precedence', async () => {
  const encoded = new TextEncoder().encode([JSON.stringify({a:sample}), JSON.stringify({b:second})].join('\n'))
  const fetch = async (url, opts) => {
    assert.equal(url, '/api/git-summaries')
    assert.deepEqual(JSON.parse(opts.body), { ids:['a','b'] })
    return new Response(new ReadableStream({ start(controller) {
      for (const byte of encoded) controller.enqueue(Uint8Array.of(byte))
      controller.close()
    } }))
  }
  const { api } = load('api/http', { './base': { getBaseURL: () => '' }, '@/i18n':{} }, { fetch })
  const received = []
  for await (const group of api.gitSummaries(['a','b'], new AbortController().signal)) received.push(group)
  assert.equal(received.length, 2)
  assert.equal(received[1].b.remoteUrl, second.remoteUrl)
  assert.equal(utils.summarizeGit(received[0].a).repoUrl, 'https://github.com/owner/repo')
  assert.equal(utils.summarizeGit(received[0].a).version, 'v1.2.3')
  assert.equal(utils.summarizeGit(received[1].b).version, 'v2.4.6')
})

test('one request for siblings, reorder is free, changed roots and obsolete results cannot mix', async t => {
  const requests = []
  const api = { async *gitSummaries(ids,signal) {
    yield await new Promise(resolve => requests.push({ ids, signal, resolve }))
  } }
  const { useCardGit } = load('composables/useCardGit', { vue, '@/api/http': { api }, '@/utils/cardGit': utils })
  const scope = vue.effectScope()
  t.after(() => scope.stop())
  const list = vue.ref([{ ...app }, { id:'b', cwd:'other' }])
  const ready = vue.ref(false)
  const { gitSummaries, refreshGit } = scope.run(() => useCardGit(() => ready.value, () => list.value))
  assert.equal(requests.length, 0)
  ready.value = true
  await turn()
  assert.deepEqual(Array.from(requests[0].ids), ['a','b'])
  requests[0].resolve({ a:sample, b:second })
  await turn()
  assert.equal(gitSummaries.value.a.version, 'v1.2.3')
  list.value.reverse()
  list.value[1].name = 'new name'
  await turn()
  assert.equal(requests.length, 1)
  refreshGit()
  await turn()
  list.value = [{ id:'b',cwd:'moved' }]
  await turn()
  assert.equal(requests[1].signal.aborted, true)
  assert.deepEqual(Object.keys(gitSummaries.value), [])
  requests[2].resolve({ b:sample, a:second })
  await turn()
  requests[1].resolve({ a:sample, b:second })
  await turn()
  assert.deepEqual(Object.keys(gitSummaries.value), ['b'])
  assert.equal(gitSummaries.value.b.version, 'v1.2.3')
  refreshGit()
  await turn()
  requests[3].resolve({})
  await turn()
  assert.deepEqual(Object.keys(gitSummaries.value), [])
})

const http = fetch => load('api/http', { './base': { getBaseURL: () => '' }, '@/i18n':{ tr: s => s } }, { fetch })

test('only unsupported dashboard endpoint falls back to local-only bounded preflights', async () => {
  let status = 404, active = 0, peak = 0
  const calls = []
  const { api } = http(async url => {
    if (url === '/api/git-summaries') return new Response('', { status })
    assert.match(url, /\/release\/preflight\?remote=false$/)
    calls.push(url)
    peak = Math.max(++active, peak)
    await turn()
    active--
    if (url.includes('/b/')) return new Response('', { status: 404 })
    return Response.json({...sample, changes: ['x','y']})
  })
  const one = async () => {
    const result = {}
    for await (const group of api.gitSummaries(['a','b','c'],new AbortController().signal)) Object.assign(result,group)
    return result
  }
  const result = await one()
  assert.equal(peak, 2)
  assert.deepEqual(Object.keys(result), ['a','c'])
  assert.equal(result.a.dirtyCount, 2)
  assert.equal(result.c.latestTag, sample.latestTag)
  status = 503
  await assert.rejects(one(), /503/)
  assert.equal(calls.length, 3)
})

test('start handles script confirmation only and preserves server failures and retry hash', async () => {
  const challenge = { code:'script_confirmation_required', candidate:{scriptHash:'change'} }
  const { api, ApiError } = http(async (url,init) => {
    if (url.endsWith('/stop')) return new Response('gateway', {status:502})
    if (url.endsWith('/restart')) return Response.json({code:'occupied', error:'in use'}, {status:409})
    if (!init.body) return Response.json(challenge, { status:409 })
    assert.deepEqual(JSON.parse(init.body),{confirmedScriptHash:'change'})
    return Response.json({started:true})
  })
  assert.deepEqual((await api.start('a')).confirmation,challenge)
  assert.equal((await api.start('a','change')).data.started,true)
  await assert.rejects(api.restart('b'), e => e instanceof ApiError && e.status===409 && e.code==='occupied')
  await assert.rejects(api.stop('c'), /HTTP 502/)
})

test('an import burst does not repeatedly abort a useful checkout scan or rescan old siblings', async t => {
  const requests = []
  const api = { async *gitSummaries(ids, signal) {
    yield await new Promise(resolve => requests.push({ ids: Array.from(ids), signal, resolve }))
  } }
  const { useCardGit } = load('composables/useCardGit', { vue, '@/api/http': { api }, '@/utils/cardGit': utils })
  const scope = vue.effectScope()
  t.after(() => scope.stop())
  const list = vue.ref([{ ...app }])
  const { gitSummaries, refreshGit } = scope.run(() => useCardGit(() => true, () => list.value))
  for (let i = 1; i <= 18; i++) {
    list.value.push({ id: 'added-' + i, cwd: 'dir' + i })
    await turn()
  }
  assert.equal(requests.length, 1)
  assert.equal(requests[0].signal.aborted, false)
  requests[0].resolve({ a:sample })
  await turn()
  assert.equal(gitSummaries.value.a.version, 'v1.2.3')
  assert.equal(requests.length, 2)
  assert.deepEqual(requests[1].ids, list.value.slice(1).map(a => a.id))
  requests[1].resolve({ 'added-5': second })
  await turn()
  assert.equal(gitSummaries.value.a.version, 'v1.2.3')
  assert.equal(gitSummaries.value['added-5'].version, 'v2.4.6')
  refreshGit()
  await turn()
  assert.equal(requests[2].ids.length, 19)
  scope.stop()
  assert.equal(requests[2].signal.aborted, true)
})
