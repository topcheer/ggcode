// @vitest-environment jsdom
// Regression for the "/" crash: ChatView's slash-filter useMemo read `inputRef`
// before its `const` declaration (temporal dead zone) whenever the input started
// with "/", which threw ReferenceError during render and unmounted the whole
// tree. Wails bindings and runtime events are mocked.
import { describe, it, expect, vi } from 'vitest'
import { render, fireEvent, act } from '@testing-library/react'

type Listener = (ev: unknown) => void
const listeners = new Map<string, Set<Listener>>()

vi.mock('../../wailsjs/runtime/runtime', () => ({
  EventsOn: (name: string, cb: Listener) => {
    if (!listeners.has(name)) listeners.set(name, new Set())
    listeners.get(name)!.add(cb)
    return () => listeners.get(name)?.delete(cb)
  },
  EventsOff: (name: string) => listeners.delete(name),
  ClipboardGetText: vi.fn().mockResolvedValue(''),
  BrowserOpenURL: vi.fn(),
}))

// ChatView imports the bindings as a namespace; answer every method with a
// Promise of a shape-safe default so mount-time effects do not blow up.
// Everything lives inside the factory: vi.mock is hoisted, so a top-level
// Proxy would itself be in its temporal dead zone when the factory runs.
vi.mock('../../wailsjs/go/main/App', () => {
  const defaults = (name: string) => {
    if (/^(List|Get)?(Sessions|Workspaces|Endpoints|Teams|Backups|Projects|Skills|CronJobs|Notifications|Memories|History)/.test(name)) return []
    if (/^(Get|Load)(Full)?Config|Usage|Status|Limits?$/.test(name)) return {}
    if (/^(Is|Has|Can)/.test(name)) return false
    return ''
  }
  return new Proxy({}, {
    // `then` and symbols must stay undefined or vitest treats the module as a thenable.
    get: (_, name) => (typeof name !== 'string' || name === 'then') ? undefined : vi.fn().mockResolvedValue(defaults(name)),
    has: () => true,
  })
})

import { ChatView } from './ChatView'

const flush = async (ms = 20) => { await act(async () => { await new Promise(r => setTimeout(r, ms)) }) }

describe('ChatView slash menu', () => {
  it('typing "/" opens the command list instead of crashing (TDZ regression)', async () => {
    const { container } = render(<ChatView sessionId="s1" workspace="/tmp/ws" />)
    await flush()
    const ta = container.querySelector('textarea')
    expect(ta).toBeTruthy()
    // Before the fix this change threw:
    //   ReferenceError: Cannot access 'inputRef' before initialization
    fireEvent.change(ta!, { target: { value: '/' } })
    await flush()
    expect(container.textContent).toContain('/help')
    expect(container.textContent).toContain('/compact')
  })

  it('a plain message never opens the command list', async () => {
    const { container } = render(<ChatView sessionId="s2" workspace="/tmp/ws" />)
    await flush()
    fireEvent.change(container.querySelector('textarea')!, { target: { value: 'hello / world' } })
    await flush()
    expect(container.textContent).not.toContain('/compact')
  })
})
