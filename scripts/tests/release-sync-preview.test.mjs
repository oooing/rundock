import assert from 'node:assert/strict'
import test from 'node:test'
import { nextTick } from 'vue'
import { fixture } from './helpers/release-model.mjs'

function model(t, { behind = 1, unsupported = false, newTag = 'desktop/v1.0.5', resolution } = {}) {
  const files = ['desktop', 'android', 'unknown'].map(group => ({
    path: group + '/main.ts', tracked: true, category: 'recommend',
    selectedDefault: true, contentFingerprint: group,
    versionGroups: group === 'unknown' ? [] : [group],
  }))
  const local = {
    classifications: files,
    changes: files.map(file => ({ path: file.path, status: ' M', tracked: true })),
    suggestedVersions: { desktop: '1.0.1', android: '1.0.2' },
    latestGroupTags: { desktop: 'desktop/v1.0.0', android: 'android/v1.0.1' },
  }
  let f
  const calls = []
  const api = {
    async releasePreflight() { return { ...f.preflight.value, ...structuredClone(local) } },
    async prepareReleaseCandidate(id, request) {
      calls.push(request)
      return {
        id: 'isolated', accepted: true, status: 'passed', classifications: files,
        checkResults: [], sensitiveFindings: [], dependencyFindings: [],
        sync: unsupported ? undefined : { ahead: 0, behind, resolution, versions: [{
          versionGroupId: 'desktop', prefix: 'desktop', latestTag: newTag,
          suggestedVersion: newTag.endsWith('.5') ? '1.0.6' : '1.0.1',
        }] },
      }
    },
  }
  f = fixture({ api, realVersionSync: true })
  t.after(f.close)
  f.targetChoices.value.android.selected = false
  f.applyPreflight({ ...f.preflight.value, ...structuredClone(local) })
  f.releaseNotesDirty.value = true
  f.setDefaultCommitMessage()
  assert.equal(f.canSubmit.value, true, f.submitBlockedReason.value)
  return { f, files, calls }
}

test('scope filters default paths and preserves only explicit decisions for the same bytes', t => {
  const { f, files } = model(t)
  assert.deepEqual(f.selectedPaths.value, ['desktop/main.ts'])
  assert.deepEqual(f.safetyFiles.value.filter(file => file.outsideSelection).map(file => file.path), ['android/main.ts', 'unknown/main.ts'])
  f.chooseSafetyFile(files[2], true)
  assert.deepEqual(f.selectedPaths.value, ['desktop/main.ts', 'unknown/main.ts'])
  f.preflight.value.classifications[2].contentFingerprint = 'edited'
  assert.deepEqual(f.selectedPaths.value, ['desktop/main.ts'])
  f.changeReleaseIntent('save-progress')
  assert.equal(f.candidateRequest.value.smartSync, undefined)
  assert.equal(f.selectedPaths.value.length, 3)
})

test('preview refreshes versions and never creates a release, changing platforms invalidates confirmation', async t => {
  const { f, calls } = model(t)
  assert.equal(await f.inspectCandidate(), true, f.error.value)
  assert.equal(calls[0].smartSync, true)
  assert.deepEqual(calls[0].selectedPaths, ['desktop/main.ts'])
  assert.equal(f.primaryTargetVersion.value, '1.0.6')
  assert.equal(f.candidateReady.value, true)
  assert.equal(f.requests.length, 0)
  f.errorCode.value = 'release_sync_conflict'
  f.error.value = 'conflicting change'
  f.targetChoices.value.desktop.selected = false
  f.targetChoices.value.android.selected = true
  await nextTick()
  assert.equal(f.candidateReady.value, false)
  assert.equal(f.error.value, '')
  assert.deepEqual(f.selectedPaths.value, ['android/main.ts'])
})

