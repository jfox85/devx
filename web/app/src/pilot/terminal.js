// One transport per mounted view. Every retry gets new authority. There is
// deliberately no outgoing queue, including for a paste finishing after sleep.
export class TerminalLink {
  constructor(client, handle, surface) {
    this.client=client
    this.handle=handle
    this.surface=surface
    this.attempt=0
  }
  stop(){
    clearTimeout(this.retry)
    clearTimeout(this.timer)
    clearTimeout(this.idle)
    this.controller?.abort()
    this.controller=null
    this.socket?.close()
    this.socket=null
    this.ready=false
    this.permit=null
  }
  async connect(){
    this.stop()
    if(document.hidden)return
    const controller=this.controller=new AbortController()
    const current=()=>this.controller===controller
    const failed=(error)=>{
      if(!current())return
      this.stop()
      if(error?.stale || ++this.attempt>5){
        this.surface.status(error?.stale?error.message:'Terminal disconnected. Check the worker and reconnect.')
        return
      }
      this.surface.status('Reconnecting…')
      this.retry=setTimeout(()=>this.connect(),Math.min(8000,400*2**(this.attempt-1)))
    }
    this.surface.status(this.attempt?'Reconnecting…':'Connecting…')
    try{
      const permit=await this.client.terminal(this.handle,controller.signal)
      if(!current())return
      this.permit=permit
      const ws=this.socket=new WebSocket(permit.url)
      ws.binaryType='arraybuffer'
      this.timer=setTimeout(failed,12000)
      ws.onopen=()=>{
        if(!current())return
        ws.send(permit.ticket)
        ws.send(JSON.stringify(this.surface.size()))
      }
      ws.onclose=ws.onerror=failed
      ws.onmessage=({data})=>{
        if(!current())return
        if(data==='ready' && !this.ready){
          this.surface.reset()
          this.ready=true
          this.attempt=0
          this.resize()
        }else if(data instanceof ArrayBuffer && this.ready){
          this.surface.write(new Uint8Array(data))
          return
        }else if(data!=='pong'||!this.ready)return failed()
        this.live=true
        this.surface.status('')
        clearTimeout(this.timer)
        this.timer=setTimeout(()=>this.ping(false),12000)
      }
      this.fail=failed
    }catch(e){failed(e)}
  }
  ping(checking){
    if(!this.ready || this.socket.readyState!==1)return this.fail?.()
    clearTimeout(this.timer)
    if(checking){
      this.live=false
      this.surface.status('Checking connection…')
    }
    this.timer=setTimeout(this.fail,checking?3500:8000)
    this.socket.send('ping')
  }
  visibility(){
    clearTimeout(this.idle)
    if(document.hidden){
      this.idle=setTimeout(()=>this.stop(),20000)
    }else if(this.ready)this.ping(true)
    else if(!this.controller)this.connect()
  }
  resize(){
    if(this.ready && this.socket.readyState===1)this.socket.send(JSON.stringify(this.surface.size()))
  }
  input(bytes){
    if(!this.ready || !this.live || this.socket.readyState!==1 || this.socket.bufferedAmount>512*1024 || bytes.length>256*1024)return false
    this.socket.send(bytes)
    return true
  }
  async upload(file){
    const permit=this.permit
    if(!this.ready || !this.live)return
    const path=await permit.upload(file)
    if(this.permit===permit && this.ready && this.live)this.surface.paste(path)
  }
}
