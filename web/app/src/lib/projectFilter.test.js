import test from 'node:test'
import assert from 'node:assert/strict'
import { agentHotkeyIndex, filterProjects } from './projectFilter.js'

const projects = ['agent-library', 'devx', 'nibit', 'toneclone', 'tc-cache', 'redline']

test('filterProjects returns everything for an empty query', () => {
  assert.deepEqual(filterProjects(projects, ''), projects)
  assert.deepEqual(filterProjects(projects, '   '), projects)
})

test('filterProjects ranks prefix, then substring, then subsequence matches', () => {
  assert.deepEqual(filterProjects(projects, 'tc'), ['tc-cache', 'toneclone'])
  assert.deepEqual(filterProjects(projects, 'ne'), ['toneclone', 'redline'])
  assert.deepEqual(filterProjects(projects, 'DEV'), ['devx'])
})

test('filterProjects drops non-matching projects', () => {
  assert.deepEqual(filterProjects(projects, 'zzz'), [])
})

const ev = (o) => ({ altKey: false, metaKey: false, ctrlKey: false, shiftKey: false, code: '', ...o })

test('agentHotkeyIndex maps Alt/Option+1-9 by key code', () => {
  assert.equal(agentHotkeyIndex(ev({ altKey: true, code: 'Digit1', key: '¡' })), 0)
  assert.equal(agentHotkeyIndex(ev({ altKey: true, code: 'Digit4' })), 3)
})

test('agentHotkeyIndex ignores other modifiers and keys', () => {
  assert.equal(agentHotkeyIndex(ev({ metaKey: true, code: 'Digit1' })), -1)
  assert.equal(agentHotkeyIndex(ev({ altKey: true, ctrlKey: true, code: 'Digit1' })), -1)
  assert.equal(agentHotkeyIndex(ev({ altKey: true, code: 'Digit0' })), -1)
  assert.equal(agentHotkeyIndex(ev({ code: 'Digit1' })), -1)
})
