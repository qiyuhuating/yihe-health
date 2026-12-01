import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import VirtualScrollList from '@/components/VirtualScrollList.vue'

describe('VirtualScrollList', () => {
  it('renders only a bounded O(1) window of items for large lists', async () => {
    const items = Array.from({ length: 200 }, (_, i) => ({ id: i, label: `项目-${i}` }))
    const wrapper = mount(VirtualScrollList, {
      props: {
        items,
        itemHeight: 40,
        overscan: 4,
        height: '360px',
        itemKey: (item: unknown) => (item as { id: number }).id
      },
      slots: {
        default: ({ item }: { item: unknown }) => (item as { label: string }).label
      }
    })

    try {
      expect(wrapper.get('.virtual-scroll-spacer').attributes('style')).toContain('height: 8000px')
      const initialRows = wrapper.findAll('[role="listitem"]')
      // viewport 360 / 40 = 9 visible + overscan 4 = 13 rows (far fewer than 200)
      expect(initialRows.length).toBe(13)
      expect(initialRows[0].text()).toBe('项目-0')

      const container = wrapper.get('[role="list"]')
      Object.defineProperty(container.element, 'scrollTop', { value: 2000, configurable: true })
      await container.trigger('scroll')

      const scrolledRows = wrapper.findAll('[role="listitem"]')
      // start = 2000/40 - 4 = 46; end = 50 + 9 + 4 = 63 => 17 rows
      expect(scrolledRows.length).toBe(17)
      expect(scrolledRows[0].text()).toBe('项目-46')
      expect(wrapper.get('.virtual-scroll-window').attributes('style')).toContain('translateY(1840px)')
    } finally {
      wrapper.unmount()
    }
  })

  it('handles empty lists cleanly', () => {
    const wrapper = mount(VirtualScrollList, {
      props: { items: [], itemHeight: 40 }
    })
    expect(wrapper.findAll('[role="listitem"]')).toHaveLength(0)
    expect(wrapper.get('.virtual-scroll-spacer').attributes('style')).toContain('height: 0px')
    wrapper.unmount()
  })
})
