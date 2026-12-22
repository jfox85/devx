import test from 'node:test'
import assert from 'node:assert/strict'
import { guessProject } from './guessProject.js'

const projects = ['agent-library', 'devx', 'nibit', 'scratch', 'toneclone', 'toneclone-cli']
const names = { 'agent-library': 'Agent Library', devx: 'DevX Tool', 'toneclone-cli': 'ToneClone CLI' }
const guess = prompt => guessProject(prompt, projects, names, ['scratch'])

test('one project named in the prompt is the guess', () => {
  assert.equal(guess('Can you fix the ToneClone billing page?'), 'toneclone')
  assert.equal(guess("Nibit's popup is broken"), 'nibit')
  assert.equal(guess('add tags to agent library'), 'agent-library')
  assert.equal(guess('the tone clone login'), '')
})
test('the longer name wins where two overlap', () => {
  assert.equal(guess('release the ToneClone CLI'), 'toneclone-cli')
})
test('no guess when several are named, none is, or it is only a link or path', () => {
  assert.equal(guess('compare Nibit and ToneClone'), '')
  assert.equal(guess('release the ToneClone CLI and update ToneClone'), '')
  assert.equal(guess('fix the login page'), '')
  assert.equal(guess('review https://toneclone.ai/pricing and ~/projects/nibit/README.md'), '')
  assert.equal(guess('nibitish'), '')
})
test('devx and catch-all projects are never guessed', () => {
  assert.equal(guess('restart my devx sessions from scratch'), '')
})
