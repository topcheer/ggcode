// RoomView - the desktop Room (peer-agents US7 / US2b): the landing view with
// the Room stream and the agents list (status, model, workspace; `room · host`
// first), the Room / Board tabs, the spawn and catch-up actions. Clicking an
// agent opens its full panel; its close button retires it. Pure presentational:
// the state and the actions come from useFleet.

import React, { useEffect, useRef, useState } from 'react'
import { ArrowLeft, MessageSquarePlus, KanbanSquare, RefreshCw, X, Home, AlertTriangle, Inbox, Pencil, Power } from 'lucide-react'
import { useTranslation, type TranslationKey } from '../i18n'
import type { FleetAgent, FleetRoomMessage } from '../types'
import { mentionsHuman, nonRoomAgents, statusColor, timeLabel, workspaceLabel } from './fleetState'
import { TopDragBar } from './TopDragBar'

export type RoomTab = 'room' | 'board'

interface Props {
  agents: FleetAgent[]
  messages: FleetRoomMessage[]
  tab: RoomTab
  onTab: (tab: RoomTab) => void
  onOpenAgent: (name: string) => void
  onCloseAgent: (name: string) => void
  /** The agent whose close is armed (first click on a working agent); its row says so. */
  closeArmed?: string
  onSpawn: () => void
  /** Whether the host can spawn (FleetCapabilities.canSpawn): false labels the button and the dialog explains. */
  canSpawn?: boolean
  onCatchUp: (agent?: string) => void
  onPost: (text: string) => void
  /** A slash command typed in the composer (/room, /model...): the host runs it instead of posting it to the Room. */
  onCommand?: (text: string) => void
  onOpenHome: () => void
  /** The Room's name and mode (room_meta); the title shows the name. */
  room?: { name: string; on: boolean }
  /** Turns Room mode on (/room) or off (/room close - a two-step click here, the Room is deleted). */
  onRoomMode?: (on: boolean) => void
  /** Names the Room (/room setname). */
  onRenameRoom?: (name: string) => void
  board: React.ReactNode
  workspace?: string
  error?: string | null
  onDismissError?: () => void
}

const HUMAN = 'human'
const SYSTEM = 'system'

const STATUS_KEYS: Record<string, TranslationKey> = {
  idle: 'room.status.idle', working: 'room.status.working', failed: 'room.status.failed',
  unavailable: 'room.status.unavailable', closed: 'room.status.closed',
}

/** The i18n key of an agent's status word (unknown words read as idle). */
export function statusKey(status: string | undefined): TranslationKey {
  return STATUS_KEYS[status || 'idle'] ?? 'room.status.idle'
}

function speakerColor(name: string): string {
  const palette = ['#60a5fa', '#34d399', '#f472b6', '#fbbf24', '#a78bfa', '#22d3ee', '#fb7185', '#84cc16']
  let h = 0
  for (const ch of name) h = (h * 31 + ch.charCodeAt(0)) >>> 0
  return palette[h % palette.length]
}

