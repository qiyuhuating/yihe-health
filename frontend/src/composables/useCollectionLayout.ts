import { onBeforeUnmount, onMounted, ref } from 'vue'

/** A reactive matchMedia breakpoint shared with responsive layouts. */
export function useCollectionLayout(breakpoint = 1100) {
  const query = typeof window !== 'undefined' && typeof window.matchMedia === 'function'
    ? window.matchMedia(`(max-width: ${breakpoint}px)`)
    : null
  const mobileLayout = ref(query?.matches ?? false)
  const update = (event: MediaQueryListEvent) => { mobileLayout.value = event.matches }

  onMounted(() => {
    if (!query) return
    query.addEventListener('change', update)
    mobileLayout.value = query.matches
  })
  onBeforeUnmount(() => query?.removeEventListener('change', update))
  return mobileLayout
}