test('remote commits or a new version require another confirmation even on direct submit', async t => {
  for (const options of [{ behind: 3, newTag: 'desktop/v1.0.0' }, { behind: 0 }]) {
    const { f, calls } = model(t, options)
    await f.submitRelease()
    assert.equal(f.requests.length, 0)
    assert.equal(f.candidateReady.value, true, f.error.value)
    assert.match(f.versionPlanNotice.value, /确认预览/)
    // The fixture captures the request in memory, with no HTTP or Git access.
    await f.submitRelease()
    assert.equal(f.requests.length, 1, f.error.value)
    assert.equal(calls.length, 1)
    assert.equal(f.requests[0].candidateId, 'isolated')
    assert.equal(f.requests[0].versions[0].targetVersion, f.primaryTargetVersion.value)
    assert.equal(f.requests[0].smartSync, true)
  }
})

test('automatic repairs require confirmation even with an unchanged tag and no pending commits', async t => {
  const resolution = {
    conflicts: ['desktop/main.ts'],
    pages: [{ path: 'desktop/popup.html', duplicateIds: 21, uniqueIds: 49 }],
  }
  const { f } = model(t, { behind: 0, newTag: 'desktop/v1.0.0', resolution })
  await f.submitRelease()
  assert.equal(f.requests.length, 0)
  assert.equal(f.candidateReady.value, true, f.error.value)
  assert.deepEqual(f.candidate.value.sync.resolution, resolution)
  assert.match(f.versionPlanNotice.value, /确认预览/)

  // A retry may find new conflicts. Never present the last success as current.
  f.model.savePreparation = async () => { throw new Error('preview interrupted') }
  assert.equal(await f.inspectCandidate(), false)
  assert.equal(f.candidate.value, null)
  assert.equal(f.candidateReady.value, false)
  assert.equal(f.requests.length, 0)
})

test('a backend without the isolated preview cannot fall back to a normal publish', async t => {
  const { f } = model(t, { unsupported: true })
  await f.submitRelease()
  assert.match(f.error.value, /不支持隔离发布/)
  assert.equal(f.candidateReady.value, false)
  assert.equal(f.requests.length, 0)
})

test('a missing GitHub destination permits a local merge review but cannot submit it', async t => {
  let previews = 0
  const f = fixture({ local: true, single: true, api: {
    async releasePreflight() { return { ...f.preflight.value } },
    async prepareReleaseCandidate() {
      previews++
      return {
        id: 'local-preview', accepted: true, status: 'passed',
        checkResults: [], sensitiveFindings: [], dependencyFindings: [],
        sync: { ahead: 0, behind: 1, versions: [], resolution: {
          conflicts: ['src/main.ts'], ruleBlocks: 1, aiBlocks: 0, pages: [],
        } },
      }
    },
  } })
  t.after(f.close)
  f.changeBuildPlan('local-publish')
  f.releaseNotesDirty.value = true
  f.setDefaultCommitMessage()
  await nextTick()
  assert.equal(f.syncDeliveryMissing.value, true)
  assert.equal(f.previewBlockedReason.value, '')
  assert.match(f.submitBlockedReason.value, /GitHub 交付/)
  await f.inspectCandidate()
  assert.equal(previews, 1, f.error.value)
  assert.equal(f.candidateReady.value, true, f.error.value)
  assert.equal(f.canPublish.value, false)
  await f.submitRelease()
  assert.equal(f.requests.length, 0)
})

test('a clean local platform can preview incoming commits before any release is allowed', async t => {
  const { f, files } = model(t)
  f.chooseSafetyFile(files[0], false)
  f.preflight.value.commitsSinceTags = { 'desktop/v1.0.0': 0 }
  assert.equal(f.canSubmit.value, false)
  assert.match(f.releaseContentHint.value, /预览远端/)
  assert.equal(f.previewBlockedReason.value, '')
  assert.equal(await f.inspectCandidate(), true, f.error.value)
  assert.equal(f.canPublish.value, true, f.submitBlockedReason.value)
  assert.equal(f.requests.length, 0)
  f.releaseNotes.value = ''
  assert.equal(f.canPublish.value, false)
  assert.equal(f.previewBlockedReason.value, '')
})