/** One agent row of the list: status dot + word, the current tool while working, model, workspace, badges. */
export function AgentRow({ agent, onOpen, onClose, onCatchUp, closeArmed }: {
  agent: FleetAgent
  onOpen: (name: string) => void
  onClose: (name: string) => void
  onCatchUp: (name: string) => void
  closeArmed?: boolean
}) {
  const { t } = useTranslation()
  const working = agent.status === 'working'
  return (
    <div
      className="room-agent-row"
      data-testid={`room-agent-${agent.name}`}
      role="button"
      tabIndex={0}
      onClick={() => onOpen(agent.name)}
      onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onOpen(agent.name) } }}
      style={{
        display: 'flex', flexDirection: 'column', gap: 4, padding: '8px 10px', borderRadius: 'var(--radius-md, 8px)',
        border: '1px solid var(--color-border)', background: 'var(--color-surface)', cursor: 'pointer',
      }}
    >
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
        <span data-testid={`agent-status-${agent.name}`} style={{ width: 8, height: 8, borderRadius: 4, background: statusColor(agent.status), flexShrink: 0 }} />
        <span style={{ fontWeight: 600, color: 'var(--text-primary)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }} title={agent.name}>
          {agent.name}
        </span>
        <span style={{ color: 'var(--text-tertiary)', fontSize: 'var(--font-size-small, 12px)' }}>· {agent.role || 'dev'}</span>
        {agent.isRoom && <span style={{ color: 'var(--text-tertiary)', fontSize: 11 }}>(host)</span>}
        {agent.home && !agent.isRoom && <span style={{ color: 'var(--text-tertiary)', fontSize: 11 }}>(home)</span>}
        <span style={{ flex: 1 }} />
        {agent.approvals > 0 && (
          <span title={t('room.approvals', { 0: agent.approvals })} style={{ background: 'var(--color-warning)', color: '#111', borderRadius: 10, padding: '0 6px', fontSize: 11, fontWeight: 700 }}>
            ⚠ {agent.approvals}
          </span>
        )}
        {agent.unread > 0 && (
          <span data-testid={`agent-unread-${agent.name}`} title={t('room.unread', { 0: agent.unread })} style={{ background: 'var(--color-primary)', color: '#fff', borderRadius: 10, padding: '0 6px', fontSize: 11, fontWeight: 700 }}>
            {agent.unread}
          </span>
        )}
      </div>
      <div style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 'var(--font-size-small, 12px)', color: 'var(--text-secondary)', minWidth: 0 }}>
        <span data-testid={`agent-status-word-${agent.name}`} style={{ color: statusColor(agent.status) }}>{t(statusKey(agent.status))}</span>
        {working && agent.inflight && (
          <span title={t('room.currentTool')} style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
            · ⚙ {agent.inflight}
          </span>
        )}
        {agent.reason && <span title={agent.reason} style={{ color: 'var(--color-warning)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>· {agent.reason}</span>}
      </div>
      <div style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 11, color: 'var(--text-tertiary)', minWidth: 0 }}>
        {agent.model && <span title={agent.model}>{agent.model}</span>}
        {agent.workspace && (
          <span title={agent.workspace} data-testid={`agent-workspace-${agent.name}`} style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
            {agent.workspace && !agent.model ? '' : '· '}{workspaceLabel(agent.workspace)}
          </span>
        )}
      </div>
      <div style={{ display: 'flex', gap: 6, marginTop: 2 }} onClick={e => e.stopPropagation()}>
        <button className="room-agent-open" onClick={() => onOpen(agent.name)} style={miniBtn}>{t('room.open')}</button>
        <button onClick={() => onCatchUp(agent.name)} title={t('room.catchUp')} style={miniBtn}><RefreshCw size={12} /></button>
        {agent.canClose && (
          <button data-testid={`agent-close-${agent.name}`} data-armed={closeArmed ? 'true' : undefined} onClick={() => onClose(agent.name)} title={closeArmed ? t('room.closeConfirm') : t('room.close')} style={{ ...miniBtn, color: 'var(--color-error)' }}>{closeArmed ? t('room.closeConfirm') : <X size={12} />}</button>
        )}
      </div>
    </div>
  )
}

const miniBtn: React.CSSProperties = {
  display: 'inline-flex', alignItems: 'center', gap: 4, fontSize: 11, padding: '2px 7px', borderRadius: 'var(--radius-sm, 6px)',
  border: '1px solid var(--color-border)', background: 'transparent', color: 'var(--text-secondary)', cursor: 'pointer',
}

