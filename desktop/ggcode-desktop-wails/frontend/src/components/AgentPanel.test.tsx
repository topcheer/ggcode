// @vitest-environment jsdom
// AgentPanel (peer-agents US3 / US7, review P1-6): the composer is disabled
// for an agent that cannot run here (its reason is the placeholder), a post
// from the panel is announced as public (it goes to the Room as the human),
// and a live agent's composer sends on Enter.

import { describe, it, expect, vi, afterEach } from 'vitest'
import React from 'react'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'

if (typeof globalThis.localStorage === 'undefined' || !globalThis.localStorage) {
  const store: Record<string, string> = {}
  const lsMock = {
    getItem: (k: string) => store[k] ?? null,
    setItem: (k: string, v: string) => { store[k] = v },
    removeItem: (k: string) => { delete store[k] },
    clear: () => { for (const k of Object.keys(store)) delete store[k] },
  }
  Object.defineProperty(globalThis, 'localStorage', { value: lsMock, writable: true, configurable: true })
}

import { I18nProvider } from '../i18n'
import { AgentPanel } from './AgentPanel'
import type { FleetAgent } from '../types'

afterEach(cleanup)

const base: FleetAgent = { name: 'alice', role: 'dev', status: 'idle', workspace: '/host/.ggcode/worktrees/alice', isRoom: false, unread: 0, approvals: 0, canClose: true }

function renderPanel(agent: FleetAgent) {
  const onSend = vi.fn()
  render(
    <I18nProvider initialLocale="en">
      <AgentPanel agent={agent} items={[]} onBack={vi.fn()} onSend={onSend} onClose={vi.fn()} onCatchUp={vi.fn()} />
    </I18nProvider>,
  )
  return onSend
}

describe('AgentPanel composer', () => {
  it('is disabled for an unavailable agent, with the reason as placeholder, and says panel posts are public', () => {
    const onSend = renderPanel({ ...base, status: 'unavailable', reason: "the desktop process cannot build another agent's runtime yet" })
    const compose = screen.getByTestId('agent-compose') as HTMLTextAreaElement
    expect(compose.disabled).toBe(true)
    expect(compose.placeholder).toContain("cannot build another agent's runtime")
    expect((screen.getByTestId('agent-send') as HTMLButtonElement).disabled).toBe(true)
    fireEvent.keyDown(compose, { key: 'Enter' })
    expect(onSend).not.toHaveBeenCalled()
    // The hint names the agent: the post is a public Room message @alice.
    const hint = screen.getByTestId('agent-compose-hint')
    expect(hint.textContent).toContain('Room')
    expect(hint.textContent).toContain('@alice')
  })

  it('falls back to the status word when the unavailable agent carries no reason', () => {
    renderPanel({ ...base, status: 'unavailable' })
    const compose = screen.getByTestId('agent-compose') as HTMLTextAreaElement
    expect(compose.disabled).toBe(true)
    expect(compose.placeholder).toBe('Not running in this process')
  })

  it('sends on Enter for a live agent and says the post is public', () => {
    const onSend = renderPanel(base)
    const compose = screen.getByTestId('agent-compose') as HTMLTextAreaElement
    expect(compose.disabled).toBe(false)
    expect(compose.placeholder).toContain('@alice')
    expect(screen.getByTestId('agent-compose-hint').textContent).toContain('@alice')
    fireEvent.change(compose, { target: { value: '  status?  ' } })
    fireEvent.keyDown(compose, { key: 'Enter' })
    expect(onSend).toHaveBeenCalledWith('status?')
    expect(compose.value).toBe('')
  })

  // P0-1: a Room wake is mirrored into the ring as a prompt item (the human's
  // words the turn started with) - rendered as such, not as the agent's text.
  it('renders a woken prompt item as the Room digest the agent was started with', () => {
    render(
      <I18nProvider initialLocale="en">
        <AgentPanel agent={base} items={[
          { seq: 1, at: '2026-12-28T09:00:00Z', kind: 'prompt', text: '【Room】alice 被叫醒 …\n> human: @alice please review' },
          { seq: 2, at: '2026-12-28T09:00:02Z', kind: 'text', text: 'on it' },
        ]} onBack={vi.fn()} onSend={vi.fn()} onClose={vi.fn()} onCatchUp={vi.fn()} />
      </I18nProvider>,
    )
    const prompt = screen.getByTestId('agent-prompt-1')
    expect(prompt.textContent).toContain('woken in the Room')
    expect(prompt.textContent).toContain('@alice please review')
    expect(prompt.textContent).not.toContain('on it')
    expect(screen.getByTestId('agent-text-2').textContent).toContain('on it')
  })
})
