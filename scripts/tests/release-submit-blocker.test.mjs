import assert from 'node:assert/strict'
import test from 'node:test'
import { fixture } from './helpers/release-model.mjs'

test('missing GitHub delivery explains disabled local publication even when checks are off', () => {
  const f = fixture({ local: true, single: true })
  try {
    f.checksEnabled.value = false
    f.syncPolicy.value = 'auto'
    f.applySyncPolicy()
    assert.equal(f.canSubmit.value, false)
    assert.match(f.submitBlockedReason.value, /GitHub 交付/)
    f.configuredTargets.value[0].delivery = { provider: 'github', repository: 'fixture/project' }
    f.applySyncPolicy()
    assert.equal(f.canSubmit.value, true)
    assert.equal(f.submitBlockedReason.value, '')
  } finally { f.close() }
})

test('stale notes and unsaved settings explain why the same release cannot submit', () => {
  const f = fixture({ single: true })
  try {
    assert.equal(f.canSubmit.value, true)
    f.releaseNotesStale.value = true
    assert.equal(f.canSubmit.value, false)
    assert.match(f.submitBlockedReason.value, /更新说明已过期/)
    f.releaseNotesDirty.value = true
    assert.equal(f.canSubmit.value, true)
    f.configFileDirty.value = true
    assert.equal(f.canSubmit.value, false)
    assert.match(f.submitBlockedReason.value, /保存或取消/)
  } finally { f.close() }
})