function RoomMessage({ msg }: { msg: FleetRoomMessage }) {
  const system = msg.kind === 'notice' || msg.kind === 'join' || msg.kind === 'leave' || msg.from === SYSTEM
  const mine = msg.from === HUMAN
  const highlighted = !system && mentionsHuman(msg.text)
  const time = timeLabel(msg.at)
  if (system) {
    return (
      <div className="room-msg room-msg-system" style={{ padding: '2px 12px', fontSize: 11, color: 'var(--text-tertiary)', fontStyle: 'italic' }}>
        {time && <span style={{ marginRight: 6, fontStyle: 'normal' }}>{time}</span>}
        {msg.from === SYSTEM ? '' : `${msg.from} `}
        {msg.kind === 'join' ? '↳ ' : msg.kind === 'leave' ? '← ' : ''}{msg.text}
      </div>
    )
  }
  return (
    <div
      className={`room-msg${highlighted ? ' room-msg-mention' : ''}${msg.urgent ? ' room-msg-urgent' : ''}`}
      data-testid="room-message"
      style={{
        display: 'flex', gap: 8, padding: '6px 12px',
        background: highlighted || msg.urgent ? 'rgba(245, 158, 11, 0.10)' : mine ? 'rgba(96, 165, 250, 0.06)' : 'transparent',
        borderLeft: msg.urgent ? '2px solid var(--color-warning)' : 'transparent',
      }}
    >
      <div style={{ width: 92, flexShrink: 0, textAlign: 'right' }}>
        <div style={{ fontWeight: 600, color: mine ? 'var(--color-info)' : speakerColor(msg.from), overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }} title={msg.from}>
          {msg.from}
        </div>
        {time && <div style={{ fontSize: 10, color: 'var(--text-tertiary)' }}>{time}</div>}
      </div>
      <div className="markdown-body" style={{ flex: 1, minWidth: 0, whiteSpace: 'pre-wrap', wordBreak: 'break-word', color: 'var(--text-primary)', fontSize: 'var(--font-size-base, 13px)', lineHeight: 1.5 }}>
        {msg.kind === 'assignment' && <span style={{ color: 'var(--color-warning)', marginRight: 6 }}>↳ assigned</span>}
        {msg.kind === 'declination' && <span style={{ color: 'var(--color-error)', marginRight: 6 }}>↳ declined</span>}
        {msg.text}
      </div>
    </div>
  )
}

