// BoardView - the Board tab of the desktop Room (peer-agents US4 / US7):
// plans grouped by task with owner / state / progress / blocked-by, the
// evidence on delivered rows, and the human actions: accept, reopen with a
// note, reassign, drop plan, delegate acceptance (board_action).

import React, { useState } from 'react'
import { Check, RotateCcw, ArrowLeftRight, Trash2, ShieldCheck, Shield, Columns3 } from 'lucide-react'
import { useTranslation, type TranslationKey } from '../i18n'
import type { FleetAgent, FleetBoardAction, FleetPlan, FleetTask } from '../types'
import { nonRoomAgents, timeLabel } from './fleetState'

interface Props {
  plans: FleetPlan[]
  agents: FleetAgent[]
  onAction: (act: FleetBoardAction) => Promise<void> | void
}

interface Pending {
  plan: string
  task: string
  mode: 'reopen' | 'reassign'
}

const stateColor: Record<string, string> = {
  unassigned: 'var(--text-tertiary)',
  assigned: 'var(--color-info)',
  active: 'var(--color-primary)',
  delivered: 'var(--color-success)',
  accepted: 'var(--color-success)',
  declined: 'var(--color-error)',
}

const btn: React.CSSProperties = {
  display: 'inline-flex', alignItems: 'center', gap: 4, fontSize: 11, padding: '2px 8px', borderRadius: 'var(--radius-sm, 6px)',
  border: '1px solid var(--color-border)', background: 'transparent', color: 'var(--text-secondary)', cursor: 'pointer', whiteSpace: 'nowrap',
}

const TASK_STATE_KEYS: Record<string, TranslationKey> = {
  unassigned: 'board.state.unassigned', assigned: 'board.state.assigned', active: 'board.state.active',
  delivered: 'board.state.delivered', accepted: 'board.state.accepted', declined: 'board.state.declined',
}
const PLAN_STATE_KEYS: Record<string, TranslationKey> = {
  active: 'board.planState.active', done: 'board.planState.done', dropped: 'board.planState.dropped',
}

function acceptedCount(p: FleetPlan): number {
  return p.tasks.filter(t => t.state === 'accepted').length
}

function age(updatedAt: string): string {
  if (!updatedAt) return ''
  const ms = Date.now() - new Date(updatedAt).getTime()
  if (!Number.isFinite(ms) || ms < 0) return ''
  const min = Math.floor(ms / 60000)
  if (min < 1) return 'now'
  if (min < 60) return `${min}m`
  const h = Math.floor(min / 60)
  if (h < 24) return `${h}h`
  return `${Math.floor(h / 24)}d`
}

