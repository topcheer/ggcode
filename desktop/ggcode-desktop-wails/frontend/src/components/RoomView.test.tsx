// @vitest-environment jsdom
// RoomView (peer-agents US7): two agents of two workspaces rendered with
// status / model / workspace in `room · host` order, the stream, the close /
// open actions, the "← Room" back button of an agent panel header, and an
// action's error text (an unknown action reply) shown to the human.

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
  if (typeof window !== 'undefined') {
    Object.defineProperty(window, 'localStorage', { value: lsMock, writable: true, configurable: true })
  }
}

vi.mock('./TopDragBar', () => ({ TopDragBar: () => null }))

import { RoomView, AgentPanelHeader } from './RoomView'
import type { FleetAgent, FleetRoomMessage } from '../types'

afterEach(cleanup)

const agents: FleetAgent[] = [
  { name: 'room', role: 'room', status: 'idle', model: 'glm-5', workspace: '/host', isRoom: true, unread: 0, approvals: 0, canClose: false },
  { name: 'home', role: 'main', status: 'working', inflight: 'read_file', model: 'glm-5', workspace: '/host', isRoom: false, home: true, unread: 0, approvals: 0, canClose: false },
  { name: 'alice', role: 'dev', status: 'idle', model: 'glm-4.7', workspace: '/host/.ggcode/worktrees/alice', isRoom: false, unread: 2, approvals: 1, canClose: true },
  { name: 'bob', role: 'reviewer', status: 'failed', reason: 'provider error', model: 'glm-5-air', workspace: '/host/.ggcode/worktrees/bob', isRoom: false, unread: 0, approvals: 0, canClose: true },
]

const messages: FleetRoomMessage[] = [
  { id: 1, at: '2026-12-27T10:00:00Z', from: 'system', kind: 'notice', text: 'alice 加入' },
  { id: 2, at: '2026-12-27T10:00:05Z', from: 'human', kind: 'post', text: '@alice please review the login flow' },
  { id: 3, at: '2026-12-27T10:00:09Z', from: 'alice', kind: 'post', text: '@human the login fix is ready' },
  { id: 4, at: '2026-12-27T10:00:10Z', from: 'bob', kind: 'assignment', text: '@bob review the form', task: 't-2', urgent: true },
]

function renderRoom(over: Partial<React.ComponentProps<typeof RoomView>> = {}) {
  const onOpenAgent = vi.fn()
  const onCloseAgent = vi.fn()
  const onCatchUp = vi.fn()
  const onPost = vi.fn()
  const onSpawn = vi.fn()
  const props: React.ComponentProps<typeof RoomView> = {
    agents, messages, tab: 'room', onTab: vi.fn(), onOpenAgent, onCloseAgent, onCatchUp, onPost, onSpawn, onOpenHome: vi.fn(),
    board: <div data-testid="board-slot" />, workspace: '/host', ...over,
  }
  const utils = render(<RoomView {...props} />)
  return { ...utils, onOpenAgent, onCloseAgent, onCatchUp, onPost, onSpawn, props }
}

