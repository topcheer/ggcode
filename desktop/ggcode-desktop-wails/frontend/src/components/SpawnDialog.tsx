// SpawnDialog - the desktop's spawn dialog (peer-agents US7): role + charter,
// the workspace picker (a path, relative to the host workspace, or a native
// directory picker) and the session picker with keyword search (US10: the
// picker narrows the persisted sessions to the chosen workspace; a picked
// session decides the workspace when none is given). The spawn's error text -
// an unknown action, a builder that cannot run the agent yet - shows inline.

import React, { useCallback, useEffect, useId, useRef, useState } from 'react'
import { AlertTriangle, FolderOpen, Search, X, Loader2 } from 'lucide-react'
import { useTranslation } from '../i18n'
import * as App from '../../wailsjs/go/main/App'
import type { FleetAgent, FleetSessionHit, FleetSpawnRequest } from '../types'
import { errorText, workspaceLabel } from './fleetState'

interface Props {
  open: boolean
  /** The workspaces the roster already runs in (quick picks). */
  agents: FleetAgent[]
  /** The host workspace (relative paths resolve against it). */
  hostWorkspace: string
  onClose: () => void
  /** Returns the agent or null; the dialog shows the error text itself. */
  onSpawn: (req: FleetSpawnRequest) => Promise<FleetAgent | null>
  /** Whether the host can build a newcomer's runtime (FleetCapabilities.canSpawn);
   * false: a notice says why and Submit stays disabled instead of failing after the form. */
  canSpawn?: boolean
  /** The last spawn error (the controller's spawnError, never the Room's error bar). */
  error?: string | null
  onDismissError?: () => void
}

const inputStyle: React.CSSProperties = {
  width: '100%', fontSize: 12, padding: '5px 8px', borderRadius: 'var(--radius-sm, 6px)',
  border: '1px solid var(--color-border)', background: 'var(--color-bg)', color: 'var(--text-primary)', boxSizing: 'border-box', fontFamily: 'inherit',
}

const btn: React.CSSProperties = {
  display: 'inline-flex', alignItems: 'center', gap: 5, fontSize: 12, padding: '4px 10px', borderRadius: 'var(--radius-sm, 6px)',
  border: '1px solid var(--color-border)', background: 'transparent', color: 'var(--text-secondary)', cursor: 'pointer', whiteSpace: 'nowrap',
}

const NEW_SESSION = '__new__'

