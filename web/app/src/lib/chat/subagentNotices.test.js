import {it,expect} from 'vitest'
import {noticeSummary,noticeMetrics} from './subagentNotices.js'
it('summarizes a historical tool threshold without declaring the agent stuck',()=>{
 expect(noticeSummary({signal:'tool_open_threshold',current_tool:'bash',tool_duration_ms:240000})).toBe('bash had been running for 4m.')
 expect(noticeMetrics({turns:80,tokens:133846,tool_count:93})).toEqual(['80 turns','133.8k tokens','93 tool calls'])
})
it('keeps supervisor questions visible and omits unknown or invalid metrics',()=>{
 expect(noticeSummary({signal:'supervisor_request',summary:'Which approach should I use?',reason:'Supervisor input requested'})).toBe('Which approach should I use?')
 expect(noticeMetrics({turns:undefined,tokens:-2,tool_count:NaN})).toEqual([])
 expect(noticeMetrics({turns:0,tool_count:1})).toEqual(['0 turns','1 tool call'])
})
