import { describe, expect, it } from 'vitest'
import { agentHotkeyIndex, filterProjects } from './projectFilter.js'

describe('filterProjects', () => {
  const projects = ['agent-library', 'devx', 'nibit', 'toneclone', 'tc-cache', 'redline']

  it('returns everything for an empty query', () => {
    expect(filterProjects(projects, '')).toEqual(projects)
    expect(filterProjects(projects, '   ')).toEqual(projects)
  })

  it('ranks prefix, then substring, then subsequence matches', () => {
    expect(filterProjects(projects, 'tc')).toEqual(['tc-cache', 'toneclone'])
    expect(filterProjects(projects, 'ne')).toEqual(['toneclone', 'redline'])
    expect(filterProjects(projects, 'DEV')).toEqual(['devx'])
  })

  it('drops non-matching projects', () => {
    expect(filterProjects(projects, 'zzz')).toEqual([])
  })
})

describe('agentHotkeyIndex', () => {
  const ev = (o) => ({ altKey: false, metaKey: false, ctrlKey: false, shiftKey: false, code: '', ...o })

  it('maps Alt/Option+1-9 by key code', () => {
    expect(agentHotkeyIndex(ev({ altKey: true, code: 'Digit1', key: '¡' }))).toBe(0)
    expect(agentHotkeyIndex(ev({ altKey: true, code: 'Digit4' }))).toBe(3)
  })

  it('ignores other modifiers and keys', () => {
    expect(agentHotkeyIndex(ev({ metaKey: true, code: 'Digit1' }))).toBe(-1)
    expect(agentHotkeyIndex(ev({ altKey: true, ctrlKey: true, code: 'Digit1' }))).toBe(-1)
    expect(agentHotkeyIndex(ev({ altKey: true, code: 'Digit0' }))).toBe(-1)
    expect(agentHotkeyIndex(ev({ code: 'Digit1' }))).toBe(-1)
  })
})
