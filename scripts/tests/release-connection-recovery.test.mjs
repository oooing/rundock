import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import ts from 'typescript'
import { ref } from 'vue'

function loadInstaller(file, name, deps) {
  const source = readFileSync(new URL(`../../src/components/release/${file}.ts`, import.meta.url), 'utf8')
    .replace(/^import .*;\r?\n/gm, '').replace(`export function ${name}`, `function ${name}`)
  const code = ts.transpileModule(source, { compilerOptions: { target: ts.ScriptTarget.ES2022 } }).outputText
  return new Function(...Object.keys(deps), `${code};return ${name}`)(...Object.values(deps))
}
function fixture(stage, commitSha = '', ready = true, api = {}) {
  const calls = [], ctx = { props: { app: { id: 'fixture' } } }
  loadInstaller('state', 'installState', { ref })(ctx)
  Object.assign(ctx, { candidateReady: ref(ready), cancelReleaseNotesDraft() {}, load: () => { calls.push('load') } })
  loadInstaller('progress', 'installProgress', { api, tr: s => s, ApiError: Error, rememberReleaseSession: () => {} })(ctx)
  ctx.activeRun.value = { id: 'failed-run', status: 'failed', stage, commitSha }
  ctx.candidate.value = { id: 'accepted', accepted: true }
  ctx.candidateSignature.value = 'unchanged-plan'
  ctx.sensitiveExceptions.value = [{ fingerprint: 'test-password', reason: 'fixture' }]
  ctx.releaseNotes.value = 'User edited release notes'
  ctx.releaseNotesDirty.value = true
  return { ctx, calls }
}

test('return from a pre-build connection failure keeps the accepted content and user decisions', () => {
  for (const stage of ['delivery_connecting', 'delivery_preflight', 'preparing']) {
    const { ctx, calls } = fixture(stage)
    ctx.startNew()
    assert.equal(ctx.activeRun.value, null)
    assert.equal(ctx.candidate.value.id, 'accepted')
    assert.equal(ctx.candidateSignature.value, 'unchanged-plan')
    assert.equal(ctx.sensitiveExceptions.value.length, 1)
    assert.equal(ctx.releaseNotes.value, 'User edited release notes')
    assert.equal(ctx.releaseNotesDirty.value, true)
    assert.deepEqual(calls, [])
  }
})

test('changed candidates and already committed releases use the normal refresh path', () => {
  for (const args of [['delivery_connecting', '', false], ['delivery_preflight', 'committed'], ['target_build', '']]) {
    const { ctx, calls } = fixture(...args)
    ctx.startNew()
    assert.equal(ctx.candidate.value, null)
    assert.equal(ctx.candidateSignature.value, '')
    assert.deepEqual(calls, ['load'])
  }
})

function progress(api) {
  const { ctx } = fixture('pushing_tag', 'commit', true, api)
  const delays = []
  Object.assign(ctx, {
    retryable: ref(true), retryUpload: ref(true), customRetryConfirmation: ref(false), automationHandedOff: ref(false),
    releaseErrorMessage: error => error.message, messageOf: error => error.message,
    schedulePoll: delay => delays.push(delay),
  })
  return { ctx, delays }
}

test('completed release drains the unread log pages and preserves the last error', async () => {
  const cursors = []
  const run = { id:'failed-run', appId:'fixture', status:'failed' }
  const {ctx, delays} = progress({
    async getReleaseRun(id, since) {
      cursors.push(since)
      const logs = since ? [{id: 501, text:'failure'}] : Array.from({length:500},(_,i) => ({id:i+1}))
      return {run, logs}
    },
    async listReleases(){return [run]},
  })
  await ctx.poll()
  assert.deepEqual(delays,[0])
  await ctx.poll()
  assert.deepEqual(cursors,[0,500])
  assert.deepEqual(delays,[0])
  assert.equal(ctx.logs.value.length,501)
  assert.equal(ctx.logs.value.at(-1).text,'failure')
})

test('overlapping refresh and retry cannot duplicate logs or restore stale failure', async () => {
  const requests = []
  const run = { id:'failed-run', appId:'fixture', status:'failed' }
  const {ctx, delays} = progress({
    async getReleaseRun(id,since,signal) {
      return new Promise(resolve => requests.push({signal,resolve}))
    },
    async retryRelease(){return {...run,status:'queued'}},
    async listReleases(){return [run]},
  })
  const first = ctx.poll()
  const second = ctx.poll()
  assert.equal(requests[0].signal.aborted, true)
  for (const {resolve} of requests) resolve({run,logs:[{id:1}]})
  await Promise.all([first,second])
  assert.equal(ctx.logs.value.length,1)
  const late = ctx.poll()
  await ctx.retry()
  requests[2].resolve({run,logs:[{id:2}]})
  await late
  assert.equal(ctx.logs.value.length,1)
  assert.equal(ctx.activeRun.value.status,'queued')
  assert.deepEqual(delays,[0])
  ctx.leaveRunView()
  assert.deepEqual(ctx.logs.value,[])
})

test('missing retry response requires readback before accepting another retry', async () => {
  let tries=0
  const {ctx,delays} = progress({
    async retryRelease(){tries++;throw Error('offline')},
  })
  ctx.retryMetadataLoaded.value = true
  await ctx.retry()
  await ctx.retry()
  assert.equal(tries,1)
  assert.equal(ctx.retryMetadataLoaded.value,false)
  assert.deepEqual(delays,[0])
})

test('retry only forwards explicit consent to repeat custom commands', async () => {
  for (const [required, expected] of [[false, false], [true, true], [undefined, true]]) {
    const flags = []
    const {ctx} = progress({
      async retryRelease(id, flag) { flags.push(flag); return {id, status:'queued'} },
    })
    ctx.retryMetadataLoaded.value = true
    ctx.retryConfirmationRequired.value = required
    ctx.customRetryConfirmation.value = !!required
    await ctx.retry()
    if (required) {
      assert.equal(ctx.confirmAction.value, 'retry')
      assert.deepEqual(flags, [])
      await ctx.confirmSensitiveAction()
    }
    assert.deepEqual(flags, [expected])
  }
})
