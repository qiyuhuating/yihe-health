import { afterEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref } from 'vue'
import { useIncrementalList } from '@/composables/useIncrementalList'

describe('useIncrementalList', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('renders small lists synchronously without scheduling frames', () => {
    const raf = vi.fn()
    vi.stubGlobal('requestAnimationFrame', raf)

    const items = ref(Array.from({ length: 10 }, (_, i) => i))
    const scope = effectScope()
    const state = scope.run(() => useIncrementalList(items, { initialCount: 20, batchSize: 20 }))!

    expect(state.visibleItems.value).toHaveLength(10)
    expect(state.hasMore.value).toBe(false)
    expect(raf).not.toHaveBeenCalled()
    scope.stop()
  })

  it('batches large lists across animation frames and supports showAll', async () => {
    const callbacks = new Map<number, FrameRequestCallback>()
    let nextId = 1
    const raf = vi.fn((cb: FrameRequestCallback) => {
      const id = nextId++
      callbacks.set(id, cb)
      return id
    })
    const caf = vi.fn((id: number) => {
      callbacks.delete(id)
    })
    vi.stubGlobal('requestAnimationFrame', raf)
    vi.stubGlobal('cancelAnimationFrame', caf)

    const items = ref(Array.from({ length: 55 }, (_, i) => i))
    const scope = effectScope()
    const state = scope.run(() => useIncrementalList(items, { initialCount: 20, batchSize: 15 }))!

    expect(state.visibleItems.value).toHaveLength(20)
    expect(state.hasMore.value).toBe(true)
    expect(raf).toHaveBeenCalledTimes(1)

    const firstCb = callbacks.get(1)!
    callbacks.delete(1)
    firstCb(16)
    await nextTick()
    expect(state.visibleItems.value).toHaveLength(35)
    expect(state.hasMore.value).toBe(true)

    state.showAll()
    expect(state.visibleItems.value).toHaveLength(55)
    expect(state.hasMore.value).toBe(false)
    expect(caf).toHaveBeenCalled()
    scope.stop()
  })

  it('cancels pending animation frames when the scope is disposed', () => {
    const raf = vi.fn(() => 42)
    const caf = vi.fn()
    vi.stubGlobal('requestAnimationFrame', raf)
    vi.stubGlobal('cancelAnimationFrame', caf)

    const items = ref(Array.from({ length: 50 }, (_, i) => i))
    const scope = effectScope()
    scope.run(() => useIncrementalList(items, { initialCount: 20, batchSize: 20 }))
    expect(raf).toHaveBeenCalledTimes(1)

    scope.stop()
    expect(caf).toHaveBeenCalledWith(42)
  })
})