/** The Room: stream + agents list, with the Board as the second tab. */
export function RoomView(props: Props) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState('')
  const streamRef = useRef<HTMLDivElement>(null)
  // Auto-scroll follows the stream only while the human reads at its bottom;
  // scrolled up, new messages wait behind a "new messages" pill instead of
  // yanking the stream away from what is being read.
  const stickRef = useRef(true)
  const [newBelow, setNewBelow] = useState(false)
  const workers = nonRoomAgents(props.agents)
  const working = props.agents.filter(a => a.status === 'working').length
  const approvals = props.agents.reduce((n, a) => n + (a.approvals || 0), 0)
  const unread = props.agents.reduce((n, a) => n + (a.unread || 0), 0)
  const canSpawn = props.canSpawn !== false
  const room = props.room ?? { name: '', on: false }
  // Renaming: the name box replaces the button until saved or escaped.
  const [renaming, setRenaming] = useState(false)
  const [nameDraft, setNameDraft] = useState('')
  // Turning Room mode off deletes the Room: the first click arms, the second
  // within 5 s sends (like a working agent's close).
  const [roomArmed, setRoomArmed] = useState(false)
  useEffect(() => {
    if (!roomArmed) return
    const id = setTimeout(() => setRoomArmed(false), 5000)
    return () => clearTimeout(id)
  }, [roomArmed])
  const toggleRoomMode = () => {
    if (!room.on) {
      props.onRoomMode?.(true)
      return
    }
    if (roomArmed) {
      setRoomArmed(false)
      props.onRoomMode?.(false)
      return
    }
    setRoomArmed(true)
  }

  useEffect(() => {
    const el = streamRef.current
    if (!el) return
    if (stickRef.current) {
      el.scrollTop = el.scrollHeight
      return
    }
    if (props.messages.length > 0) setNewBelow(true)
  }, [props.messages.length])

  // Back on the Room tab (the stream remounted): land at the bottom again.
  useEffect(() => {
    if (props.tab !== 'room') return
    stickRef.current = true
    setNewBelow(false)
    const el = streamRef.current
    if (el) el.scrollTop = el.scrollHeight
  }, [props.tab])

  const onStreamScroll = (e: React.UIEvent<HTMLDivElement>) => {
    const el = e.currentTarget
    stickRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80
    if (stickRef.current) setNewBelow(false)
  }

  const jumpToBottom = () => {
    const el = streamRef.current
    if (el) el.scrollTop = el.scrollHeight
    stickRef.current = true
    setNewBelow(false)
  }

  const submit = () => {
    const text = draft.trim()
    if (!text) return
    setDraft('')
    // A slash is a command for the host (as in the terminal), never a
    // prompt for the Room host LLM.
    if (text.startsWith('/') && props.onCommand) {
      props.onCommand(text)
      return
    }
    props.onPost(text)
  }

  const tabBtn = (id: RoomTab): React.CSSProperties => ({
    display: 'inline-flex', alignItems: 'center', gap: 6, padding: '4px 10px', borderRadius: 'var(--radius-sm, 6px)', fontSize: 12, cursor: 'pointer',
    border: '1px solid', borderColor: props.tab === id ? 'var(--color-primary)' : 'transparent',
    background: props.tab === id ? 'var(--color-primary)' : 'transparent', color: props.tab === id ? '#fff' : 'var(--text-secondary)',
  })

  return (
    <div data-testid="room-view" style={{ display: 'flex', flexDirection: 'column', width: '100%', height: '100%' }}>
      <TopDragBar subtitle={props.workspace?.split('/').filter(Boolean).slice(-2).join(' / ') || undefined} />
      <div style={{ display: 'flex', alignItems: 'center', gap: 10, padding: '6px 12px', borderBottom: '1px solid var(--color-border)' }}>
        <span data-testid="room-title" title={room.name ? t('room.namedTitle') : t('room.renameTitle')} style={{ fontWeight: 700, color: 'var(--text-primary)', marginRight: 4 }}>{t('room.title')}{room.name ? ` · ${room.name}` : ''}</span>
        <div role="tablist" style={{ display: 'flex', gap: 4 }}>
          <button role="tab" aria-selected={props.tab === 'room'} style={tabBtn('room')} onClick={() => props.onTab('room')}>{t('room.tab.room')}</button>
          <button role="tab" aria-selected={props.tab === 'board'} style={tabBtn('board')} onClick={() => props.onTab('board')}><KanbanSquare size={13} /> {t('room.tab.board')}</button>
        </div>
        <span style={{ flex: 1 }} />
        <span data-testid="room-summary" style={{ fontSize: 11, color: 'var(--text-tertiary)', display: 'inline-flex', gap: 10 }}>
          <span>◆ {working} {t('room.working')}</span>
          <span>① {unread} {t('room.unreadShort')}</span>
          <span style={{ color: approvals ? 'var(--color-warning)' : undefined }}>⚠ {approvals} {t('room.approvalsShort')}</span>
        </span>
        {props.onRenameRoom && (renaming ? (
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
            <input
              autoFocus
              data-testid="room-name-input"
              value={nameDraft}
              maxLength={64}
              placeholder={t('room.namePlaceholder')}
              onChange={e => setNameDraft(e.target.value)}
              onKeyDown={e => {
                if (e.key === 'Enter') {
                  if (nameDraft.trim()) props.onRenameRoom?.(nameDraft.trim())
                  setRenaming(false)
                }
                if (e.key === 'Escape') setRenaming(false)
              }}
              style={{ fontSize: 12, padding: '2px 8px', width: 150, borderRadius: 'var(--radius-sm, 6px)', border: '1px solid var(--color-border)', background: 'var(--color-bg)', color: 'var(--text-primary)', fontFamily: 'inherit' }}
            />
            <button data-testid="room-name-save" onClick={() => { if (nameDraft.trim()) props.onRenameRoom?.(nameDraft.trim()); setRenaming(false) }} style={{ ...miniBtn, fontSize: 12 }}>{t('room.save')}</button>
          </span>
        ) : (
          <button data-testid="room-rename" onClick={() => { setNameDraft(room.name); setRenaming(true) }} title={t('room.renameTitle')} style={{ ...miniBtn, fontSize: 12 }}><Pencil size={13} /> {t('room.rename')}</button>
        ))}
        {props.onRoomMode && (
          <button
            data-testid="room-mode"
            onClick={toggleRoomMode}
            title={room.on ? (roomArmed ? t('room.modeOffArmed') : t('room.modeOffTitle')) : t('room.modeOnTitle')}
            style={{ ...miniBtn, fontSize: 12, ...(room.on ? { border: `1px solid ${roomArmed ? 'var(--color-error)' : 'var(--color-warning)'}`, color: roomArmed ? 'var(--color-error)' : 'var(--color-warning)' } : {}) }}
          >
            <Power size={13} /> {room.on ? (roomArmed ? t('room.modeOffArmed') : t('room.modeOff')) : t('room.modeOn')}
          </button>
        )}
        <button onClick={props.onOpenHome} title={t('room.home')} style={{ ...miniBtn, fontSize: 12 }}><Home size={13} /> {t('room.home')}</button>
        <button onClick={() => props.onCatchUp()} title={t('room.catchUp')} style={{ ...miniBtn, fontSize: 12 }}><RefreshCw size={13} /> {t('room.catchUp')}</button>
        <button data-testid="room-spawn" onClick={props.onSpawn} title={canSpawn ? t('room.spawn') : t('spawn.unavailable')} aria-disabled={!canSpawn} style={{ ...miniBtn, fontSize: 12, background: canSpawn ? 'var(--color-primary)' : 'transparent', color: canSpawn ? '#fff' : 'var(--text-tertiary)', borderColor: canSpawn ? 'var(--color-primary)' : 'var(--color-border)' }}><MessageSquarePlus size={13} /> {canSpawn ? t('room.spawn') : t('room.spawnUnavailable')}</button>
      </div>

      {props.error && (
        <div role="alert" data-testid="fleet-error" style={{ display: 'flex', alignItems: 'center', gap: 8, padding: '6px 12px', background: 'rgba(239, 68, 68, 0.12)', color: 'var(--color-error)', fontSize: 12 }}>
          <AlertTriangle size={13} />
          <span style={{ flex: 1 }}>{props.error}</span>
          {props.onDismissError && <button onClick={props.onDismissError} style={{ ...miniBtn, color: 'inherit' }}>{t('room.dismiss')}</button>}
        </div>
      )}

      {props.tab === 'board' ? (
        <div style={{ flex: 1, minHeight: 0, overflow: 'auto' }}>{props.board}</div>
      ) : (
        <div style={{ display: 'flex', flex: 1, minHeight: 0 }}>
          <div style={{ display: 'flex', flexDirection: 'column', flex: 1, minWidth: 0 }}>
            <div ref={streamRef} className="room-stream" onScroll={onStreamScroll} style={{ flex: 1, overflowY: 'auto', padding: '8px 0' }}>
              {props.messages.length === 0 && (
                <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', gap: 6, color: 'var(--text-tertiary)', padding: 40, fontSize: 12 }}>
                  <Inbox size={20} />
                  {t('room.empty')}
                </div>
              )}
              {props.messages.map(m => <RoomMessage key={m.id} msg={m} />)}
            </div>
            {newBelow && (
              <div style={{ display: 'flex', justifyContent: 'center', marginTop: -30, marginBottom: 4, position: 'relative', zIndex: 1, pointerEvents: 'none' }}>
                <button data-testid="room-new-messages" onClick={jumpToBottom} style={{ ...miniBtn, pointerEvents: 'auto', background: 'var(--color-primary)', color: '#fff', borderColor: 'var(--color-primary)', borderRadius: 12, fontSize: 11, fontWeight: 600, boxShadow: 'var(--shadow-md)' }}>↓ {t('room.newMessages')}</button>
              </div>
            )}
            <div style={{ display: 'flex', gap: 8, padding: '8px 12px', borderTop: '1px solid var(--color-border)' }}>
              <textarea
                data-testid="room-compose"
                value={draft}
                onChange={e => setDraft(e.target.value)}
                onKeyDown={e => {
                  if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
                    e.preventDefault()
                    submit()
                  }
                }}
                rows={2}
                placeholder={t('room.placeholder')}
                style={{
                  flex: 1, resize: 'none', padding: '6px 10px', borderRadius: 'var(--radius-md, 8px)', fontSize: 'var(--font-size-base, 13px)',
                  border: '1px solid var(--color-border)', background: 'var(--color-bg)', color: 'var(--text-primary)', fontFamily: 'inherit',
                }}
              />
              <button data-testid="room-send" onClick={submit} disabled={!draft.trim()} style={{
                padding: '0 14px', borderRadius: 'var(--radius-md, 8px)', border: 'none', cursor: draft.trim() ? 'pointer' : 'default',
                background: 'var(--color-primary)', color: '#fff', opacity: draft.trim() ? 1 : 0.5, fontSize: 12, fontWeight: 600,
              }}>{t('room.send')}</button>
            </div>
          </div>

          <aside
            data-testid="room-agents"
            style={{ width: 300, flexShrink: 0, borderLeft: '1px solid var(--color-border)', display: 'flex', flexDirection: 'column', background: 'var(--color-nav)' }}
          >
            <div style={{ padding: '8px 10px 4px', fontSize: 11, fontWeight: 700, letterSpacing: 0.5, color: 'var(--text-tertiary)', textTransform: 'uppercase' }}>
              {t('room.agents')} · {workers.length}
            </div>
            <div style={{ flex: 1, overflowY: 'auto', padding: '4px 8px 8px', display: 'flex', flexDirection: 'column', gap: 6 }}>
              {props.agents.map(a => (
                <AgentRow key={a.name} agent={a} onOpen={props.onOpenAgent} onClose={props.onCloseAgent} onCatchUp={props.onCatchUp} closeArmed={props.closeArmed === a.name} />
              ))}
            </div>
          </aside>
        </div>
      )}
    </div>
  )
}

