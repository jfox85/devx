import { describe, expect, it } from 'vitest'
import { createMessageImageCache, imageKey } from './chatImages.js'

const PNG = Uint8Array.from([137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 13, 73, 72, 68, 82])
const owner = { instance: 'inst-1', session_id: 'pi-s1', history_generation: 0 }

describe('createMessageImageCache binary images', () => {
  it('accepts valid binary PNG bytes matching owner identity', async () => {
    let latest = {}
    const created = []
    const cache = createMessageImageCache({
      getOwner: () => owner,
      fetchImage: async () => ({
        binary: true,
        ...owner,
        message_id: 'm1',
        index: 0,
        mime_type: 'image/png',
        bytes: PNG,
      }),
      onChange: (next) => { latest = next },
      createURL: (blob) => { created.push(blob); return 'blob:ok' },
      revokeURL: () => {},
    })
    await cache.load('m1', 0)
    expect(latest[imageKey('m1', 0)]).toEqual({ status: 'ready', url: 'blob:ok' })
    expect(created[0].type).toBe('image/png')
    expect(created[0].size).toBe(PNG.length)
  })

  it('rejects binary payload with mismatched magic bytes or identity', async () => {
    for (const bad of [
      { binary: true, ...owner, message_id: 'm1', index: 0, mime_type: 'image/png', bytes: Uint8Array.from([1, 2, 3, 4]) },
      { binary: true, ...owner, instance: 'wrong', message_id: 'm1', index: 0, mime_type: 'image/png', bytes: PNG },
    ]) {
      let latest = {}
      const cache = createMessageImageCache({
        getOwner: () => owner,
        fetchImage: async () => bad,
        onChange: (next) => { latest = next },
        createURL: () => 'blob:bad',
        revokeURL: () => {},
      })
      await cache.load('m1', 0)
      expect(latest[imageKey('m1', 0)]?.status).toBe('error')
    }
  })
})
