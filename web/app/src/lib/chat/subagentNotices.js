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
