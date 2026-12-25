import {describe,it,expect,vi,afterEach} from 'vitest'
import {openArtifactExternally,downloadArtifactFile} from '../artifacts/artifactActions.js'
const file={id:'library-file',externalLibrary:true,originalURL:'https://agentlibrary.croutonhq.com/team/project/a/art_one',url:'/api/agent-library/file?url=test',file:'report.pdf'}
afterEach(()=>{delete window.go;vi.restoreAllMocks()})
describe('external library desktop actions',()=>{
 it('opens the original Agent Library URL using the native host',async()=>{
  const OpenExternal=vi.fn().mockResolvedValue(undefined);window.go={main:{Host:{OpenExternal}}};const open=vi.spyOn(window,'open').mockImplementation(()=>null)
  await openArtifactExternally('session',file);expect(OpenExternal).toHaveBeenCalledWith(file.originalURL);expect(open).not.toHaveBeenCalled()
 })
 it('hands downloads to Agent Library in the browser with explicit feedback',async()=>{
  const OpenExternal=vi.fn().mockResolvedValue(undefined);window.go={main:{Host:{OpenExternal}}}
  expect(await downloadArtifactFile('session',file)).toBe('Opened Agent Library in your browser to download the file.')
  expect(OpenExternal).toHaveBeenCalledWith(file.originalURL)
 })
 it('propagates native opening failures for the viewer status',async()=>{
  window.go={main:{Host:{OpenExternal:vi.fn().mockRejectedValue(new Error('Cannot open browser'))}}}
  await expect(openArtifactExternally('session',file)).rejects.toThrow('Cannot open browser')
 })
})
describe('local chat file desktop actions',()=>{
 const local={id:'local:/w/plan.md',localFile:'/w/plan.md',url:'/api/pi-chat/file?path=x',file:'plan.md',chatFile:{session:'s',window:'2',instance:'inst',path:'/w/plan.md'}}
 it('opens and saves through the native host, which re-checks the path',async()=>{
  const OpenChatFile=vi.fn().mockResolvedValue(undefined),DownloadChatFile=vi.fn().mockResolvedValue('/Users/me/Downloads/plan.md');window.go={main:{Host:{OpenChatFile,DownloadChatFile}}}
  const open=vi.spyOn(window,'open').mockImplementation(()=>null)
  await openArtifactExternally('s',local);expect(OpenChatFile).toHaveBeenCalledWith('s',2,'inst','/w/plan.md');expect(open).not.toHaveBeenCalled()
  expect(await downloadArtifactFile('s',local)).toBe('Saved to /Users/me/Downloads/plan.md');expect(DownloadChatFile).toHaveBeenCalledWith('s',2,'inst','/w/plan.md')
 })
 it('opens the preview URL in a browser',async()=>{
  const open=vi.spyOn(window,'open').mockImplementation(()=>null)
  await openArtifactExternally('s',local);expect(open).toHaveBeenCalledWith(local.url,'_blank','noopener,noreferrer')
 })
})
