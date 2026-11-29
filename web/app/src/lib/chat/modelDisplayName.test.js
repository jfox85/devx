import {describe,it,expect} from 'vitest'
import {modelDisplayName} from './modelDisplayName.js'
describe('model version labels',()=>{
 it.each([
  ['claude-sonnet-5-5','Claude Sonnet','Claude Sonnet 5.5'],
  ['claude-opus-5.5','Claude Opus','Claude Opus 5.5'],
  ['claude-sonnet-4-5@20250929','Claude Sonnet','Claude Sonnet 4.5'],
  ['claude-3-5-sonnet@20240620','Claude Sonnet','Claude Sonnet 3.5'],
  ['claude-sonnet-4-20250514','Claude Sonnet','Claude Sonnet 4'],
  ['claude-3-7-sonnet-20250219','Claude Sonnet','Claude Sonnet 3.7'],
  ['us.anthropic.claude-sonnet-4-5-20250929-v1:0','Claude Sonnet','Claude Sonnet 4.5'],
  ['claude-haiku-4-5','Claude Sonnet','Claude Sonnet'],
  ['claude-sonnet','Claude Sonnet','Claude Sonnet'],
  ['claude-sonnet-4-5','Claude Sonnet 4.5','Claude Sonnet 4.5'],
  ['claude-sonnet-4-5','My custom alias','My custom alias'],
  ['gpt-5.5','GPT 5.5','GPT 5.5'],
 ])('formats %s without inventing a version',(id,name,label)=>expect(modelDisplayName({id,name})).toBe(label))
 it('falls back to the exact identifier when no display name is available',()=>expect(modelDisplayName({id:'custom/model-1'})).toBe('custom/model-1'))
})