describe('RoomView', () => {
  it('renders the agents of two workspaces with status, model and workspace, room · host first', () => {
    renderRoom()
    const names = screen.getAllByTestId(/^room-agent-/).map(el => el.getAttribute('data-testid'))
    expect(names).toEqual(['room-agent-room', 'room-agent-home', 'room-agent-alice', 'room-agent-bob'])
    // The two workspaces the workers run in.
    expect(screen.getByTestId('agent-workspace-alice').textContent).toContain('…/worktrees/alice')
    expect(screen.getByTestId('agent-workspace-bob').textContent).toContain('…/worktrees/bob')
    expect(screen.getByTestId('agent-workspace-alice').getAttribute('title')).toBe('/host/.ggcode/worktrees/alice')
    // Status words, the current tool while working, the model.
    expect(screen.getByTestId('agent-status-word-home').textContent).toBe('room.status.working')
    expect(screen.getByTestId('room-agent-home').textContent).toContain('read_file')
    expect(screen.getByTestId('agent-status-word-alice').textContent).toBe('room.status.idle')
    expect(screen.getByTestId('agent-status-word-bob').textContent).toBe('room.status.failed')
    expect(screen.getByTestId('room-agent-bob').textContent).toContain('provider error')
    expect(screen.getByTestId('room-agent-alice').textContent).toContain('glm-4.7')
    // Badges.
    expect(screen.getByTestId('agent-unread-alice').textContent).toContain('2')
    expect(screen.getByTestId('room-agent-alice').textContent).toContain('⚠ 1')
    // Only closable agents get a close button.
    expect(screen.getByTestId('agent-close-alice')).toBeTruthy()
    expect(screen.getByTestId('agent-close-bob')).toBeTruthy()
    expect(screen.queryByTestId('agent-close-home')).toBeNull()
    expect(screen.queryByTestId('agent-close-room')).toBeNull()
  })

  it('renders the Room stream with system rows, the human and urgent assignments highlighted', () => {
    renderRoom()
    const rows = screen.getAllByTestId('room-message')
    expect(rows).toHaveLength(3) // the system row has no test id
    expect(rows[0].textContent).toContain('please review the login flow')
    expect(rows[0].className).not.toContain('room-msg-mention')
    expect(rows[1].className).toContain('room-msg-mention') // @human
    expect(rows[2].className).toContain('room-msg-urgent')
    expect(screen.getByText(/alice 加入/)).toBeTruthy()
  })

  it('opens an agent on click / Enter and closes / catches up from the row', () => {
    const r = renderRoom()
    fireEvent.click(screen.getByTestId('room-agent-alice'))
    expect(r.onOpenAgent).toHaveBeenCalledWith('alice')
    fireEvent.keyDown(screen.getByTestId('room-agent-bob'), { key: 'Enter' })
    expect(r.onOpenAgent).toHaveBeenCalledWith('bob')
    fireEvent.click(screen.getByTestId('agent-close-alice'))
    expect(r.onCloseAgent).toHaveBeenCalledWith('alice')
    expect(r.onOpenAgent).toHaveBeenCalledTimes(2) // the close click must not open the row
    fireEvent.click(screen.getByTestId('room-spawn'))
    expect(r.onSpawn).toHaveBeenCalledTimes(1)
    const catchUp = screen.getAllByTitle('room.catchUp')
    fireEvent.click(catchUp[0])
    expect(r.onCatchUp).toHaveBeenCalled()
  })

  it('posts the composer text to the Room on Enter and clears it', () => {
    const r = renderRoom()
    const compose = screen.getByTestId('room-compose')
    fireEvent.change(compose, { target: { value: '  @alice status?  ' } })
    fireEvent.keyDown(compose, { key: 'Enter' })
    expect(r.onPost).toHaveBeenCalledWith('@alice status?')
    expect((compose as HTMLTextAreaElement).value).toBe('')
    // Shift+Enter keeps the draft.
    fireEvent.change(compose, { target: { value: 'two lines' } })
    fireEvent.keyDown(compose, { key: 'Enter', shiftKey: true })
    expect(r.onPost).toHaveBeenCalledTimes(1)
    expect((compose as HTMLTextAreaElement).value).toBe('two lines')
  })

  it('shows the Board in the second tab and the action error text', () => {
    const onTab = vi.fn()
    const onDismissError = vi.fn()
    renderRoom({ tab: 'board', onTab, error: 'fleet: unknown action "teleport"', onDismissError })
    expect(screen.getByTestId('board-slot')).toBeTruthy()
    expect(screen.queryByTestId('room-compose')).toBeNull()
    expect(screen.getByRole('alert').textContent).toContain('fleet: unknown action "teleport"')
    fireEvent.click(screen.getByRole('tab', { name: 'room.tab.room' }))
    expect(onTab).toHaveBeenCalledWith('room')
    fireEvent.click(screen.getByText('room.dismiss'))
    expect(onDismissError).toHaveBeenCalled()
  })

  it('shows the empty state without messages', () => {
    renderRoom({ messages: [] })
    expect(screen.getByText('room.empty')).toBeTruthy()
  })

  // P2: auto-scroll only while the human reads at the bottom; scrolled up, a
  // new message waits behind a "new messages" pill until they come back.
  it('follows the stream at the bottom and shows a new-messages pill when scrolled up', () => {
    const r = renderRoom()
    const stream = r.container.querySelector('.room-stream') as HTMLDivElement
    // jsdom has no layout: give the stream a height so "near the bottom" is a
    // real question, and put the reader far from the end.
    Object.defineProperty(stream, 'scrollHeight', { value: 1000, configurable: true })
    Object.defineProperty(stream, 'clientHeight', { value: 200, configurable: true })
    stream.scrollTop = 1000
    expect(screen.queryByTestId('room-new-messages')).toBeNull()
    // Scrolled up to read: new messages do not yank the stream.
    stream.scrollTop = 100
    fireEvent.scroll(stream)
    const more = [...messages, { id: 5, at: '2026-12-27T10:00:20Z', from: 'alice', kind: 'post', text: 'a late one' }]
    r.rerender(<RoomView {...r.props} messages={more} />)
    expect(stream.scrollTop).toBe(100)
    const pill = screen.getByTestId('room-new-messages')
    expect(pill.textContent).toContain('room.newMessages')
    // Back at the bottom (by hand or by the pill): the pill goes and the stream follows again.
    fireEvent.click(pill)
    expect(stream.scrollTop).toBe(1000)
    expect(screen.queryByTestId('room-new-messages')).toBeNull()
    // At the bottom, the next message scrolls with it and shows no pill.
    r.rerender(<RoomView {...r.props} messages={[...more, { id: 6, at: '2026-12-27T10:00:30Z', from: 'bob', kind: 'post', text: 'me too' }]} />)
    expect(stream.scrollTop).toBe(1000)
    expect(screen.queryByTestId('room-new-messages')).toBeNull()
  })

  // P1-4: when the host cannot spawn, the Room's Spawn button says so (it
  // still opens the dialog, which explains) instead of promising an agent.
  it('labels the Spawn button as unavailable when the host cannot spawn', () => {
    const r = renderRoom({ canSpawn: false })
    const spawnBtn = screen.getByTestId('room-spawn')
    expect(spawnBtn.textContent).toContain('room.spawnUnavailable')
    expect(spawnBtn.getAttribute('aria-disabled')).toBe('true')
    expect(spawnBtn.getAttribute('title')).toContain('spawn.unavailable')
    fireEvent.click(spawnBtn)
    expect(r.onSpawn).toHaveBeenCalledTimes(1)
    // The default keeps today's button.
    cleanup()
    renderRoom()
    expect(screen.getByTestId('room-spawn').textContent).toContain('room.spawn')
  })
})

describe('AgentPanelHeader', () => {
  it('carries the "← Room" back button and names the agent', () => {
    const onBack = vi.fn()
    render(<AgentPanelHeader agent={agents[2]} onBack={onBack} />)
    const back = screen.getByTestId('agent-back')
    expect(back.textContent).toContain('room.back')
    fireEvent.click(back)
    expect(onBack).toHaveBeenCalledTimes(1)
    expect(screen.getByTestId('agent-panel-name').textContent).toBe('alice')
    expect(screen.getByTestId('agent-panel-status').textContent).toBe('room.status.idle')
    expect(screen.getByTestId('agent-panel-header').textContent).toContain('⚠ 1')
  })
})
