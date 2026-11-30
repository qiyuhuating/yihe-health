const MAX_ENTRIES = 100
const DEFAULT_TTL_MS = 30_000

interface CacheEntry<T> {
  value: T
  expiresAt: number
}

const cache = new Map<string, CacheEntry<unknown>>()

export function getReadCache<T>(key: string): T | undefined {
  const entry = cache.get(key)
  if (!entry) return undefined
  if (Date.now() > entry.expiresAt) {
    cache.delete(key)
    return undefined
  }
  // Refresh LRU recency.
  cache.delete(key)
  cache.set(key, entry)
  return entry.value as T
}

export function setReadCache<T>(key: string, value: T, ttlMs = DEFAULT_TTL_MS): void {
  if (!Number.isFinite(ttlMs) || ttlMs <= 0) {
    cache.delete(key)
    return
  }
  if (cache.has(key)) {
    cache.delete(key)
  } else {
    while (cache.size >= MAX_ENTRIES) {
      const oldest = cache.keys().next().value
      if (oldest === undefined) break
      cache.delete(oldest)
    }
  }
  cache.set(key, { value, expiresAt: Date.now() + ttlMs })
}

export function invalidateReadCache(prefix?: string): void {
  if (!prefix) {
    cache.clear()
    return
  }
  for (const key of cache.keys()) {
    if (key.startsWith(prefix)) cache.delete(key)
  }
}

export function clearReadCache(): void {
  cache.clear()
}
