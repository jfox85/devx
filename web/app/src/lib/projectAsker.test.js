import test from 'node:test'
import assert from 'node:assert/strict'
import { createProjectAsker } from './projectAsker.js'

const wait = ms => new Promise(resolve => setTimeout(resolve, ms))
function setup(ask) {
  const asked = [], answers = []
  const asker = createProjectAsker({ delay: 10, ask: (text, signal) => { asked.push(text); return ask(text, signal) }, onAnswer: a => answers.push(a) })
  return { asker, asked, answers }
}

test('asks once typing pauses, and not again for the same words', async () => {
  const { asker, asked, answers } = setup(async () => 'brigade')
  asker.update('fix')
  asker.update('fix the bots')
  await wait(40)
  asker.update('fix the bots ')
  await wait(40)
  assert.deepEqual(asked, ['fix the bots'])
  assert.deepEqual(answers, ['brigade'])
})
test('flush asks at once, and only once', async () => {
  const { asker, asked, answers } = setup(async () => 'brigade')
  asker.flush()
  asker.update('fix the bots')
  asker.flush()
  asker.flush()
  assert.deepEqual(asked, ['fix the bots'])
  await wait(40)
  asker.flush()
  assert.deepEqual(asked, ['fix the bots'])
  assert.deepEqual(answers, ['brigade'])
})
test('an answer for older words is dropped', async () => {
  const { asker, answers } = setup(async text => { await wait(text === 'old' ? 60 : 5); return text })
  asker.update('old')
  await wait(30)
  asker.update('new')
  await wait(100)
  assert.deepEqual(answers, ['new'])
})
test('settle asks at once and waits for the answer', async () => {
  const { asker, answers } = setup(async () => 'brigade')
  asker.update('fix the bots')
  assert.equal(asker.waiting(), true)
  await asker.settle()
  assert.deepEqual(answers, ['brigade'])
  assert.equal(asker.waiting(), false)
})
test('after stop, the same words are asked about again', async () => {
  const { asker, asked } = setup(async () => 'brigade')
  asker.update('fix the bots')
  asker.stop()
  assert.equal(asker.waiting(), false)
  asker.update('fix the bots')
  await wait(40)
  assert.deepEqual(asked, ['fix the bots'])
})
test('new words during settle are still asked about', async () => {
  const { asker, answers } = setup(async text => { await wait(20); return text })
  asker.update('old')
  const settled = asker.settle()
  asker.update('new')
  await settled
  await wait(80)
  assert.deepEqual(answers, ['new'])
})
test('settle counts a slow answer as no guess, and drops it when it comes', async () => {
  const { asker, answers } = setup(async () => { await wait(50); return 'brigade' })
  asker.update('fix the bots')
  await asker.settle(5)
  await wait(80)
  assert.deepEqual(answers, [''])
})
test('a failure counts as no guess', async () => {
  const { asker, answers } = setup(async () => { throw new Error('offline') })
  asker.update('fix the bots')
  await asker.settle()
  assert.deepEqual(answers, [''])
})
