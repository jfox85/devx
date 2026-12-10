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
