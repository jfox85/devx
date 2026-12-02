import { Schema, Slice } from 'prosemirror-model'
import { EditorState, TextSelection, NodeSelection, Plugin } from 'prosemirror-state'
import { EditorView } from 'prosemirror-view'
import { history, undo, redo, closeHistory } from 'prosemirror-history'
import { keymap } from 'prosemirror-keymap'
import { baseKeymap, splitBlock } from 'prosemirror-commands'
import { parseUserText } from './chatMarkdown.js'
import { linkPresentation, webLinkHref, unescapeLinkURL } from './chatLinks.js'

function genericIcon(){const svg=document.createElementNS('http://www.w3.org/2000/svg','svg');svg.setAttribute('viewBox','0 0 16 16');svg.setAttribute('aria-hidden','true');svg.classList.add('inline-composer-link-icon');const path=document.createElementNS(svg.namespaceURI,'path');path.setAttribute('d','M6 10l4-4M5 11l-1 1a3 3 0 01-4-4l3-3a3 3 0 014 0M11 5l1-1a3 3 0 014 4l-3 3a3 3 0 01-4 0');path.setAttribute('fill','none');path.setAttribute('stroke','currentColor');svg.append(path);return svg}
const schema=new Schema({nodes:{
 doc:{content:'paragraph+'},
 paragraph:{content:'inline*',group:'block',toDOM:()=>['p',0]},
 text:{group:'inline'},
 url:{inline:true,group:'inline',atom:true,selectable:true,attrs:{raw:{default:''},href:{default:''}},toDOM:node=>['span',{'data-inline-url':'',contenteditable:'false'},node.attrs.raw]},
}})
function serializeFragment(fragment){const pieces=[];fragment.forEach(node=>{pieces.push(node.isText?node.text:node.type.name==='url'?node.attrs.raw:serializeFragment(node.content))});return pieces.join(fragment.firstChild?.isBlock?'\n':'')}
export function serializeComposer(doc){const lines=[];doc.forEach(block=>{let text='';block.forEach(node=>{text+=node.isText?node.text:node.type.name==='url'?node.attrs.raw:''});lines.push(text)});return lines.join('\n')}
function plainDocument(value,links=true){
 const paragraphs=[[]];const append=text=>{if(text)paragraphs.at(-1).push(schema.text(text))}
 for(const token of links?parseUserText(value):[{type:'text',text:value}]){
  if(token.type==='br'){paragraphs.push([]);continue}
  if(token.type==='link'&&webLinkHref(token.href)){paragraphs.at(-1).push(schema.nodes.url.create({raw:token.text,href:token.href}));continue}
  const parts=(token.text||'').split('\n');parts.forEach((part,index)=>{if(index)paragraphs.push([]);append(part)})
 }
 return schema.nodes.doc.create(null,paragraphs.map(content=>schema.nodes.paragraph.create(null,content)))
}
function positions(doc){
 let offset=0;const blocks=[],parts=[]
 doc.forEach((block,pos,index)=>{if(index)offset++;const start=offset
  block.forEach((node,inside)=>{const length=node.isText?node.text.length:node.attrs.raw.length;parts.push({from:pos+1+inside,to:pos+1+inside+node.nodeSize,start:offset,end:offset+length,atom:node.type.name==='url'});offset+=length})
  blocks.push({from:pos+1,to:pos+1+block.content.size,start,end:offset})
 });return {blocks,parts,length:offset}
}
function rawOffset(doc,pos){const data=positions(doc);for(const block of data.blocks)if(pos<=block.to){if(pos<=block.from)return block.start;for(const part of data.parts)if(part.from>=block.from&&part.to<=block.to&&pos<=part.to)return part.start+(part.atom?(pos>part.from?part.end-part.start:0):Math.max(0,pos-part.from));return block.end}return data.length}
function documentPosition(doc,offset){const data=positions(doc);offset=Math.max(0,Math.min(data.length,offset));for(const block of data.blocks)if(offset<=block.end){for(const part of data.parts)if(part.start>=block.start&&part.end<=block.end&&offset<=part.end)return part.from+(part.atom?(offset>part.start?1:0):Math.max(0,offset-part.start));return block.to}return doc.content.size-1}

