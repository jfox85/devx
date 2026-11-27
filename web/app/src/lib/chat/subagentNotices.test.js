import {it,expect} from 'vitest'
import {noticeSummary,noticeMetrics,noticeBadge,resultBadge,continuationSummary} from './subagentNotices.js'
it('summarizes a historical tool threshold without declaring the agent stuck',()=>{
 expect(noticeSummary({signal:'tool_open_threshold',current_tool:'bash',tool_duration_ms:240000})).toBe('bash had been running for 4m.')
 expect(noticeMetrics({turns:80,tokens:133846,tool_count:93})).toEqual(['80 turns','133.8k tokens','93 tool calls'])
})
it('keeps supervisor questions visible and omits unknown or invalid metrics',()=>{
 expect(noticeSummary({signal:'supervisor_request',summary:'Which approach should I use?',reason:'Supervisor input requested'})).toBe('Which approach should I use?')
 expect(noticeMetrics({turns:undefined,tokens:-2,tool_count:NaN})).toEqual([])
 expect(noticeMetrics({turns:0,tool_count:1})).toEqual(['0 turns','1 tool call'])
})

it('labels single results distinctly, keeping partial and stopped separate from success',()=>{
 for(const [status,label]of [['completed','Completed'],['failed','Failed'],['paused','Paused'],['stopped','Stopped'],['partial','Partial'],['unknown','Unknown']])expect(resultBadge({status}).label).toBe(label)
})
it('never marks mixed or unresolved results as clean completion',()=>{
 expect(noticeBadge({kind:'results',runs:[{status:'completed'},{status:'failed'}]})).toEqual({label:'Mixed results',tone:'warning'})
 expect(noticeBadge({kind:'results',runs:[{status:'completed',has_issues:true}]})).toEqual({label:'Needs review',tone:'warning'})
 expect(resultBadge({status:'completed',blockers:[{addressed:false,summary:'Tests failed'}]}).label).toBe('Needs review')
 expect(resultBadge({status:'completed',blockers:[{addressed:true,stalemate:false}]}).label).toBe('Completed')
 expect(noticeBadge({kind:'results',status:'mixed',runs:[{status:'completed'}],omitted:1}).label).toBe('Mixed results')
 expect(noticeBadge({kind:'results',runs:[{status:'completed'}],omitted:1}).tone).not.toBe('success')
})
it('keeps raw continuation commands out of the compact presentation',()=>{
 expect(continuationSummary('Resume by hand: subagent({id:"PRIVATE-RUN"})')).toBe('Manual continuation information is available in Details.')
 expect(continuationSummary('Auto-resumed as PRIVATE-RUN')).toBe('A continuation was reported. Check current activity.')
})
