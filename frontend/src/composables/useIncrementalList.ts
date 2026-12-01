import { computed, getCurrentScope, onScopeDispose, shallowRef, watch, type Ref } from 'vue'

export interface IncrementalListOptions {
  initialCount?: number
  batchSize?: number
}

export function useIncrementalList<T>(
  items: Ref<readonly T[]>,
  options: IncrementalListOptions = {}
) {
  const initialCount = Math.max(1, options.initialCount ?? 20)
  const batchSize = Math.max(1, options.batchSize ?? 20)
  const visibleItems = shallowRef<T[]>([])
  const hasMore = computed(() => visibleItems.value.length < items.value.length)
  let frame: number | null = null

  function cancelFrame(): void {
    if (frame !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(frame)
    }
    frame = null
  }

  function step(): void {
    frame = null
    const all = items.value
    const currentLength = visibleItems.value.length
    if (currentLength >= all.length) return
    const nextEnd = Math.min(all.length, currentLength + batchSize)
    visibleItems.value = all.slice(0, nextEnd)
    if (nextEnd < all.length && typeof requestAnimationFrame === 'function') {
      frame = requestAnimationFrame(step)
    }
  }

  function sync(all: readonly T[]): void {
    cancelFrame()
    if (all.length <= initialCount || typeof requestAnimationFrame !== 'function') {
      visibleItems.value = all.slice()
      return
    }
    visibleItems.value = all.slice(0, initialCount)
    frame = requestAnimationFrame(step)
  }

  function showAll(): void {
    cancelFrame()
    visibleItems.value = items.value.slice()
  }

  watch(items, sync, { immediate: true })
  if (getCurrentScope()) onScopeDispose(cancelFrame)

  return { visibleItems, hasMore, showAll }
}
