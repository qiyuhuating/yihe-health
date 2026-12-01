<template>
  <div
    ref="container"
    class="virtual-scroll-list"
    role="list"
    tabindex="0"
    :style="{ height }"
    @scroll.passive="onScroll"
  >
    <div class="virtual-scroll-spacer" :style="{ height: totalHeight + 'px' }">
      <div class="virtual-scroll-window" :style="{ transform: `translateY(${offsetTop}px)` }">
        <div
          v-for="entry in visibleRows"
          :key="resolveKey(entry.item, entry.index)"
          class="virtual-scroll-item"
          role="listitem"
          :style="{ minHeight: itemHeight + 'px' }"
        >
          <slot :item="entry.item" :index="entry.index" />
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts" generic="T">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'

const props = withDefaults(defineProps<{
  items: readonly T[]
  itemHeight: number
  overscan?: number
  height?: string
  itemKey?: (item: T, index: number) => string | number
}>(), {
  overscan: 4,
  height: '360px'
})

defineSlots<{
  default(props: { item: T; index: number }): unknown
}>()

const container = shallowRef<HTMLElement | null>(null)
const scrollTop = ref(0)
const viewportHeight = ref(360)
let observer: ResizeObserver | null = null

const safeItemHeight = computed(() => Math.max(1, props.itemHeight))
const totalHeight = computed(() => props.items.length * safeItemHeight.value)

const range = computed(() => {
  const total = props.items.length
  if (!total) return { start: 0, end: 0 }
  const rowHeight = safeItemHeight.value
  const visibleCount = Math.ceil(viewportHeight.value / rowHeight)
  const rawStart = Math.floor(scrollTop.value / rowHeight) - props.overscan
  const start = Math.max(0, rawStart)
  const end = Math.min(total, Math.floor(scrollTop.value / rowHeight) + visibleCount + props.overscan)
  return { start, end }
})

const offsetTop = computed(() => range.value.start * safeItemHeight.value)

const visibleRows = computed(() => {
  const { start, end } = range.value
  const rows: Array<{ item: T; index: number }> = []
  for (let i = start; i < end; i++) {
    rows.push({ item: props.items[i], index: i })
  }
  return rows
})

function resolveKey(item: T, index: number): string | number {
  return props.itemKey ? props.itemKey(item, index) : index
}

function onScroll(event: Event): void {
  const target = event.target as HTMLElement | null
  if (target) scrollTop.value = target.scrollTop
}

onMounted(() => {
  if (!container.value) return
  if (container.value.clientHeight > 0) viewportHeight.value = container.value.clientHeight
  if (typeof ResizeObserver !== 'undefined') {
    observer = new ResizeObserver(entries => {
      const h = entries[0]?.contentRect.height
      if (h && h > 0) viewportHeight.value = h
    })
    observer.observe(container.value)
  }
})

onBeforeUnmount(() => {
  observer?.disconnect()
  observer = null
})
</script>

<style scoped>
.virtual-scroll-list {
  overflow-y: auto;
  overscroll-behavior: contain;
  position: relative;
}
.virtual-scroll-spacer {
  position: relative;
  width: 100%;
}
.virtual-scroll-window {
  position: absolute;
  inset: 0 0 auto 0;
  will-change: transform;
}
</style>
