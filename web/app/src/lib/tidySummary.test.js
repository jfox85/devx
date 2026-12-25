import test from 'node:test'
import assert from 'node:assert/strict'
import { tidySummary } from './tidySummary.js'

const plan = { branch: 'main', default_branch: 'main', save: [], kept: [], unpushed: 0 }

test('says nothing about a tidy folder', () => {
  assert.equal(tidySummary(null), '')
  assert.equal(tidySummary({ plan: null }), '')
  assert.equal(tidySummary({ plan }), '')
  assert.equal(tidySummary({ plan: { ...plan, kept: [{ path: 'nested/' }] } }), '')
})

test('names what is there', () => {
  assert.equal(tidySummary({ plan: { ...plan, branch: 'fix', save: ['a'], unpushed: 2 } }), 'The main folder is on fix, has 1 leftover file, has 2 unpushed commits.')
  assert.equal(tidySummary({ plan: { ...plan, kept: [{ path: '.env', ignore: '/.env' }] } }), 'The main folder has 1 local config file git does not ignore.')
})
