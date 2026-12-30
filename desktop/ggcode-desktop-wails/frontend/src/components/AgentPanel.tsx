// AgentPanel - the full panel of an agent the desktop process does not run
// itself (peer-agents US3 / US7): its live transcript (agent_text frames of
// its ring), its status card, a composer that addresses the agent in the
// Room, catch-up and close. The home agent's panel is the single-instance
// desktop UI (Layout) under the same header (see FleetShell).

import React, { useEffect, useRef, useState } from 'react'
import { RefreshCw, Send, X, Wrench } from 'lucide-react'
import { useTranslation } from '../i18n'
import type { FleetAgent, FleetTranscriptItem } from '../types'
import { timeLabel } from './fleetState'
import { AgentPanelHeader } from './RoomView'

interface Props {
  agent: FleetAgent
  items: FleetTranscriptItem[]
  onBack: () => void
  onSend: (text: string) => void
  onClose: () => void
  /** The first click on a working agent only armed the close (second click sends force). */
  closeArmed?: boolean
  onCatchUp: () => void
}

function TranscriptItem({ item }: { item: FleetTranscriptItem }) {
  const { t } = useTranslation()
  const time = timeLabel(item.at)
  if (item.kind === 'prompt') {
    // The Room digest the agent was woken with: the human's words, not the agent's.
    return (
      <div data-testid={`agent-prompt-${item.seq}`} style={{ padding: '3px 14px', fontSize: 12, color: 'var(--text-secondary)', whiteSpace: 'pre-wrap', borderLeft: '2px solid var(--color-primary)', margin: '2px 14px', borderRadius: 'var(--radius-sm, 6px)' }}>
        {time && <span style={{ marginRight: 8, color: 'var(--text-tertiary)' }}>{time}</span>}↳ {t('room.wokenPrompt')} · {item.text}
      </div>
    )
  }
  if (item.kind === 'reasoning') {
    return (
      <div style={{ padding: '3px 14px', fontSize: 12, color: 'var(--text-tertiary)', fontStyle: 'italic', whiteSpace: 'pre-wrap' }}>
        {time && <span style={{ marginRight: 8, fontStyle: 'normal' }}>{time}</span>}{'> '}{item.text}
      </div>
    )
  }
  if (item.kind === 'tool_call') {
    return (
      <div style={{ padding: '3px 14px', fontSize: 12, color: 'var(--color-info)', whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
        {time && <span style={{ marginRight: 8, color: 'var(--text-tertiary)' }}>{time}</span>}
        <Wrench size={11} style={{ marginRight: 4, verticalAlign: -1 }} />{item.tool}
        <span style={{ color: 'var(--text-secondary)' }}>{item.text ? ` ${item.text.slice(0, 300)}` : ''}</span>
      </div>
    )
  }
  if (item.kind === 'tool_result') {
    return (
      <div data-testid={`agent-tool-result-${item.seq}`} style={{ padding: '2px 14px 2px 28px', fontSize: 12, color: item.is_error ? 'var(--color-error)' : 'var(--text-secondary)', whiteSpace: 'pre-wrap', wordBreak: 'break-word', borderLeft: '2px solid var(--color-border)', margin: '0 14px' }}>
        ↳ {item.tool ? `${item.tool}: ` : ''}{item.text}
      </div>
    )
  }
  return (
    <div data-testid={`agent-text-${item.seq}`} className="markdown-body" style={{ padding: '4px 14px', fontSize: 'var(--font-size-base, 13px)', color: 'var(--text-primary)', whiteSpace: 'pre-wrap', wordBreak: 'break-word', lineHeight: 1.5 }}>
      {time && <span style={{ fontSize: 10, color: 'var(--text-tertiary)', marginRight: 8 }}>{time}</span>}
      {item.text}
    </div>
  )
}

export function AgentPanel({ agent, items, onBack, onSend, onClose, onCatchUp, closeArmed }: Props) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState('')
  const scrollRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const el = scrollRef.current
    if (el) el.scrollTop = el.scrollHeight
  }, [items.length, agent.name])

  const submit = () => {
    const text = draft.trim()
    if (!text) return
    onSend(text)
    setDraft('')
  }

  const submitWithShiftGuard = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault()
      submit()
    }
  }

  const unavailable = agent.status === 'unavailable'
  // A dead agent cannot be addressed: the composer stays disabled with the
  // reason as its placeholder (the row above already says why it is down).
  const composePlaceholder = unavailable ? (agent.reason || t('room.unavailable')) : t('room.agentPlaceholder', { 0: agent.name })
  const canSend = !unavailable && !!draft.trim()

  return (
    <div data-testid="agent-panel" style={{ display: 'flex', flexDirection: 'column', width: '100%', height: '100%' }}>
      <AgentPanelHeader agent={agent} onBack={onBack} />
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, padding: '4px 12px', fontSize: 11, color: 'var(--text-tertiary)', borderBottom: '1px solid var(--color-border)' }}>
        <span title={agent.workspace || ''}>{agent.workspace}</span>
        {agent.session_id && <span>· {t('room.session')}: {agent.session_id.slice(0, 8)}</span>}
        {agent.charter && <span title={agent.charter} style={{ flex: 1, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>· {agent.charter}</span>}
        <span style={{ flex: agent.charter ? 0 : 1 }} />
        <button onClick={onCatchUp} title={t('room.catchUp')} style={{ display: 'inline-flex', alignItems: 'center', gap: 4, fontSize: 11, padding: '2px 8px', borderRadius: 'var(--radius-sm, 6px)', border: '1px solid var(--color-border)', background: 'transparent', color: 'var(--text-secondary)', cursor: 'pointer' }}>
          <RefreshCw size={11} /> {t('room.catchUp')}
        </button>
        {agent.canClose && (
          <button data-testid="agent-panel-close" data-armed={closeArmed ? 'true' : undefined} onClick={onClose} title={closeArmed ? t('room.closeConfirm') : t('room.close')} style={{ display: 'inline-flex', alignItems: 'center', gap: 4, fontSize: 11, padding: '2px 8px', borderRadius: 'var(--radius-sm, 6px)', border: '1px solid var(--color-border)', background: 'transparent', color: 'var(--color-error)', cursor: 'pointer' }}>
            <X size={11} /> {closeArmed ? t('room.closeConfirm') : t('room.close')}
          </button>
        )}
      </div>
      {unavailable && agent.reason && (
        <div role="status" style={{ padding: '6px 12px', fontSize: 12, color: 'var(--color-warning)', borderBottom: '1px solid var(--color-border)' }}>
          {t('room.unavailable')}: {agent.reason}
        </div>
      )}
      {agent.approvals > 0 && (
        <div role="status" style={{ padding: '6px 12px', fontSize: 12, color: 'var(--color-warning)', borderBottom: '1px solid var(--color-border)' }}>
          ⚠ {t('room.approvalsWaiting', { 0: agent.approvals })}
        </div>
      )}
      <div ref={scrollRef} data-testid="agent-transcript" style={{ flex: 1, overflowY: 'auto', padding: '8px 0' }}>
        {items.length === 0 && (
          <div style={{ padding: 30, textAlign: 'center', color: 'var(--text-tertiary)', fontSize: 12 }}>{t('room.transcriptEmpty')}</div>
        )}
        {items.map(item => <TranscriptItem key={item.seq} item={item} />)}
      </div>
      <div data-testid="agent-compose-hint" style={{ padding: '4px 12px 0', fontSize: 11, color: 'var(--text-tertiary)', borderTop: '1px solid var(--color-border)' }}>
        {t('room.composePublic', { 0: agent.name })}
      </div>
      <div style={{ display: 'flex', gap: 8, padding: '4px 12px 8px' }}>
        <textarea
          data-testid="agent-compose"
          value={draft}
          onChange={e => setDraft(e.target.value)}
          onKeyDown={submitWithShiftGuard}
          rows={2}
          disabled={unavailable}
          placeholder={composePlaceholder}
          style={{
            flex: 1, resize: 'none', padding: '6px 10px', borderRadius: 'var(--radius-md, 8px)', fontSize: 'var(--font-size-base, 13px)',
            border: '1px solid var(--color-border)', background: 'var(--color-bg)', color: 'var(--text-primary)', fontFamily: 'inherit',
            opacity: unavailable ? 0.6 : 1, cursor: unavailable ? 'not-allowed' : 'text',
          }}
        />
        <button data-testid="agent-send" onClick={submit} disabled={!canSend} style={{
          padding: '0 12px', borderRadius: 'var(--radius-md, 8px)', border: 'none', cursor: canSend ? 'pointer' : 'default',
          background: 'var(--color-primary)', color: '#fff', opacity: canSend ? 1 : 0.5, display: 'inline-flex', alignItems: 'center', gap: 5, fontSize: 12,
        }}><Send size={12} /> {t('room.send')}</button>
      </div>
    </div>
  )
}
