export const ATTACHMENT_LIMITS={image:1024*1024,imageTotal:2*1024*1024,text:64*1024,textTotal:128*1024,count:4}
const encoder=new TextEncoder()
const imageTypes=new Set(['image/png','image/jpeg','image/gif','image/webp'])
const textExtensions=/\.(txt|md|markdown|json|csv|tsv|log|yaml|yml|xml|ini|cfg|css|js|jsx|ts|tsx|go|py|sh|html)$/i
export function validateAttachments(files=[]) {
 const images=files.filter(f=>f.kind==='image'),texts=files.filter(f=>f.kind==='text')
 if(images.length>4||texts.length>4)return 'Add up to 4 images and 4 text files.'
 if(images.some(f=>f.size>ATTACHMENT_LIMITS.image))return 'Each image must be 1 MiB or smaller.'
 if(images.reduce((n,f)=>n+f.size,0)>ATTACHMENT_LIMITS.imageTotal)return 'Images must be 2 MiB combined or smaller.'
 if(texts.some(f=>f.size>ATTACHMENT_LIMITS.text))return 'Each text file must be 64 KiB or smaller.'
 if(texts.reduce((n,f)=>n+f.size,0)>ATTACHMENT_LIMITS.textTotal)return 'Text files must be 128 KiB combined or smaller.'
 return ''
}
function safeName(name) {
 let value=String(name||'attachment').split(/[\\/]/).pop().replace(/[\x00-\x1f]/g,'').trim()||'attachment'
 while(encoder.encode(value).length>128)value=[...value].slice(0,-1).join('')
 return value
}
export async function prepareAttachment(file,{FileReader:Reader=globalThis.FileReader}={}) {
 const name=safeName(file.name),mimeType=String(file.type||'').toLowerCase()
 const kind=imageTypes.has(mimeType)?'image':mimeType.startsWith('text/')||mimeType==='application/json'||textExtensions.test(name)?'text':null
 if(!kind)throw new Error('Choose a PNG, JPEG, GIF, WebP image or a plain text file.')
 if(file.size>ATTACHMENT_LIMITS[kind])throw new Error(kind==='image'?'Each image must be 1 MiB or smaller.':'Each text file must be 64 KiB or smaller.')
 const read=mode=>new Promise((resolve,reject)=>{
  const reader=new Reader();reader.onload=()=>resolve(String(reader.result));reader.onerror=()=>reject(new Error(`Could not read ${name}. Choose it again.`));reader.onabort=()=>reject(new Error('Attachment reading cancelled.'))
  if(mode==='image')reader.readAsDataURL(file);else reader.readAsText(file,'UTF-8')
 })
 if(kind==='image') {
  const url=await read('image'),data=url.slice(url.indexOf(',')+1)
  return {id:globalThis.crypto.randomUUID(),name,kind,mimeType,size:file.size,data}
 }
 const text=typeof file.text==='function'?await file.text():await read('text')
 if(text.includes('\u0000')||text.includes('\ufffd'))throw new Error(`${name} is not a readable UTF-8 text file.`)
 const size=encoder.encode(text).length
 if(size>ATTACHMENT_LIMITS.text)throw new Error('Each text file must be 64 KiB or smaller.')
 return {id:globalThis.crypto.randomUUID(),name,kind,mimeType:/\.(md|markdown)$/i.test(name)?'text/markdown':/\.json$/i.test(name)?'application/json':'text/plain',size,text}
}
// Notes travel with the attachment draft, not in the editable general prompt.
// Number after removals, including ordinary photos in the wire image order.
export function turnText(draft, files) {
 const parts=[draft]
 let image=0
 for(const file of files){
  if(file.kind==='image')image++
  if(!file.review)continue
  const label=file.kind==='image'?`Marked image ${image}`:'Artifact'
  parts.push(`${label}: ${file.review.source}\n${file.review.note.trim()}`.trimEnd())
 }
 return parts.filter(Boolean).join('\n\n')
}
export function attachmentPayload(files=[]) {
 return {
  ...(files.some(f=>f.kind==='image')?{images:files.filter(f=>f.kind==='image').map(({mimeType,data})=>({type:'image',mimeType,data}))}:{}),
  ...(files.some(f=>f.kind==='text')?{attachments:files.filter(f=>f.kind==='text').map(({name,mimeType,text})=>({name,mimeType,text}))}:{}),
 }
}
