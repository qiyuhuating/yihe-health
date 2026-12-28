import { mount } from '@vue/test-utils'
import { defineComponent } from 'vue'
import { expect, it } from 'vitest'
import HarmonyWatchSetup from '@/components/HarmonyWatchSetup.vue'
import installElement from '@/element'

it('guides device setup with an HTTPS host, keeping credentials out of address configuration', async () => {
  const Input = defineComponent({ props: ['modelValue'], emits: ['update:modelValue'], template: '<input :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />' })
  const Button = defineComponent({ template: '<button><slot /></button>' })
  const view = mount(HarmonyWatchSetup, { props: { deviceNo: 'WATCH001' }, global: { stubs: { ElInput: Input, ElButton: Button, ElRadioGroup: true, ElRadioButton: true } } })
  try {
    await view.get('input').setValue('http://192.168.1.10')
    expect(view.find('[role="alert"]').exists()).toBe(true)
    expect(view.find('button').exists()).toBe(false)
    await view.get('input').setValue('https://care.example.com')
    expect(view.find('[role="alert"]').exists()).toBe(false)
    expect(view.get('button').text()).toContain('复制后台地址')
    expect(view.text()).toContain('WATCH001')
    expect(view.text()).toContain('家属邀请码不能用于设备绑定')
    await view.get('input').setValue('https://care.example.com/?secret=key')
    expect(view.find('button').exists()).toBe(false)
  } finally { view.unmount() }
})

it('switches the real registered environment controls between device and emulator', async () => {
  const view = mount(HarmonyWatchSetup, { props: { deviceNo: 'WATCH002' }, global: { plugins: [installElement] } })
  try {
    const radios = view.findAll('input[type="radio"]')
    expect(radios).toHaveLength(2)
    await view.get('input[placeholder="https://care.example.com"]').setValue('https://care.example.com')
    expect(view.text()).toContain('复制后台地址')
    await view.get('input[type="radio"][value="emulator"]').setValue(true)
    expect(view.text()).toContain('http://127.0.0.1:18796')
    expect(view.find('input[placeholder="https://care.example.com"]').exists()).toBe(false)
    await view.get('input[type="radio"][value="device"]').setValue(true)
    expect((view.get('input[placeholder="https://care.example.com"]').element as HTMLInputElement).value).toBe('https://care.example.com')
  } finally { view.unmount() }
})