export function SpawnDialog({ open, agents, hostWorkspace, onClose, onSpawn, canSpawn = true, error, onDismissError }: Props) {
  const { t } = useTranslation()
  const [name, setName] = useState('')
  const [role, setRole] = useState('dev')
  const [charter, setCharter] = useState('')
  const [workspace, setWorkspace] = useState('')
  const [model, setModel] = useState('')
  const [models, setModels] = useState<string[]>([])
  const [query, setQuery] = useState('')
  const [hits, setHits] = useState<FleetSessionHit[] | null>(null)
  const [searching, setSearching] = useState(false)
  const [session, setSession] = useState<string>(NEW_SESSION)
  const [localError, setLocalError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const searchSeq = useRef(0)
  const titleId = useId()

  // Reset when (re)opened.
  useEffect(() => {
    if (open) {
      setName(''); setRole('dev'); setCharter(''); setWorkspace(''); setModel(''); setQuery(''); setHits(null); setSession(NEW_SESSION); setLocalError(null)
      App.GetAvailableModels().then((m: string[]) => { if (Array.isArray(m)) setModels(m) }).catch(() => {})
    }
  }, [open])

  // Keyword search, debounced; a later answer never overrides a newer query.
  useEffect(() => {
    if (!open) return
    const q = query.trim()
    if (!q) { setHits(null); setSearching(false); return }
    setSearching(true)
    const seq = ++searchSeq.current
    const handle = window.setTimeout(() => {
      App.SessionSearch(q, workspace.trim(), 20).then((h: FleetSessionHit[]) => {
        if (seq !== searchSeq.current) return
        setHits(Array.isArray(h) ? h : [])
        setSearching(false)
      }).catch(() => {
        if (seq !== searchSeq.current) return
        setHits([])
        setSearching(false)
      })
    }, 200)
    return () => window.clearTimeout(handle)
  }, [query, workspace, open])

  const browse = useCallback(async () => {
    try {
      const dir = await App.SelectDirectory()
      if (typeof dir === 'string' && dir) setWorkspace(dir)
    } catch { /* cancelled */ }
  }, [])

  if (!open) return null

  const shownError = localError ?? error ?? null
  const unavailable = canSpawn === false

  const submit = async () => {
    setLocalError(null)
    onDismissError?.()
    if (unavailable) {
      setLocalError(t('spawn.unavailable'))
      return
    }
    if (!charter.trim() && !name.trim()) {
      setLocalError(t('spawn.error.charter'))
      return
    }
    const picked = session !== NEW_SESSION ? session : ''
    const effectiveWorkspace = workspace.trim() || (picked ? (hits?.find(h => h.id === picked)?.workspace ?? '') : '')
    if (!effectiveWorkspace) {
      setLocalError(t('spawn.error.workspace'))
      return
    }
    setBusy(true)
    try {
      const agent = await onSpawn({
        name: name.trim(), role: role.trim() || 'dev', charter: charter.trim(), workspace: effectiveWorkspace,
        model: model.trim(), session_id: picked,
      })
      if (agent) onClose()
    } catch (e) {
      setLocalError(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  const quickWorkspaces = Array.from(new Set(agents.map(a => a.workspace).filter((w): w is string => !!w)))

  return (
    <div data-testid="spawn-dialog" role="dialog" aria-modal="true" aria-labelledby={titleId}
      style={{ position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.45)', display: 'flex', alignItems: 'center', justifyContent: 'center', zIndex: 'var(--z-popover, 1000)' }}
      onClick={e => { if (e.target === e.currentTarget) onClose() }}
    >
      <div style={{ width: 560, maxWidth: '92vw', maxHeight: '88vh', overflowY: 'auto', background: 'var(--color-surface)', borderRadius: 'var(--radius-lg, 12px)', border: '1px solid var(--color-border)', boxShadow: 'var(--shadow-lg)', padding: 16, display: 'flex', flexDirection: 'column', gap: 12 }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <span id={titleId} style={{ fontWeight: 700, color: 'var(--text-primary)', fontSize: 14, flex: 1 }}>{t('spawn.title')}</span>
          <button onClick={onClose} aria-label={t('spawn.cancel')} style={{ ...btn, border: 'none' }}><X size={14} /></button>
        </div>

        {unavailable && (
          <div role="status" data-testid="spawn-unavailable" style={{ fontSize: 12, color: 'var(--color-warning)', display: 'flex', gap: 6, alignItems: 'flex-start', padding: '6px 10px', borderRadius: 'var(--radius-sm, 6px)', border: '1px solid var(--color-warning)' }}>
            <AlertTriangle size={13} style={{ flexShrink: 0, marginTop: 1 }} />
            <span>{t('spawn.unavailable')}</span>
          </div>
        )}

        <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 10 }}>
          <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 11, color: 'var(--text-secondary)' }}>
            {t('spawn.role')}
            <input data-testid="spawn-role" value={role} onChange={e => setRole(e.target.value)} placeholder="dev" style={inputStyle} />
          </label>
          <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 11, color: 'var(--text-secondary)' }}>
            {t('spawn.name')}
            <input data-testid="spawn-name" value={name} onChange={e => setName(e.target.value)} placeholder={t('spawn.namePlaceholder')} style={inputStyle} />
          </label>
        </div>
        <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 11, color: 'var(--text-secondary)' }}>
          {t('spawn.charter')}
          <textarea data-testid="spawn-charter" value={charter} onChange={e => setCharter(e.target.value)} rows={3} placeholder={t('spawn.charterPlaceholder')} style={{ ...inputStyle, resize: 'vertical' }} />
        </label>

        <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 11, color: 'var(--text-secondary)' }}>
          {t('spawn.workspace')}
          <div style={{ display: 'flex', gap: 6 }}>
            <input data-testid="spawn-workspace" value={workspace} onChange={e => setWorkspace(e.target.value)} placeholder={t('spawn.workspacePlaceholder', { 0: workspaceLabel(hostWorkspace) })} style={inputStyle} />
            <button onClick={browse} title={t('spawn.browse')} style={btn}><FolderOpen size={13} /></button>
          </div>
          {quickWorkspaces.length > 0 && (
            <div style={{ display: 'flex', gap: 4, flexWrap: 'wrap', marginTop: 2 }}>
              {quickWorkspaces.slice(0, 6).map(w => (
                <button key={w} data-testid="spawn-workspace-quick" onClick={() => setWorkspace(w)} title={w}
                  style={{ ...btn, fontSize: 10, borderColor: workspace === w ? 'var(--color-primary)' : 'var(--color-border)', color: workspace === w ? 'var(--color-primary)' : 'var(--text-secondary)' }}>
                  {workspaceLabel(w)}
                </button>
              ))}
            </div>
          )}
          <span style={{ fontSize: 10, color: 'var(--text-tertiary)' }}>{t('spawn.workspaceHint')}</span>
        </label>

        <div style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 11, color: 'var(--text-secondary)' }}>
          {t('spawn.session')}
          <div style={{ display: 'flex', alignItems: 'center', gap: 6, border: '1px solid var(--color-border)', borderRadius: 'var(--radius-sm, 6px)', padding: '0 8px', background: 'var(--color-bg)' }}>
            <Search size={13} style={{ color: 'var(--text-tertiary)', flexShrink: 0 }} />
            <input data-testid="spawn-session-search" value={query} onChange={e => setQuery(e.target.value)} placeholder={t('spawn.sessionSearch')} style={{ ...inputStyle, border: 'none', background: 'transparent' }} />
            {searching && <Loader2 size={13} style={{ color: 'var(--text-tertiary)', animation: 'spin 1s linear infinite' }} />}
          </div>
          <div data-testid="spawn-session-list" style={{ border: '1px solid var(--color-border)', borderRadius: 'var(--radius-sm, 6px)', maxHeight: 150, overflowY: 'auto', background: 'var(--color-bg)' }}>
            <label style={{ display: 'flex', alignItems: 'center', gap: 8, padding: '5px 8px', fontSize: 12, color: 'var(--text-primary)', cursor: 'pointer', borderBottom: '1px solid var(--color-border)' }}>
              <input type="radio" name="spawn-session" checked={session === NEW_SESSION} onChange={() => setSession(NEW_SESSION)} />
              {t('spawn.sessionNew')}
            </label>
            {hits?.map(h => (
              <label key={h.id} data-testid="spawn-session-hit" title={h.workspace} style={{ display: 'flex', alignItems: 'flex-start', gap: 8, padding: '5px 8px', fontSize: 12, color: 'var(--text-primary)', cursor: 'pointer', borderBottom: '1px solid var(--color-border)' }}>
                <input type="radio" name="spawn-session" checked={session === h.id} onChange={() => setSession(h.id)} style={{ marginTop: 2 }} />
                <span style={{ display: 'flex', flexDirection: 'column', gap: 2, minWidth: 0, flex: 1 }}>
                  <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{h.title || h.id}</span>
                  <span style={{ fontSize: 10, color: 'var(--text-tertiary)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{workspaceLabel(h.workspace)}{h.timestamp ? ` · ${h.timestamp.slice(0, 16).replace('T', ' ')}` : ''}</span>
                  {h.snippet && <span style={{ fontSize: 10, color: 'var(--text-secondary)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{h.snippet}</span>}
                </span>
              </label>
            ))}
            {hits && hits.length === 0 && (
              <div data-testid="spawn-session-none" style={{ padding: '6px 8px', fontSize: 11, color: 'var(--text-tertiary)' }}>{t('spawn.sessionNone')}</div>
            )}
            {hits === null && <div style={{ padding: '6px 8px', fontSize: 11, color: 'var(--text-tertiary)' }}>{t('spawn.sessionHint')}</div>}
          </div>
        </div>

        <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 11, color: 'var(--text-secondary)' }}>
          {t('spawn.model')}
          <select data-testid="spawn-model" value={model} onChange={e => setModel(e.target.value)} style={inputStyle}>
            <option value="">{t('spawn.modelDefault')}</option>
            {models.map(m => <option key={m} value={m}>{m}</option>)}
          </select>
        </label>

        {shownError && (
          <div role="alert" data-testid="spawn-error" style={{ fontSize: 12, color: 'var(--color-error)', display: 'flex', gap: 6, alignItems: 'flex-start' }}>
            <span style={{ flex: 1 }}>{shownError}</span>
            <button onClick={() => { setLocalError(null); onDismissError?.() }} style={{ ...btn, fontSize: 10 }}>{t('room.dismiss')}</button>
          </div>
        )}

        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8, marginTop: 4 }}>
          <button onClick={onClose} style={btn}>{t('spawn.cancel')}</button>
          <button data-testid="spawn-submit" onClick={submit} disabled={busy || unavailable} aria-disabled={busy || unavailable} title={unavailable ? t('spawn.unavailable') : undefined} style={{ ...btn, background: 'var(--color-primary)', color: '#fff', borderColor: 'var(--color-primary)', opacity: busy || unavailable ? 0.6 : 1, cursor: unavailable ? 'not-allowed' : 'pointer' }}>
            {busy ? t('spawn.spawning') : t('spawn.submit')}
          </button>
        </div>
      </div>
    </div>
  )
}