/** The header of an agent panel: the "← Room" back button (US3) and the agent's identity. */
export function AgentPanelHeader({ agent, onBack }: { agent: FleetAgent; onBack: () => void }) {
  const { t } = useTranslation()
  return (
    <div data-testid="agent-panel-header" style={{ display: 'flex', alignItems: 'center', gap: 10, padding: '4px 12px', borderBottom: '1px solid var(--color-border)', background: 'var(--color-nav)' }}>
      <button
        data-testid="agent-back"
        onClick={onBack}
        title={`${t('room.back')} (Alt+R)`}
        style={{ display: 'inline-flex', alignItems: 'center', gap: 6, padding: '3px 10px', borderRadius: 'var(--radius-sm, 6px)', border: '1px solid var(--color-border)', background: 'transparent', color: 'var(--text-primary)', cursor: 'pointer', fontSize: 12 }}
      >
        <ArrowLeft size={13} /> {t('room.back')}
      </button>
      <span style={{ width: 8, height: 8, borderRadius: 4, background: statusColor(agent.status) }} />
      <span data-testid="agent-panel-name" style={{ fontWeight: 700, color: 'var(--text-primary)' }}>{agent.name}</span>
      <span style={{ color: 'var(--text-tertiary)', fontSize: 12 }}>· {agent.role || 'dev'}</span>
      <span data-testid="agent-panel-status" style={{ color: statusColor(agent.status), fontSize: 12 }}>{t(statusKey(agent.status))}</span>
      {agent.inflight && <span style={{ color: 'var(--text-secondary)', fontSize: 12 }}>· ⚙ {agent.inflight}</span>}
      {agent.approvals > 0 && <span style={{ background: 'var(--color-warning)', color: '#111', borderRadius: 10, padding: '0 6px', fontSize: 11, fontWeight: 700 }}>⚠ {agent.approvals}</span>}
      <span style={{ flex: 1 }} />
      {agent.model && <span style={{ color: 'var(--text-tertiary)', fontSize: 11 }}>{agent.model}</span>}
      {agent.workspace && <span title={agent.workspace} style={{ color: 'var(--text-tertiary)', fontSize: 11, maxWidth: 320, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{workspaceLabel(agent.workspace)}</span>}
    </div>
  )
}