function TaskRow({ task, plan, agents, pending, onPending, onAction }: {
  task: FleetTask
  plan: FleetPlan
  agents: FleetAgent[]
  pending: Pending | null
  onPending: (p: Pending | null) => void
  onAction: (act: FleetBoardAction) => Promise<void> | void
}) {
  const { t } = useTranslation()
  const [note, setNote] = useState('')
  const [owner, setOwner] = useState('')
  const blocked = (task.blockedBy?.length ?? 0) > 0
  const isPending = pending?.plan === plan.id && pending?.task === task.id
  const candidates = nonRoomAgents(agents).filter(a => a.name !== task.owner && a.status !== 'unavailable')
  return (
    <div data-testid={`board-task-${task.id}`} style={{ display: 'flex', flexDirection: 'column', gap: 4, padding: '6px 10px', borderTop: '1px solid var(--color-border)', opacity: blocked ? 0.75 : 1 }}>
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0, flexWrap: 'wrap' }}>
        <span data-testid={`board-task-state-${task.id}`} style={{ fontSize: 10, fontWeight: 700, textTransform: 'uppercase', letterSpacing: 0.5, color: stateColor[task.state] ?? 'var(--text-secondary)' }}>
          {t(TASK_STATE_KEYS[task.state] ?? 'board.state.unassigned')}
        </span>
        <span style={{ flex: 1, minWidth: 160, color: 'var(--text-primary)', textDecoration: task.state === 'accepted' ? 'line-through' : 'none' }}>{task.title}</span>
        {task.owner && <span title={t('board.owner')} style={{ fontSize: 11, color: 'var(--color-info)' }}>@{task.owner}</span>}
        {task.progress && <span style={{ fontSize: 11, color: 'var(--text-secondary)' }}>{task.progress}</span>}
        {blocked && (
          <span data-testid={`board-task-blocked-${task.id}`} title={(task.blockedBy ?? []).join(', ')} style={{ fontSize: 11, color: 'var(--color-warning)' }}>
            ⛔ {t('board.blockedBy', { 0: (task.blockedBy ?? []).join(', ') })}
          </span>
        )}
        {task.updated_at && <span style={{ fontSize: 10, color: 'var(--text-tertiary)' }}>{age(task.updated_at)}</span>}
        <span style={{ display: 'inline-flex', gap: 4 }}>
          {task.state === 'delivered' && (
            <>
              <button data-testid={`board-accept-${task.id}`} style={{ ...btn, color: 'var(--color-success)' }} onClick={() => onAction({ action: 'accept', plan: plan.id, task: task.id })}><Check size={12} /> {t('board.accept')}</button>
              <button data-testid={`board-reopen-${task.id}`} style={btn} onClick={() => { setNote(''); onPending({ plan: plan.id, task: task.id, mode: 'reopen' }) }}><RotateCcw size={12} /> {t('board.reopen')}</button>
            </>
          )}
          {task.state === 'unassigned' && (
            <button style={btn} onClick={() => { setOwner(''); onPending({ plan: plan.id, task: task.id, mode: 'reassign' }) }}><ArrowLeftRight size={12} /> {t('board.assign')}</button>
          )}
          {task.state === 'assigned' && !blocked && (
            <button style={btn} onClick={() => { setOwner(''); onPending({ plan: plan.id, task: task.id, mode: 'reassign' }) }}><ArrowLeftRight size={12} /> {t('board.reassign')}</button>
          )}
        </span>
      </div>
      {task.state === 'delivered' && (task.summary || task.evidence) && (
        <div data-testid={`board-evidence-${task.id}`} style={{ fontSize: 12, color: 'var(--text-secondary)', display: 'flex', gap: 10, flexWrap: 'wrap', paddingLeft: 2 }}>
          {task.summary && <span>{task.summary}</span>}
          {task.evidence && <span style={{ color: 'var(--color-success)' }} title={task.evidence}>✓ {task.evidence}</span>}
        </div>
      )}
      {task.note && task.state !== 'delivered' && (
        <div style={{ fontSize: 11, color: 'var(--color-warning)', paddingLeft: 2 }}>{t('board.note')}: {task.note}</div>
      )}
      {task.decline_reason && (
        <div style={{ fontSize: 11, color: 'var(--color-error)', paddingLeft: 2 }}>{t('board.declined')}: {task.decline_reason}</div>
      )}
      {task.reassigned_from && (
        <div style={{ fontSize: 11, color: 'var(--text-tertiary)', paddingLeft: 2 }}>{t('board.reassignedFrom', { 0: task.reassigned_from })}</div>
      )}
      {isPending && pending.mode === 'reopen' && (
        <div style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
          <input
            autoFocus
            data-testid="board-reopen-note"
            value={note}
            onChange={e => setNote(e.target.value)}
            onKeyDown={e => { if (e.key === 'Enter') { void onAction({ action: 'reopen', plan: plan.id, task: task.id, note }); onPending(null) } if (e.key === 'Escape') onPending(null) }}
            placeholder={t('board.notePlaceholder')}
            style={{ flex: 1, fontSize: 12, padding: '3px 8px', borderRadius: 'var(--radius-sm, 6px)', border: '1px solid var(--color-border)', background: 'var(--color-bg)', color: 'var(--text-primary)' }}
          />
          <button data-testid="board-confirm" style={{ ...btn, color: 'var(--color-success)' }} onClick={() => { void onAction({ action: 'reopen', plan: plan.id, task: task.id, note }); onPending(null) }}>{t('board.confirm')}</button>
          <button style={btn} onClick={() => onPending(null)}>{t('board.cancel')}</button>
        </div>
      )}
      {isPending && pending.mode === 'reassign' && (
        <div style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
          <select
            autoFocus
            data-testid="board-owner"
            value={owner}
            onChange={e => setOwner(e.target.value)}
            style={{ fontSize: 12, padding: '3px 8px', borderRadius: 'var(--radius-sm, 6px)', border: '1px solid var(--color-border)', background: 'var(--color-bg)', color: 'var(--text-primary)' }}
          >
            <option value="">{t('board.ownerPlaceholder')}</option>
            {candidates.map(a => <option key={a.name} value={a.name}>{a.name} · {a.role}</option>)}
          </select>
          <button
            data-testid="board-confirm"
            disabled={!owner}
            style={{ ...btn, color: 'var(--color-success)', opacity: owner ? 1 : 0.5 }}
            onClick={() => { if (owner) { void onAction({ action: 'reassign', plan: plan.id, task: task.id, owner }); onPending(null) } }}
          >
            {t('board.confirm')}
          </button>
          <button style={btn} onClick={() => onPending(null)}>{t('board.cancel')}</button>
        </div>
      )}
    </div>
  )
}

