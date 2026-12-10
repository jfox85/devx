import {parseMarkdown} from '../chat/chatMarkdown.js'

// Bound parsing work and rendered DOM independently of the file download cap.
export const MARKDOWN_PREVIEW_CHARACTERS=128*1024
export const MARKDOWN_PREVIEW_LINES=2000
export function markdownPreview(source){
 const text=typeof source==='string'?source.replace(/\r\n?/g,'\n'):''
 const clipped=text.slice(0,MARKDOWN_PREVIEW_CHARACTERS)
 const lines=clipped.split('\n')
 const plain=text.length>MARKDOWN_PREVIEW_CHARACTERS||lines.length>MARKDOWN_PREVIEW_LINES||lines.some(line=>line.length>16384)
 if(plain){
  const visible=lines.slice(0,MARKDOWN_PREVIEW_LINES).join('\n')
  return {plain:true,text:visible,truncated:visible.length<text.length,blocks:[]}
 }
 return {plain:false,text:'',truncated:false,blocks:parseMarkdown(text)}
}
