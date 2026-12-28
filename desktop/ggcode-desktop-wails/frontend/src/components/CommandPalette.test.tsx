// @vitest-environment jsdom
import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'
import { CommandPalette } from './CommandPalette'

afterEach(cleanup)
if (!Element.prototype.scrollIntoView) Element.prototype.scrollIntoView = () => {}

describe('CommandPalette keys (hint audit 2026-12-28)', () => {
  it('lets j and k be typed into the search box while arrows still navigate, and lets ⌘K through', () => {
    const onClose = vi.fn()
    const actions = [
      { nameKey: 'cmd.newSession' as never, categoryKey: 'cmd.cat.session' as never, action: () => {} },
      { nameKey: 'cmd.goFiles' as never, categoryKey: 'cmd.cat.view' as never, action: () => {} },
    ]
    render(<CommandPalette onClose={onClose} actions={actions} />)
    const input = document.querySelector('input') as HTMLInputElement
    // Typing j/k inside the search box must not be swallowed by the vim keys.
    expect(fireEvent.keyDown(input, { key: 'j' })).toBe(true)
    expect(fireEvent.keyDown(input, { key: 'k' })).toBe(true)
    // Outside an input the arrows (and j) still navigate - preventDefault marks it.
    expect(fireEvent.keyDown(document.body, { key: 'j' })).toBe(false)
    // A modified k is the global ⌘K toggle, not "up": the palette lets it go.
    expect(fireEvent.keyDown(input, { key: 'k', metaKey: true })).toBe(true)
    // Esc still closes.
    expect(fireEvent.keyDown(input, { key: 'Escape' })).toBe(false)
    expect(onClose).toHaveBeenCalledTimes(1)
  })
})
