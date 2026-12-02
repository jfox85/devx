import { describe,it,expect,afterEach,vi } from 'vitest'
import { NodeSelection, TextSelection } from 'prosemirror-state'
import { undo,redo } from 'prosemirror-history'
import { createInlineComposer } from './inlineComposer.js'
const editors=[]
function setup(options={}){const host=document.createElement('div');document.body.append(host);const onChange=vi.fn(),editor=createInlineComposer(host,{onChange,...options});editors.push({editor,host});return {host,editor,onChange}}
afterEach(()=>{for(const {editor,host}of editors.splice(0)){editor.destroy();host.remove()}})
function paste(host,text,html='<img src=x onerror=evil()>'){const event=new Event('paste',{bubbles:true,cancelable:true});Object.defineProperty(event,'clipboardData',{value:{getData:type=>type==='text/plain'?text:html}});host.dispatchEvent(event);return event}
function key(host,key,extra={}){const event=new KeyboardEvent('keydown',{key,bubbles:true,cancelable:true,...extra});host.dispatchEvent(event);return event}
const URL='https://agentlibrary.croutonhq.com/#/p/prj_123/a/art_AKbzFS123456?view=1'
describe('real inline composer',()=>{
 it('roundtrips literal text, duplicate exact URLs, blank lines and trailing newlines',()=>{
  const value=`one ${URL}\n\n${URL}\n`,{host,editor}=setup({value})
  expect(editor.value).toBe(value);expect(host.querySelectorAll('[data-inline-url]')).toHaveLength(2)
  expect(host.textContent).not.toContain('prj_123');expect(host.value).toBe(value)
 })
 it('pastes plain text only and makes link atoms in a single undo/redo group',()=>{
  const {host,editor,onChange}=setup({value:'before '});editor.setSelectionRange(7)
  paste(host,URL+'\nnext\n')
  expect(editor.value).toBe('before '+URL+'\nnext\n');expect(host.querySelector('[data-inline-url]')).not.toBe(null);expect(host.querySelector('img[src="x"]')).toBe(null)
  expect(onChange).toHaveBeenCalledTimes(1)
  undo(editor.view.state,editor.view.dispatch);expect(editor.value).toBe('before ')
  redo(editor.view.state,editor.view.dispatch);expect(editor.value).toBe('before '+URL+'\nnext\n')
 })
 it('separates native cut undo from the preceding paste',()=>{
  const {host,editor}=setup();paste(host,'before '+URL+' after');const before=editor.value
  editor.setSelectionRange(7,7+URL.length);editor.view.dispatch(editor.view.state.tr.deleteSelection().setMeta('uiEvent','cut'))
  undo(editor.view.state,editor.view.dispatch);expect(editor.value).toBe(before)
 })
 it('selects a short touch tap on an inline atom without editing or posting',()=>{
  const onSelectLink=vi.fn(),{host,editor,onChange}=setup({value:URL,onSelectLink}),chip=host.querySelector('[data-inline-url]')
  for(const type of ['touchstart','touchend']){const event=new Event(type,{bubbles:true,cancelable:true});Object.defineProperty(event,type==='touchstart'?'touches':'changedTouches',{value:[{clientX:20,clientY:30}]});chip.dispatchEvent(event)}
  expect(editor.view.state.selection instanceof NodeSelection).toBe(true);expect(onSelectLink.mock.lastCall[0].href).toBe(URL);expect(onChange).not.toHaveBeenCalled()
 })
 it('separates URL edit undo from the preceding paste',()=>{
  const {host,editor}=setup();vi.spyOn(editor.view,'focus').mockImplementation(()=>{})
  paste(host,'before '+URL+' after');editor.view.dispatch(editor.view.state.tr.setSelection(NodeSelection.create(editor.view.state.doc,8)));expect(editor.editSelectedLink()).toBe(true)
  editor.view.dispatch(editor.view.state.tr.insertText('https://nibit.app'));key(host,'Enter');expect(editor.value).toBe('before https://nibit.app after')
  undo(editor.view.state,editor.view.dispatch);expect(editor.value).toBe('before '+URL+' after')
 })
 it('waits for a typed delimiter and leaves inline and fenced code URLs literal',()=>{
  const {host,editor}=setup();editor.view.dispatch(editor.view.state.tr.insertText('https://toneclone.ai'))
  expect(host.querySelector('[data-inline-url]')).toBe(null)
  editor.view.dispatch(editor.view.state.tr.insertText(' '));expect(host.querySelector('[data-inline-url]')).not.toBe(null)
  editor.setValue('`https://toneclone.ai`\n```\nhttps://nibit.app\n```');expect(host.querySelectorAll('[data-inline-url]')).toHaveLength(0)
 })
 it('serializes selected atoms and mixed partial slices to full raw clipboard text',()=>{
  const {editor}=setup({value:'before '+URL+' after\nlast'}),view=editor.view
  const atom=[];view.state.doc.descendants((node,pos)=>{if(node.type.name==='url')atom.push(pos)})
  const selection=NodeSelection.create(view.state.doc,atom[0]);const serializer=view.someProp('clipboardTextSerializer')
  expect(serializer(selection.content())).toBe(URL)
  editor.setSelectionRange(2,editor.value.length-2)
  expect(serializer(view.state.selection.content())).toBe(editor.value.slice(2,-2))
 })
 it('expands selected URLs before parent Enter and supports Escape restoration and editing commit',()=>{
  const parent=vi.fn(),{host,editor}=setup({value:URL,onKeydown:parent});editor.view.dispatch(editor.view.state.tr.setSelection(NodeSelection.create(editor.view.state.doc,1)))
  key(host,'Enter');expect(parent).not.toHaveBeenCalled();expect(host.querySelector('[data-inline-url]')).toBe(null);expect(editor.selectionEnd-editor.selectionStart).toBe(URL.length)
  editor.view.dispatch(editor.view.state.tr.insertText('https://nibit.app'))
  key(host,'Escape');expect(editor.value).toBe(URL);expect(host.querySelector('[data-inline-url]')).not.toBe(null)
  editor.view.dispatch(editor.view.state.tr.setSelection(NodeSelection.create(editor.view.state.doc,1)));editor.editSelectedLink();editor.view.dispatch(editor.view.state.tr.insertText('https://toneclone.ai'));key(host,'Enter')
  expect(editor.value).toBe('https://toneclone.ai');expect(host.querySelector('[data-inline-url]')).not.toBe(null);expect(parent).not.toHaveBeenCalled()
 })
 it('deselects URL atoms on Escape before parent history shortcuts',()=>{
  const parent=vi.fn(),{host,editor}=setup({value:URL,onKeydown:parent})
  editor.view.dispatch(editor.view.state.tr.setSelection(NodeSelection.create(editor.view.state.doc,1)))
  key(host,'Escape');expect(parent).not.toHaveBeenCalled();expect(editor.view.state.selection instanceof NodeSelection).toBe(false);expect(editor.value).toBe(URL)
 })
 it.each(['Enter','Escape','blur'])('keeps edited ranges valid after delimiter auto-linking and further typing (%s)',action=>{
  const parent=vi.fn(),{host,editor}=setup({value:'https://toneclone.ai',onKeydown:parent})
  editor.view.dispatch(editor.view.state.tr.setSelection(NodeSelection.create(editor.view.state.doc,1)));editor.editSelectedLink()
  editor.view.dispatch(editor.view.state.tr.insertText('https://nibit.app'));editor.view.dispatch(editor.view.state.tr.insertText(' '));editor.view.dispatch(editor.view.state.tr.insertText('tail'))
  if(action==='blur')host.dispatchEvent(new FocusEvent('blur'));else key(host,action)
  expect(editor.value).toBe(action==='Escape'?'https://toneclone.ai':'https://nibit.app tail');expect(parent).not.toHaveBeenCalled()
 })
 it('maps raw UTF16 selections and expands only partial URL selections',()=>{
  const {host,editor}=setup({value:'😀 '+URL+' end'})
  editor.setSelectionRange(3,3+URL.length);expect(editor.selectionStart).toBe(3);expect(editor.selectionEnd).toBe(3+URL.length)
  editor.setSelectionRange(8,12);expect(editor.selectionStart).toBe(8);expect(editor.selectionEnd).toBe(12);expect(host.querySelector('[data-inline-url]')).toBe(null)
 })
 it('resets undo history across external conversation values and puts caret at end',()=>{
  const {editor,host,onChange}=setup({value:'old private draft'});editor.view.dispatch(editor.view.state.tr.insertText('edit'))
  editor.update({value:'new conversation'});expect(editor.selectionStart).toBe(16);expect(undo(editor.view.state,editor.view.dispatch)).toBe(false);expect(editor.value).toBe('new conversation')
  host.value='/help ';expect(onChange).toHaveBeenLastCalledWith('/help ');expect(editor.selectionStart).toBe(6)
 })
 it('resets identical-text conversation or recall history and omits absent ARIA attributes',()=>{
  const {editor,host}=setup({value:'a',historyKey:'session1',attributes:{'aria-controls':undefined,'aria-describedby':null}})
  editor.view.dispatch(editor.view.state.tr.insertText('b'));const value=editor.value
  editor.update({value,historyKey:'session2'});expect(undo(editor.view.state,editor.view.dispatch)).toBe(false)
  editor.view.dispatch(editor.view.state.tr.insertText('c'));editor.update({value:editor.value,historyRevision:1});expect(undo(editor.view.state,editor.view.dispatch)).toBe(false)
  expect(host.hasAttribute('aria-controls')).toBe(false);expect(host.hasAttribute('aria-describedby')).toBe(false)
 })
 it('honors readonly, file-paste hooks, and rejects HTML-only or credential URL atoms',()=>{
  const {host,editor}=setup({value:'locked',readOnly:true});paste(host,'change');editor.view.dispatch(editor.view.state.tr.insertText('change'));expect(editor.value).toBe('locked');expect(host.contentEditable).toBe('false')
  const hook=vi.fn(event=>event.preventDefault());editor.update({readOnly:false,onPaste:hook});paste(host,'change');expect(hook).toHaveBeenCalled();expect(editor.value).toBe('locked')
  editor.update({onPaste:null});paste(host,'');expect(editor.value).toBe('locked')
  editor.setValue('https://user:password@example.com');expect(host.querySelector('[data-inline-url]')).toBe(null)
 })
 it('passes parent shortcuts first, handles shift-enter, and never submits composing Enter',()=>{
  const parent=vi.fn(event=>{if(event.key==='ArrowUp')event.preventDefault()}),{host,editor}=setup({value:'a',onKeydown:parent});editor.setSelectionRange(1)
  expect(key(host,'ArrowUp').defaultPrevented).toBe(true)
  key(host,'Enter',{shiftKey:true});expect(editor.value).toBe('a\n')
  parent.mockClear();const before=editor.value;key(host,'Enter',{isComposing:true});expect(parent).not.toHaveBeenCalled();expect(editor.value).toBe(before);key(host,'Enter',{keyCode:229});expect(editor.value).toBe(before)
 })
 it('provides safe selected-link popup callbacks and generic icon fallback',()=>{
  const callback=vi.fn(),{host,editor}=setup({value:'http://localhost:3000/a',onSelectLink:callback});editor.view.dispatch(editor.view.state.tr.setSelection(NodeSelection.create(editor.view.state.doc,1)))
  expect(callback.mock.lastCall[0].raw).toBe('http://localhost:3000/a');expect(host.querySelector('svg')).not.toBe(null);expect(host.querySelector('img[src]')).toBe(null)
  editor.removeSelectedLink();expect(editor.value).toBe('');expect(callback).toHaveBeenLastCalledWith(null)
 })
})

 it('restores escaped URL chips on Escape without changing their source',()=>{
  const raw=String.raw`https\://agentlibrary.croutonhq.com/crouton-creations/redline/a/art_xyHdmI1L-NEUTrQD`,href=raw.replace('\\:',':')
  const {host,editor}=setup({value:raw})
  expect(host.querySelector('[data-inline-url]').title).toBe(href)
  editor.view.dispatch(editor.view.state.tr.setSelection(NodeSelection.create(editor.view.state.doc,1)));editor.editSelectedLink()
  editor.view.dispatch(editor.view.state.tr.insertText('https://nibit.app'));key(host,'Escape')
  expect(editor.value).toBe(raw);expect(host.querySelector('[data-inline-url]').title).toBe(href)
 })

 it('commits unchanged escaped URL edits on Enter as a chip',()=>{
  const raw=String.raw`http\://127.0.0.1:57714/claudini`,{host,editor}=setup({value:raw})
  editor.view.dispatch(editor.view.state.tr.setSelection(NodeSelection.create(editor.view.state.doc,1)));editor.editSelectedLink();key(host,'Enter')
  expect(editor.value).toBe(raw);expect(host.querySelector('[data-inline-url]')).not.toBe(null)
  expect(host.querySelector('[data-inline-url]').title).toBe('http://127.0.0.1:57714/claudini')
 })
