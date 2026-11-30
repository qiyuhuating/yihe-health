import { afterEach, describe, expect, it, vi } from 'vitest'
import { clearReadCache, getReadCache, invalidateReadCache, setReadCache } from '@/composables/readCache'
import { createLatestRead } from '@/composables/latestRead'

describe('readCache', () => {
  afterEach(() => {
    clearReadCache()
    vi.useRealTimers()
  })

  it('returns cached values before TTL expiry and evicts expired entries', () => {
    vi.useFakeTimers()
    vi.setSystemTime(1_000)
    setReadCache('k1', { count: 1 }, 5_000)
    expect(getReadCache<{ count: number }>('k1')).toEqual({ count: 1 })

    vi.setSystemTime(6_001)
    expect(getReadCache('k1')).toBeUndefined()
  })

  it('enforces bounded LRU capacity and refreshes recency on get', () => {
    for (let i = 0; i < 100; i++) {
      setReadCache(`item:${i}`, i)
    }
    // Touch item:0 so item:1 becomes the oldest.
    expect(getReadCache('item:0')).toBe(0)
    setReadCache('item:100', 100)

    expect(getReadCache('item:0')).toBe(0)
    expect(getReadCache('item:1')).toBeUndefined()
    expect(getReadCache('item:100')).toBe(100)
  })

  it('invalidates by prefix or clears all entries', () => {
    setReadCache('/api/v1/residents:p1', [1])
    setReadCache('/api/v1/residents:p2', [2])
    setReadCache('/api/v1/guardians:p1', [3])

    invalidateReadCache('/api/v1/residents:')
    expect(getReadCache('/api/v1/residents:p1')).toBeUndefined()
    expect(getReadCache('/api/v1/residents:p2')).toBeUndefined()
    expect(getReadCache('/api/v1/guardians:p1')).toEqual([3])

    invalidateReadCache()
    expect(getReadCache('/api/v1/guardians:p1')).toBeUndefined()
  })
})

describe('createLatestRead SWR mode', () => {
  afterEach(() => {
    clearReadCache()
  })

  it('serves cached data synchronously without busy flicker and revalidates in background', async () => {
    const accepted: string[] = []
    const busyStates: boolean[] = []
    const onCacheHit = vi.fn()
    let callCount = 0

    const reader = createLatestRead(
      async (id: string) => {
        callCount++
        return `${id}:v${callCount}`
      },
      value => accepted.push(value),
      () => {},
      value => busyStates.push(value),
      { swr: { key: id => `swr:${id}`, ttlMs: 30_000, onCacheHit } }
    )

    // Cold read: sets busy(true) -> network -> busy(false)
    await reader.run('a')
    expect(accepted).toEqual(['a:v1'])
    expect(busyStates).toEqual([true, false])
    expect(onCacheHit).not.toHaveBeenCalled()

    // Warm read: synchronous cache hit without busy(true), then background refresh
    const pending = reader.run('a')
    expect(accepted).toEqual(['a:v1', 'a:v1'])
    expect(onCacheHit).toHaveBeenCalledTimes(1)
    expect(busyStates).toEqual([true, false])

    await pending
    expect(accepted).toEqual(['a:v1', 'a:v1', 'a:v2'])

    // Invalidate forces next read to go cold again
    reader.invalidate('swr:')
    await reader.run('a')
    expect(busyStates).toEqual([true, false, true, false])
    expect(accepted).toEqual(['a:v1', 'a:v1', 'a:v2', 'a:v3'])
    reader.dispose()
  })
})
