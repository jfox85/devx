const validCount=value=>Number.isSafeInteger(value)&&value>=0
const compact=new Intl.NumberFormat('en',{notation:'compact',maximumFractionDigits:1})
export function noticeDuration(ms){
 const seconds=Math.floor(Math.max(0,ms)/1000),minutes=Math.floor(seconds/60),hours=Math.floor(minutes/60)
 return hours?`${hours}h${minutes%60?' '+minutes%60+'m':''}`:minutes?`${minutes}m${seconds%60?' '+seconds%60+'s':''}`:`${seconds}s`
}
export function noticeSummary(notice){
 if(notice.signal==='tool_open_threshold'&&notice.current_tool&&Number.isFinite(notice.tool_duration_ms)&&notice.tool_duration_ms>=0)return `${notice.current_tool} had been running for ${noticeDuration(notice.tool_duration_ms)}.`
 return notice.summary || notice.reason || (notice.kind==='activity'?'Activity reported by a subagent.':'A subagent requested attention.')
}
export function noticeMetrics(notice){
 return [['turns','turn'],['tokens','token'],['tool_count','tool call']].filter(([key])=>validCount(notice[key])).map(([key,label])=>`${compact.format(notice[key]).toLowerCase()} ${label}${notice[key]===1?'':'s'}`)
}

const outcomes={completed:{label:'Completed',tone:'success'},failed:{label:'Failed',tone:'error'},paused:{label:'Paused',tone:'warning'},stopped:{label:'Stopped',tone:'neutral'},partial:{label:'Partial',tone:'warning'},rejected:{label:'Rejected',tone:'error'},timed_out:{label:'Timed out',tone:'error'},cancelled:{label:'Cancelled',tone:'neutral'},unknown:{label:'Unknown',tone:'neutral'}}
export const resultRuns=notice=>Array.isArray(notice?.runs)?notice.runs.slice(0,8):[]
const unresolved=run=>run.has_issues===true||run.blockers_omitted>0||run.diagnostics_omitted>0||(Array.isArray(run.blockers)&&run.blockers.some(blocker=>blocker.addressed!==true||blocker.stalemate===true))||!!run.resume_notice
export function resultBadge(run){
 if(run.status==='completed'&&unresolved(run))return{label:'Needs review',tone:'warning'}
 return Object.hasOwn(outcomes,run.status)?outcomes[run.status]:outcomes.unknown
}
export function noticeBadge(notice){
 if(notice.kind!=='results')return notice.kind==='attention'?{label:'Needs attention',tone:'warning'}:{label:'Still working',tone:'neutral'}
 if(notice.status==='mixed')return{label:'Mixed results',tone:'warning'}
 const runs=resultRuns(notice),states=new Set(runs.map(run=>Object.hasOwn(outcomes,run.status)?run.status:'unknown'))
 if(!runs.length)return outcomes.unknown
 if(states.size>1)return{label:'Mixed results',tone:'warning'}
 if(states.has('completed')&&(notice.has_issues||notice.omitted>0||runs.some(unresolved)))return{label:'Needs review',tone:'warning'}
 return resultBadge(runs[0])
}
export function continuationSummary(value){
 if(typeof value!=='string'||!value.trim())return ''
 if(/^(Auto-resumed as |Resumed as |Relaunched as )/.test(value))return 'A continuation was reported. Check current activity.'
 if(value.startsWith('Not auto-resumed:'))return 'No automatic continuation was reported. See Details.'
 if(/^(Resume by hand:|Relaunch it by hand with )/.test(value))return 'Manual continuation information is available in Details.'
 return 'Continuation information is available in Details.'
}