function PlanCard({ plan, agents, pending, onPending, onAction }: {
  plan: FleetPlan
  agents: FleetAgent[]
  pending: Pending | null
  onPending: (p: Pending | null) => void
  onAction: (act: FleetBoardAction) => Promise<void> | void
}) {
  const { t } = useTranslation()
  const done = acceptedCount(plan)
  const total = plan.tasks.length
  const pct = total ? Math.round((done / total) * 100) : 0
  const delegated = plan.acceptance === 'coordinator'
  return (
    <section data-testid={`board-plan-${plan.id}`} style={{ border: '1px solid var(--color-border)', borderRadius: 'var(--radius-md, 8px)', background: 'var(--color-surface)', overflow: 'hidden' }}>
      <header style={{ display: 'flex', alignItems: 'center', gap: 10, padding: '8px 10px', background: 'var(--color-nav)' }}>
        <div style={{ display: 'flex', flexDirection: 'column', minWidth: 0, flex: 1 }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <span style={{ fontWeight: 700, color: 'var(--text-primary)' }}>{plan.subject}</span>
            <span style={{ fontSize: 10, fontWeight: 700, textTransform: 'uppercase', letterSpacing: 0.5, color: plan.state === 'done' ? 'var(--color-success)' : plan.state === 'dropped' ? 'var(--text-tertiary)' : 'var(--color-primary)' }}>
              {t(PLAN_STATE_KEYS[plan.state] ?? 'board.planState.active')}
            </span>
          </div>
          <div style={{ fontSize: 11, color: 'var(--text-tertiary)', display: 'flex', gap: 10, flexWrap: 'wrap' }}>
            <span>{t('board.coordinator', { 0: plan.coordinator || '—' })}</span>
            <span data-testid={`board-acceptance-${plan.id}`} style={{ color: delegated ? 'var(--color-info)' : undefined }}>
              {delegated ? t('board.acceptance.coordinator') : t('board.acceptance.human')}
            </span>
            {plan.goal && <span title={plan.goal}>· {plan.goal}</span>}
          </div>
        </div>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <div style={{ width: 90, height: 5, borderRadius: 3, background: 'var(--color-border)', overflow: 'hidden' }}>
            <div style={{ width: `${pct}%`, height: '100%', background: 'var(--color-success)' }} />
          </div>
          <span data-testid={`board-progress-${plan.id}`} style={{ fontSize: 11, color: 'var(--text-secondary)' }}>{t('board.progress', { 0: done, 1: total })}</span>
        </div>
        <span style={{ display: 'inline-flex', gap: 4 }}>
          {plan.state === 'active' && (
            <button
              data-testid={`board-delegate-${plan.id}`}
              style={btn}
              title={delegated ? t('board.takeBack') : t('board.delegate')}
              onClick={() => onAction({ action: 'delegate', plan: plan.id, mode: delegated ? 'human' : 'coordinator' })}
            >
              {delegated ? <Shield size={12} /> : <ShieldCheck size={12} />} {delegated ? t('board.takeBack') : t('board.delegate')}
            </button>
          )}
          {plan.state !== 'done' && plan.state !== 'dropped' && (
            <button data-testid={`board-drop-${plan.id}`} style={{ ...btn, color: 'var(--color-error)' }} onClick={() => onAction({ action: 'drop_plan', plan: plan.id })}><Trash2 size={12} /> {t('board.drop')}</button>
          )}
        </span>
      </header>
      <div>
        {plan.tasks.map(task => (
          <TaskRow key={task.id} task={task} plan={plan} agents={agents} pending={pending} onPending={onPending} onAction={onAction} />
        ))}
        {plan.tasks.length === 0 && <div style={{ padding: 10, fontSize: 12, color: 'var(--text-tertiary)' }}>{t('board.noTasks')}</div>}
      </div>
      {plan.updated_at && <footer style={{ padding: '4px 10px', fontSize: 10, color: 'var(--text-tertiary)', borderTop: '1px solid var(--color-border)' }}>{t('board.updated', { 0: timeLabel(plan.updated_at) })}</footer>}
    </section>
  )
}

export function BoardView({ plans, agents, onAction }: Props) {
  const { t } = useTranslation()
  const [pending, setPending] = useState<Pending | null>(null)
  const active = plans.filter(p => p.state === 'active')
  const finished = plans.filter(p => p.state !== 'active')
  return (
    <div data-testid="board-view" style={{ padding: 12, display: 'flex', flexDirection: 'column', gap: 10, maxWidth: 1100, margin: '0 auto', width: '100%' }}>
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 12, color: 'var(--text-tertiary)' }}>
        <Columns3 size={14} />
        <span>{t('board.title')} · {plans.length}</span>
        <span>· {t('board.activeCount', { 0: active.length })}</span>
      </div>
      {plans.length === 0 && (
        <div style={{ padding: 30, textAlign: 'center', color: 'var(--text-tertiary)', fontSize: 12, border: '1px dashed var(--color-border)', borderRadius: 'var(--radius-md, 8px)' }}>
          {t('board.empty')}
        </div>
      )}
      {active.map(p => <PlanCard key={p.id} plan={p} agents={agents} pending={pending} onPending={setPending} onAction={onAction} />)}
      {finished.length > 0 && (
        <>
          <div style={{ fontSize: 11, color: 'var(--text-tertiary)', marginTop: 6, textTransform: 'uppercase', letterSpacing: 0.5 }}>{t('board.finished')}</div>
          {finished.map(p => <PlanCard key={p.id} plan={p} agents={agents} pending={pending} onPending={setPending} onAction={onAction} />)}
        </>
      )}
    </div>
  )
}