export function createInlineComposer(host,initial={}){
 let options={...initial},destroyed=false,view,expanding=false,editing=null
 const safeValue=value=>typeof value==='string'?value.replace(/\r\n?/g,'\n'):''
 function convert(state,complete=false){
  if(options.readOnly||view?.composing)return null
  const text=serializeComposer(state.doc),existing=positions(state.doc).parts.filter(part=>part.atom),changes=[];let offset=0
  for(const token of parseUserText(text)){
   const raw=token.type==='br'?'\n':token.text||'',end=offset+raw.length
   if(token.type==='link'&&(complete||/\s/.test(text[end]||''))&&!existing.some(part=>part.start<end&&part.end>offset))changes.push({from:documentPosition(state.doc,offset),to:documentPosition(state.doc,end),raw,href:token.href})
   offset=end
  }
  if(!changes.length)return null
  const tr=state.tr;for(const change of changes.reverse())tr.replaceWith(change.from,change.to,schema.nodes.url.create({raw:change.raw,href:change.href}))
  return tr.setMeta('inlineAutolink',true)
 }
 function expand(pos){
  if(options.readOnly)return false
  const node=view.state.doc.nodeAt(pos);if(node?.type.name!=='url')return false
  const tr=closeHistory(view.state.tr.replaceWith(pos,pos+1,schema.text(node.attrs.raw)).setMeta('inlineExpand',true))
  tr.setSelection(TextSelection.create(tr.doc,pos,pos+node.attrs.raw.length));view.dispatch(tr);editing={from:pos,to:pos+node.attrs.raw.length,original:node.attrs.raw,href:node.attrs.href};return true
 }
 function finishEditing(restore=false){
  if(!editing||options.readOnly)return false
  const {from,to,original,href:originalHref}=editing;editing=null
  const raw=restore?original:serializeFragment(view.state.doc.slice(from,to).content),href=restore?originalHref:webLinkHref(unescapeLinkURL(raw))
  if(href){const tr=view.state.tr.replaceWith(from,to,schema.nodes.url.create({raw,href})).setMeta('inlineExpand',true);tr.setSelection(TextSelection.near(tr.doc.resolve(from+1)));view.dispatch(tr)}
  return true
 }
 function selectedLink(){const selection=view.state.selection;return selection instanceof NodeSelection&&selection.node.type.name==='url'?selection:null}
 function notifySelection(){const selection=selectedLink();if(!selection){options.onSelectLink?.(null);return}const {raw,href}=selection.node.attrs;const dom=view.nodeDOM(selection.from);options.onSelectLink?.({raw,href,label:linkPresentation({href,text:raw})?.label||raw,rect:dom?.getBoundingClientRect?.()})}
 function open(href){if(!webLinkHref(href))return;if(options.onOpenLink)options.onOpenLink(href);else window.open(href,'_blank','noopener,noreferrer')}
 function paste(event){
  if(options.readOnly){event.preventDefault();return true}
  if(options.onPaste?.(event)===true||event.defaultPrevented)return true
  event.preventDefault()
  const value=event.clipboardData?.getData('text/plain')||''
  if(value){const doc=plainDocument(safeValue(value));view.dispatch(closeHistory(view.state.tr.replaceSelection(new Slice(doc.content,1,1))).setMeta('uiEvent','paste'));view.focus()}
  return true
 }
 const plugins=()=>[history(),new Plugin({appendTransaction(transactions,oldState,state){
  if(expanding||options.readOnly||view?.composing||transactions.some(tr=>tr.getMeta('inlineExpand')||tr.getMeta('inlineAutolink'))||!transactions.some(tr=>tr.docChanged))return null
  const text=serializeComposer(state.doc),caret=rawOffset(state.doc,state.selection.from)
  return /\s/.test(text[caret-1]||'')?convert(state):null
 }}),keymap({'Mod-z':undo,'Mod-y':redo,'Mod-Shift-z':redo}),keymap({'Shift-Enter':splitBlock,...baseKeymap})]
 function attrs(){return {...Object.fromEntries(Object.entries(options.attributes||{}).filter(([,value])=>value!==null&&value!==undefined)),role:'combobox','aria-multiline':'true','aria-readonly':String(!!options.readOnly),'data-placeholder':options.placeholder||'',class:options.attributes?.class||'inline-composer'}}
 view=new EditorView({mount:host},{state:EditorState.create({schema,doc:plainDocument(safeValue(options.value)),plugins:plugins()}),attributes:attrs(),editable:()=>!options.readOnly,
  dispatchTransaction(tr){if(destroyed||options.readOnly&&tr.docChanged)return;if(tr.getMeta('uiEvent')==='cut')closeHistory(tr);const before=serializeComposer(view.state.doc);if(editing&&tr.docChanged){editing={...editing,from:tr.mapping.map(editing.from,-1),to:tr.mapping.map(editing.to,1)}}const next=view.state.applyTransaction(tr);if(editing)for(const appended of next.transactions.slice(1))editing={...editing,from:appended.mapping.map(editing.from,-1),to:appended.mapping.map(editing.to,1)};view.updateState(next.state);notifySelection();const value=serializeComposer(next.state.doc);if(value!==before)options.onChange?.(value)},
  clipboardTextSerializer:slice=>serializeFragment(slice.content),
  handleKeyDown(editor,event){
   if(editor.composing||event.isComposing||event.keyCode===229)return false
   if(event.key==='Escape'&&selectedLink()){event.preventDefault();editor.dispatch(editor.state.tr.setSelection(TextSelection.near(editor.state.doc.resolve(editor.state.selection.to))));return true}
   if(!options.readOnly&&editing&&['Enter','Escape'].includes(event.key)){event.preventDefault();return finishEditing(event.key==='Escape')}
   if(!options.readOnly&&event.key==='Enter'&&editor.state.selection instanceof NodeSelection&&editor.state.selection.node.type.name==='url'){event.preventDefault();return expand(editor.state.selection.from)}
   const result=options.onKeydown?.(event);return result===true||event.defaultPrevented
  },
  handleClickOn(editor,pos,node,nodePos,event,direct){if(node.type.name!=='url'||!direct)return false
   if((event.metaKey||event.ctrlKey)&&webLinkHref(node.attrs.href)){event.preventDefault();open(node.attrs.href);return true}
   editor.dispatch(editor.state.tr.setSelection(NodeSelection.create(editor.state.doc,nodePos)));return true
  },
  handleDoubleClickOn(editor,pos,node,nodePos,event,direct){if(node.type.name!=='url'||!direct)return false;event.preventDefault();return expand(nodePos)},
  handleDOMEvents:{keydown(editor,event){return editor.composing||event.isComposing||event.keyCode===229},paste:(editor,event)=>paste(event),drop(editor,event){event.preventDefault();return true},blur(){if(!options.readOnly&&!view.composing){finishEditing();const tr=convert(view.state,true);if(tr)view.dispatch(tr)}return false}},
  nodeViews:{url(node,editor,getPos){
   const dom=document.createElement('span'),presentation=linkPresentation({href:node.attrs.href,text:node.attrs.raw});dom.className='inline-composer-link';dom.contentEditable='false';dom.setAttribute('data-inline-url','');dom.setAttribute('title',node.attrs.href);dom.setAttribute('aria-label',node.attrs.raw+'; press Enter to edit')
   const fallback=genericIcon();dom.append(fallback)
   if(presentation?.iconURL){const icon=document.createElement('img');icon.loading='lazy';icon.decoding='async';icon.style.display='none';icon.alt='';icon.className='inline-composer-link-icon';icon.referrerPolicy='no-referrer';icon.crossOrigin='anonymous';icon.addEventListener('load',()=>{fallback.style.display='none';icon.style.display=''},{once:true});icon.addEventListener('error',()=>{icon.remove();fallback.style.display=''},{once:true});icon.src=presentation.iconURL;dom.append(icon)}
   const label=document.createElement('span');label.textContent=presentation?.label||node.attrs.raw;dom.append(label)
   let touch=null
   dom.addEventListener('touchstart',event=>{const point=event.touches?.length===1?event.touches[0]:null;touch=point?{x:point.clientX,y:point.clientY,at:Date.now()}:null},{passive:true})
   dom.addEventListener('touchend',event=>{const point=event.changedTouches?.[0],start=touch;touch=null;if(!start||!point||Date.now()-start.at>500||Math.hypot(point.clientX-start.x,point.clientY-start.y)>10)return;const pos=getPos();if(typeof pos!=='number'||editor.state.doc.nodeAt(pos)?.type.name!=='url')return;event.preventDefault();event.stopPropagation();editor.dispatch(editor.state.tr.setSelection(NodeSelection.create(editor.state.doc,pos)))},{passive:false})
   return {dom,ignoreMutation:()=>true}

  }},
 })
 function setValue(value,force=false){if(destroyed)return;value=safeValue(value);if(!force&&value===serializeComposer(view.state.doc))return;editing=null;const doc=plainDocument(value);view.updateState(EditorState.create({schema,doc,selection:TextSelection.atEnd(doc),plugins:plugins()}));notifySelection()}
 function setSelectionRange(start,end=start){
  if(destroyed)return;const length=serializeComposer(view.state.doc).length;start=Math.max(0,Math.min(length,Number(start)||0));end=Math.max(start,Math.min(length,Number(end)||0))
  // A partial raw-URL selection needs text, rather than half an atomic node.
  const inside=positions(view.state.doc).parts.filter(part=>part.atom&&(start>part.start&&start<part.end||end>part.start&&end<part.end))
  if(inside.length){const tr=view.state.tr;for(const part of inside.reverse())tr.replaceWith(part.from,part.to,schema.text(view.state.doc.nodeAt(part.from).attrs.raw));expanding=true;view.dispatch(tr.setMeta('inlineExpand',true).setMeta('addToHistory',false));expanding=false}
  view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc,documentPosition(view.state.doc,start),documentPosition(view.state.doc,end))))
 }
 function isAtVisualEdge(direction){
  const selection=view.state.selection;if(!selection.empty)return false
  try{const caret=view.coordsAtPos(selection.head),edge=view.coordsAtPos(direction==='older'?1:view.state.doc.content.size-1);return direction==='older'?caret.top<=edge.top+2:caret.bottom>=edge.bottom-2}catch{return direction==='older'?rawOffset(view.state.doc,selection.head)===0:rawOffset(view.state.doc,selection.head)===serializeComposer(view.state.doc).length}
 }
 const descriptors={value:{configurable:true,get:()=>serializeComposer(view.state.doc),set:value=>{setValue(value);options.onChange?.(serializeComposer(view.state.doc))}},selectionStart:{configurable:true,get:()=>rawOffset(view.state.doc,view.state.selection.from)},selectionEnd:{configurable:true,get:()=>rawOffset(view.state.doc,view.state.selection.to)},setSelectionRange:{configurable:true,value:setSelectionRange},isAtVisualEdge:{configurable:true,value:isAtVisualEdge}}
 const previous=new Map(Object.keys(descriptors).map(key=>[key,Object.getOwnPropertyDescriptor(host,key)]));Object.defineProperties(host,descriptors)
 return {update(next){if(destroyed)return;const reset=Object.hasOwn(next,'historyKey')&&next.historyKey!==options.historyKey||Object.hasOwn(next,'historyRevision')&&next.historyRevision!==options.historyRevision;options={...options,...next};if(Object.hasOwn(next,'value')||reset)setValue(Object.hasOwn(next,'value')?next.value:serializeComposer(view.state.doc),reset);view.setProps({attributes:attrs(),editable:()=>!options.readOnly})},destroy(){if(destroyed)return;destroyed=true;view.destroy();for(const [key,descriptor]of previous)if(descriptor)Object.defineProperty(host,key,descriptor);else delete host[key]},get value(){return serializeComposer(view.state.doc)},getValue:()=>serializeComposer(view.state.doc),setValue,resetHistory:()=>setValue(serializeComposer(view.state.doc),true),editSelectedLink:()=>{const selection=selectedLink();return selection?expand(selection.from):false},removeSelectedLink:()=>{const selection=selectedLink();if(!selection||options.readOnly)return false;view.dispatch(view.state.tr.deleteSelection());return true},clearSelectedLink:()=>{const selection=selectedLink();if(selection)view.dispatch(view.state.tr.setSelection(TextSelection.near(view.state.doc.resolve(selection.to))))},get selectionStart(){return host.selectionStart},get selectionEnd(){return host.selectionEnd},setSelectionRange,focus:()=>view.focus(),isAtVisualEdge,view}
}
