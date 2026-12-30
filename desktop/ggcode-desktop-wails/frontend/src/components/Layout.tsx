import React, { useState, useEffect, useCallback, useMemo, useRef } from 'react'
import { Plus, Search, Share2, PanelRight, SunMoon, Settings, MessageSquare, PanelLeft, FolderOpen, Radio, Server, Bug, Terminal, ZoomIn, ZoomOut, FileDown, ChevronLeft, ChevronRight, MonitorPlay } from 'lucide-react'
import { ViewMode, StatusBarData } from '../types'
import { I18nProvider, useTranslation, detectSystemLocale, type Locale } from '../i18n'
import { useTheme } from '../hooks/useTheme'
import { useZoom } from '../hooks/useZoom'
import { NavRail } from './NavRail'
import { Sidebar } from './Sidebar'
import { ChatView } from './ChatView'
import { SettingsPage } from './SettingsPage'
import DebugConsole from './DebugConsole'
import { IMManagement } from './IMManagement'
import { FileBrowser } from './FileBrowser'
import { MCPServers } from './MCPServers'
import { LanChatView } from './LanChatView'
import { CronManagement } from './CronManagement'
import { ContextPanel } from './ContextPanel'
import { PreviewPanel } from './PreviewPanel'
import { CommandPalette, type CommandAction } from './CommandPalette'
import { KeyboardShortcuts } from './KeyboardShortcuts'
import RealShareDialog from './ShareDialog'
import { AboutDialog, UpdateNotification } from './Dialogs'
import { StatusBar } from './StatusBar'
import { Onboarding } from './Onboarding'
import { TopDragBar } from './TopDragBar'
import { ApprovalDialog, ApprovalRequest } from './ApprovalDialog'
import { AskUserDialog, AskUserRequest } from './AskUserDialog'
import { PairingCodeDialog, PairingRequest } from './PairingCodeDialog'
import { LanChatApprovalDialog } from './LanChatApprovalDialog'
import { ToastContainer, ToastMessage, ToastType } from './Toast'
import { EventsOn } from '../../wailsjs/runtime/runtime'
import * as App from '../../wailsjs/go/main/App'

function LayoutInner({ onOpenRoom, hideDragBar }: { onOpenRoom?: () => void; hideDragBar?: boolean }) {
  const { toggle: toggleTheme } = useTheme()

  const { zoom, zoomIn, zoomOut, resetZoom } = useZoom()

  useEffect(() => {
    App.SetFontZoom(zoom).catch((err) => {
      console.error('failed to persist font zoom:', err)
    })
  }, [zoom])

  useEffect(() => {
    const updateFocus = () => {
      const focused = !document.hidden && document.hasFocus()
      App.SetWindowFocused(focused).catch(() => {})
    }
    updateFocus()
    document.addEventListener('visibilitychange', updateFocus)
    window.addEventListener('blur', updateFocus)
    window.addEventListener('focus', updateFocus)
    return () => {
      document.removeEventListener('visibilitychange', updateFocus)
      window.removeEventListener('blur', updateFocus)
      window.removeEventListener('focus', updateFocus)
    }
  }, [])

  const [view, setView] = useState<ViewMode>('chat')
  const [sidebarOpen, setSidebarOpen] = useState(false)
  const [sidebarWidth, setSidebarWidth] = useState(() => {
    const saved = localStorage.getItem('sidebar-width')
    return saved ? parseInt(saved, 10) : 280
  })
  const sidebarDragRef = useRef(false)

  useEffect(() => {
    const onMouseMove = (e: MouseEvent) => {
      if (!sidebarDragRef.current) return
      const navRailWidth = 48
      const newWidth = Math.max(200, Math.min(500, e.clientX - navRailWidth))
      setSidebarWidth(newWidth)
    }
    const onMouseUp = () => {
      if (sidebarDragRef.current) {
        sidebarDragRef.current = false
        document.body.style.cursor = ''
        document.body.style.userSelect = ''
        localStorage.setItem('sidebar-width', String(sidebarWidth))
      }
    }
    window.addEventListener('mousemove', onMouseMove)
    window.addEventListener('mouseup', onMouseUp)
    return () => {
      window.removeEventListener('mousemove', onMouseMove)
      window.removeEventListener('mouseup', onMouseUp)
    }
  }, [sidebarWidth])
  const [contextPanelOpen, setContextPanelOpen] = useState(false)
  // Preview panel (docs/design/desktop-preview-panel.md): opened by the
  // command palette or by itself (dev server detected / agent browsing).
  const [previewSignal, setPreviewSignal] = useState(0)
  // ⌘⇧F ("Search Sessions"): bump to focus the sidebar's search input.
  const [searchFocusSignal, setSearchFocusSignal] = useState(0)
  // The current view for the keyboard handler's stable callbacks.
  const viewRef = useRef(view)
  useEffect(() => { viewRef.current = view }, [view])
  const [cmdPaletteOpen, setCmdPaletteOpen] = useState(false)
  const [shareDialogOpen, setShareDialogOpen] = useState(false)
  const [aboutDialogOpen, setAboutDialogOpen] = useState(false)
  const [kbShortcutsOpen, setKbShortcutsOpen] = useState(false)
  const [updateNotifOpen, setUpdateNotifOpen] = useState(false)
  const [approvalRequest, setApprovalRequest] = useState<ApprovalRequest | null>(null)
  const [lanChatUnread, setLanChatUnread] = useState(0)
  const [askUserRequest, setAskUserRequest] = useState<AskUserRequest | null>(null)
  const [pairingRequest, setPairingRequest] = useState<PairingRequest | null>(null)
  const [activeSessionId, setActiveSessionId] = useState<string | undefined>()
  const activeSessionIdRef = useRef<string | undefined>(undefined)
  activeSessionIdRef.current = activeSessionId
  const [needsOnboard, setNeedsOnboard] = useState(false)
  const [currentWorkspace, setCurrentWorkspace] = useState('')
  const [toasts, setToasts] = useState<ToastMessage[]>([])

  const showToast = useCallback((type: ToastType, message: string) => {
    const id = Date.now() + Math.random()
    setToasts(prev => [...prev, { id, type, message }].slice(-5))
  }, [])

  const dismissToast = useCallback((id: number) => {
    setToasts(prev => prev.filter(t => t.id !== id))
  }, [])

  useEffect(() => {
    setToasts([])
  }, [view])

  const [statusBarData, setStatusBarData] = useState<StatusBarData>({
    vendor: '...',
    model: '...',
    mode: 'auto',
    contextUsed: 0,
    contextTotal: 0,
    usagePercent: 0,
    compactRemainingPercent: 0,
    inputTokens: 0,
    outputTokens: 0,
    cacheRead: 0,
    cacheWrite: 0,
    cacheHit: 0,
    pricingType: '',
    planLabel: '',
    status: 'Ready',
  })

  const { setLocale } = useTranslation()

  useEffect(() => {
    let cancelled = false
    async function load() {
      try {
        const cfg = await App.GetConfig()
        if (cancelled) return
        setNeedsOnboard(cfg.needsSetup || false)
        if (cfg.language) {
          const langCode = cfg.language.toLowerCase().split('-')[0] as Locale
          const supportedLocales: Locale[] = ['en', 'zh', 'ja', 'ko', 'es', 'fr', 'de', 'ru', 'pt', 'vi']
          if (supportedLocales.includes(langCode)) {
            setLocale(langCode)
          }
        }
        if (cfg.needsSetup) return
        const [dir, info] = await Promise.all([App.GetWorkDir(), App.GetModelInfo()])
        if (cancelled) return
        setCurrentWorkspace(dir || cfg.workDir || '')
        {
          setStatusBarData(prev => ({
            ...prev,
            vendor: (info as any)?.vendor || cfg.vendor || prev.vendor,
            model: (info as any)?.model || cfg.model || prev.model,
            mode: (info as any)?.mode || prev.mode,
            contextUsed: (info as any)?.contextUsed ?? prev.contextUsed,
            contextTotal: (info as any)?.contextTotal ?? prev.contextTotal,
            usagePercent: (info as any)?.usagePercent ?? prev.usagePercent,
            compactRemainingPercent: (info as any)?.compactRemainingPercent ?? prev.compactRemainingPercent,
            inputTokens: (info as any)?.inputTokens ?? prev.inputTokens,
            outputTokens: (info as any)?.outputTokens ?? prev.outputTokens,
            cacheRead: (info as any)?.cacheRead ?? prev.cacheRead,
            cacheWrite: (info as any)?.cacheWrite ?? prev.cacheWrite,
            cacheHit: (info as any)?.cacheHit ?? prev.cacheHit,
            pricingType: (info as any)?.pricingType ?? prev.pricingType,
            planLabel: (info as any)?.planLabel ?? prev.planLabel,
          }))
        }
      } catch {
      }
    }
    load()
    return () => { cancelled = true }
  }, [setLocale])

  useEffect(() => {
    let cancelled = false
    let attempts = 0
    const check = () => {
      if (cancelled || attempts > 10) return
      attempts++
      App.GetCurrentSessionID().then((id: any) => {
        if (cancelled) return
        const sid = typeof id === 'string' ? id : (id as any)?.toString?.() || ''
        if (sid) {
          setActiveSessionId(sid)
        } else {
          setTimeout(check, 100)
        }
      }).catch(() => setTimeout(check, 100))
    }
    check()
    return () => { cancelled = true }
  }, [])

  useEffect(() => {
    const refreshConfig = () => {
      Promise.all([App.GetConfig(), App.GetWorkDir()]).then(([cfg, dir]) => {
        setCurrentWorkspace((dir as string) || cfg.workDir || '')
        setStatusBarData(prev => ({
          ...prev,
          vendor: cfg.vendor || prev.vendor,
          model: cfg.model || prev.model,
          mode: cfg.defaultMode || prev.mode,
        }))
      }).catch(() => {})
    }
    const off = EventsOn('config:updated', refreshConfig)
    return () => { if (typeof off === 'function') off() }
  }, [])

  useEffect(() => {
    const off = EventsOn('workspace:changed', (event: any) => {
      const dir = event?.workDir || ''
      setCurrentWorkspace(dir)
      setActiveSessionId(undefined)
      setContextPanelOpen(false)
      setShareDialogOpen(false)
      Promise.all([App.GetConfig(), App.GetModelInfo()]).then(([cfg, info]) => {
        setNeedsOnboard(cfg.needsSetup || false)
        setStatusBarData(prev => ({
          ...prev,
          vendor: (info as any)?.vendor || cfg.vendor || prev.vendor,
          model: (info as any)?.model || cfg.model || prev.model,
        }))
      }).catch(() => {})
    })
    return () => { if (typeof off === 'function') off() }
  }, [])

  useEffect(() => {
    let cancelled = false
    const refresh = async () => {
      try {
        const [info, working] = await Promise.all([App.GetModelInfo(), App.IsWorking()])
        if (cancelled || !info) return
        setStatusBarData(prev => ({
          ...prev,
          vendor: (info as any).vendor ?? prev.vendor,
          model: (info as any).model ?? prev.model,
          mode: (info as any).mode ?? prev.mode,
          contextUsed: (info as any).contextUsed ?? prev.contextUsed,
          contextTotal: (info as any).contextTotal ?? prev.contextTotal,
          usagePercent: (info as any).usagePercent ?? prev.usagePercent,
          compactRemainingPercent: (info as any).compactRemainingPercent ?? prev.compactRemainingPercent,
          inputTokens: (info as any).inputTokens ?? prev.inputTokens,
          outputTokens: (info as any).outputTokens ?? prev.outputTokens,
          cacheRead: (info as any).cacheRead ?? prev.cacheRead,
          cacheWrite: (info as any).cacheWrite ?? prev.cacheWrite,
          cacheHit: (info as any).cacheHit ?? prev.cacheHit,
          pricingType: (info as any).pricingType ?? prev.pricingType,
          planLabel: (info as any).planLabel ?? prev.planLabel,
          status: working ? 'Working' : 'Ready',
        }))
      } catch {}
    }
    void refresh()
    const id = window.setInterval(() => { void refresh() }, 2000)
    return () => { cancelled = true; window.clearInterval(id) }
  }, [])

  useEffect(() => {
    const wsName = currentWorkspace ? currentWorkspace.split('/').pop() || 'GGCode' : 'GGCode'
    const model = statusBarData.model && statusBarData.model !== '...' ? statusBarData.model : ''
    const isWorking = statusBarData.status === 'Working'
    let title = wsName
    if (model) title += ` — ${model}`
    if (isWorking) title = `\u25CF ${title}`
    document.title = title
  }, [currentWorkspace, statusBarData.model, statusBarData.status])

  useEffect(() => {
    const offApprovalRequest = EventsOn('approval:request', (data: any) => {
      setApprovalRequest(data as ApprovalRequest)
    })
    const offAskUserRequest = EventsOn('ask_user:request', (data: any) => {
      setAskUserRequest(data as AskUserRequest)
    })
    const offPairing = EventsOn('im:pairing', (data: any) => {
      setPairingRequest(data as PairingRequest)
    })
    const offPairingDone = EventsOn('im:pairing_done', () => {
      setPairingRequest(null)
    })
    const offApprovalCancel = EventsOn('approval:cancel', () => {
      setApprovalRequest(null)
    })
    const offAskUserCancel = EventsOn('ask_user:cancel', () => {
      setAskUserRequest(null)
    })
    const offTunnelSessionChanged = EventsOn('tunnel:session_changed', (data: any) => {
      showToast('info', data?.message || 'Mobile sharing stopped. Scan again to reconnect.')
    })
    const offSessionChanged = EventsOn('session:changed', (data: any) => {
      const sid = data?.sessionId
      if (sid === '') {
        if (activeSessionIdRef.current) {
          setActiveSessionId('')
          activeSessionIdRef.current = ''
        }
        return
      }
      if (sid && sid !== activeSessionIdRef.current) {
        setActiveSessionId(sid)
        activeSessionIdRef.current = sid
      }
    })
    return () => {
      for (const off of [offApprovalRequest, offAskUserRequest, offPairing, offPairingDone, offApprovalCancel, offAskUserCancel, offTunnelSessionChanged, offSessionChanged]) {
        if (typeof off === 'function') off()
      }
    }
  }, [])

  // Shortcuts advertised as "toggle" must do something visible from every
  // view: the sidebar and the context panel only render in chat, so opening
  // them from another view also switches to chat (hint audit 2026-12-28).
  const toggleSidebar = useCallback(() => {
    if (viewRef.current !== 'chat') { setView('chat'); setSidebarOpen(true); return }
    setSidebarOpen(prev => !prev)
  }, [])
  const toggleContextPanel = useCallback(() => {
    if (viewRef.current !== 'chat') { setView('chat'); setContextPanelOpen(true); return }
    setContextPanelOpen(prev => !prev)
  }, [])
  const openSessionSearch = useCallback(() => {
    setView('chat')
    setSidebarOpen(true)
    setSearchFocusSignal(n => n + 1)
  }, [])

  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      // e.key carries the layout's character: Caps Lock reports "K"/"B", and
      // ⌘⇧[ is "{" on a US keyboard, so compare lowered keys / e.code.
      const key = e.key.toLowerCase()
      const mod = e.metaKey || e.ctrlKey
      if (mod && !e.shiftKey && key === 'k') {
        e.preventDefault()
        setCmdPaletteOpen(prev => !prev)
      }
      if (mod && !e.shiftKey && key === '.') {
        e.preventDefault()
        toggleContextPanel()
      }
      if (mod && !e.shiftKey && key === 'b') {
        e.preventDefault()
        toggleSidebar()
      }
      if (mod && !e.shiftKey && (e.code === 'Comma' || key === ',')) {
        e.preventDefault()
        setView('settings')
      }
      if (mod && e.shiftKey && key === 'p') {
        e.preventDefault()
        setPreviewSignal(n => n + 1)
      }
      if (mod && !e.shiftKey && key === 'n') {
        e.preventDefault()
        App.NewSession().then((id: any) => { if (typeof id === 'string') setActiveSessionId(id) }).catch(() => {})
      }
      if ((e.metaKey || e.ctrlKey) && e.shiftKey && e.key.toLowerCase() === 's') {
        e.preventDefault()
        setShareDialogOpen(true)
      }
      if ((e.metaKey || e.ctrlKey) && e.shiftKey && e.key.toLowerCase() === 't') {
        e.preventDefault()
        // D23: go through useTheme so React state, the .dark class and the
        // persisted mode stay in sync (the old direct DOM toggle left the hook
        // stale, which made ⌘K "Toggle theme" a no-op and dropped 'auto').
        toggleTheme()
      }
      if (mod && e.shiftKey && key === 'f') {
        e.preventDefault()
        openSessionSearch()
      }
      const bracket = e.code === 'BracketLeft' || e.key === '[' || e.key === '{' ? 'left'
        : e.code === 'BracketRight' || e.key === ']' || e.key === '}' ? 'right' : ''
      if (mod && e.shiftKey && bracket) {
        e.preventDefault()
        switchSession(bracket === 'left' ? -1 : 1)
      }
      if (e.key === 'Escape') {
        setCmdPaletteOpen(false)
        setShareDialogOpen(false)
        setAboutDialogOpen(false)
        setKbShortcutsOpen(false)
        setUpdateNotifOpen(false)
        setPairingRequest(null)
        setContextPanelOpen(false)
      }
      if ((e.metaKey || e.ctrlKey) && !e.shiftKey && !e.altKey) {
        const num = parseInt(e.key)
        if (num >= 1 && num <= 8) {
          e.preventDefault()
          const views: ViewMode[] = ['chat', 'files', 'im', 'mcp', 'settings', 'debug', 'lanchat', 'cron']
          const target = views[num - 1]
          if (target) setView(target)
        }
      }
      if (e.key === '?' && !e.metaKey && !e.ctrlKey) {
        const target = e.target as HTMLElement
        if (target && target.tagName !== 'INPUT' && target.tagName !== 'TEXTAREA' && !target.isContentEditable) {
          e.preventDefault()
          setKbShortcutsOpen(prev => !prev)
        }
      }
    }
    window.addEventListener('keydown', handler)
    return () => window.removeEventListener('keydown', handler)
  }, [toggleContextPanel, toggleSidebar, openSessionSearch])

  const backToChat = () => setView('chat')

  const switchSession = useCallback((direction: number) => {
    App.ListSessions().then(async (sessions: any[]) => {
      if (!sessions || sessions.length === 0) return
      const ids = sessions.map(s => s.ID || s.id).filter(Boolean)
      const current = activeSessionIdRef.current
      const idx = current ? ids.indexOf(current) : -1
      let nextIdx: number
      if (idx === -1) {
        nextIdx = direction > 0 ? 0 : ids.length - 1
      } else {
        nextIdx = (idx + direction + ids.length) % ids.length
      }
      const nextId = ids[nextIdx]
      if (nextId && nextId !== current) {
        try {
          await App.LoadSession(nextId)
          setActiveSessionId(nextId)
          setView('chat')
        } catch {}
      }
    }).catch(() => {})
  }, [])

  const handleWorkspaceSelected = useCallback((dir: string) => {
    setCurrentWorkspace(dir)
    setActiveSessionId(undefined)
    setContextPanelOpen(false)
    setShareDialogOpen(false)
  }, [])

  const cmdPaletteActions = useMemo<CommandAction[]>(() => [
    { nameKey: 'cmd.newSession', shortcut: '⌘N', categoryKey: 'cmd.cat.session', icon: Plus, action: () => { App.NewSession().then((id: any) => { if (typeof id === 'string') setActiveSessionId(id) }).catch(() => {}) } },
    { nameKey: 'cmd.searchSessions', shortcut: '⌘⇧F', categoryKey: 'cmd.cat.session', icon: Search, action: openSessionSearch },
    { nameKey: 'cmd.prevSession', shortcut: '⌘⇧[', categoryKey: 'cmd.cat.session', icon: ChevronLeft, action: () => switchSession(-1) },
    { nameKey: 'cmd.nextSession', shortcut: '⌘⇧]', categoryKey: 'cmd.cat.session', icon: ChevronRight, action: () => switchSession(1) },
    { nameKey: 'cmd.shareSession', shortcut: '⌘⇧S', categoryKey: 'cmd.cat.chat', icon: Share2, action: () => setShareDialogOpen(true) },
    { nameKey: 'cmd.exportMarkdown', categoryKey: 'cmd.cat.chat', icon: FileDown, action: () => {
      App.ExportSessionAsMarkdown('').then((content: string) => {
        if (!content) return
        App.SaveExportedFile('session.md', content).then((path: string) => {
          if (path) showToast('success', 'Session exported')
        }).catch(() => {})
      }).catch(() => {})
    } },
    { nameKey: 'cmd.exportJSON', categoryKey: 'cmd.cat.chat', icon: FileDown, action: () => {
      App.ExportSessionAsJSON('').then((content: string) => {
        if (!content) return
        App.SaveExportedFile('session.json', content).then((path: string) => {
          if (path) showToast('success', 'Session exported')
        }).catch(() => {})
      }).catch(() => {})
    } },
    { nameKey: 'cmd.copyMarkdown', categoryKey: 'cmd.cat.chat', icon: FileDown, action: () => {
      App.ExportSessionAsMarkdown('').then((content: string) => {
        if (!content) return
        navigator.clipboard.writeText(content).then(() => {
          showToast('success', 'Markdown copied to clipboard')
        }).catch(() => {})
      }).catch(() => {})
    } },
    { nameKey: 'cmd.toggleContext', shortcut: '⌘.', categoryKey: 'cmd.cat.chat', icon: PanelRight, action: toggleContextPanel },
    { nameKey: 'cmd.togglePreview', shortcut: '⌘⇧P', categoryKey: 'cmd.cat.view', icon: MonitorPlay, action: () => setPreviewSignal(n => n + 1) },
    { nameKey: 'cmd.toggleTheme', shortcut: '⌘⇧T', categoryKey: 'cmd.cat.settings', icon: SunMoon, action: () => toggleTheme() },
    { nameKey: 'cmd.zoomIn', shortcut: '⌘+', categoryKey: 'cmd.cat.settings', icon: ZoomIn, action: () => zoomIn() },
    { nameKey: 'cmd.zoomOut', shortcut: '⌘-', categoryKey: 'cmd.cat.settings', icon: ZoomOut, action: () => zoomOut() },
    { nameKey: 'cmd.zoomReset', shortcut: '⌘0', categoryKey: 'cmd.cat.settings', icon: ZoomOut, action: () => resetZoom() },
    { nameKey: 'cmd.openSettings', shortcut: '⌘,', categoryKey: 'cmd.cat.settings', icon: Settings, action: () => setView('settings') },
    { nameKey: 'cmd.switchModel', categoryKey: 'cmd.cat.settings', icon: Settings, action: () => setView('settings') },
    { nameKey: 'cmd.toggleSidebar', shortcut: '⌘B', categoryKey: 'cmd.cat.navigation', icon: PanelLeft, action: toggleSidebar },
    { nameKey: 'cmd.goChat', categoryKey: 'cmd.cat.view', icon: MessageSquare, action: () => setView('chat') },
    { nameKey: 'cmd.goFiles', categoryKey: 'cmd.cat.view', icon: FolderOpen, action: () => setView('files') },
    { nameKey: 'cmd.goIM', categoryKey: 'cmd.cat.view', icon: Radio, action: () => setView('im') },
    { nameKey: 'cmd.goMCP', categoryKey: 'cmd.cat.view', icon: Server, action: () => setView('mcp') },
    { nameKey: 'cmd.goLanChat', categoryKey: 'cmd.cat.view', icon: Radio, action: () => setView('lanchat') },
    { nameKey: 'cmd.goDebug', categoryKey: 'cmd.cat.view', icon: Bug, action: () => setView('debug') },
    { nameKey: 'cmd.showShortcuts', shortcut: '?', categoryKey: 'cmd.cat.navigation', icon: Search, action: () => setKbShortcutsOpen(true) },
  ], [toggleContextPanel, toggleSidebar, openSessionSearch])

  return (
    <div style={{ display: 'flex', flexDirection: 'column', width: '100%', height: '100%' }}>
      {}
      {needsOnboard ? (
        <Onboarding onComplete={() => {
          setNeedsOnboard(false)
          App.GetConfig().then(cfg => {
            setStatusBarData(prev => ({
              ...prev,
              vendor: cfg.vendor || prev.vendor,
              model: cfg.model || prev.model,
            }))
          }).catch(() => {})
        }} />
      ) : (
        <>
          {}
          {!hideDragBar && <TopDragBar subtitle={currentWorkspace ? currentWorkspace.split('/').filter(Boolean).slice(-2).join(' / ') : undefined} />}

          {}
          <div style={{ display: 'flex', flex: 1, minHeight: 0, position: 'relative' }}>
            <NavRail view={view} onViewChange={setView} onAbout={() => setAboutDialogOpen(true)} lanChatUnread={view === 'lanchat' ? 0 : lanChatUnread} sidebarOpen={sidebarOpen} onToggleSidebar={() => setSidebarOpen(!sidebarOpen)} onOpenRoom={onOpenRoom} />

            {view === 'chat' && (
              <div
                style={{
                  // D14: the sidebar slides instead of popping. It stays mounted
                  // (its state is kept) and is revealed by animating the wrapper width.
                  width: sidebarOpen ? sidebarWidth + 5 : 0,
                  overflow: 'hidden',
                  flexShrink: 0,
                  display: 'flex',
                  transition: 'width var(--motion-enter)',
                }}
              >
                <Sidebar key={currentWorkspace || 'default-workspace'} width={sidebarWidth} open={sidebarOpen} focusSearchSignal={searchFocusSignal} workspace={currentWorkspace} onClose={() => setSidebarOpen(false)} activeSessionId={activeSessionId} onSessionSelect={setActiveSessionId} onShare={() => setShareDialogOpen(true)} showToast={showToast} />
                {}
                <div
                  onMouseDown={() => {
                    sidebarDragRef.current = true
                    document.body.style.cursor = 'col-resize'
                    document.body.style.userSelect = 'none'
                  }}
                  style={{
                    width: 5,
                    cursor: 'col-resize',
                    flexShrink: 0,
                    background: 'transparent',
                    transition: 'background var(--motion-fast)',
                  }}
                  onMouseEnter={(e) => { (e.currentTarget as HTMLDivElement).style.background = 'var(--color-border)' }}
                  onMouseLeave={(e) => { if (!sidebarDragRef.current) (e.currentTarget as HTMLDivElement).style.background = 'transparent' }}
                />
              </div>
            )}

            <div style={{ flex: 1, display: 'flex', flexDirection: 'column', minWidth: 0, position: 'relative' }}>
              {}
              <div style={{ display: view === 'chat' ? 'flex' : 'none', flex: 1, flexDirection: 'column', minWidth: 0, overflow: 'hidden', height: 0 }}>
                <ChatView key={currentWorkspace || 'default-workspace'} workspace={currentWorkspace} sessionId={activeSessionId} onWorkspaceSelected={handleWorkspaceSelected} onShare={() => setShareDialogOpen(true)} showToast={showToast} onNewSession={() => { App.NewSession().then((id: any) => { if (typeof id === 'string') setActiveSessionId(id) }).catch(() => {}) }} />
              </div>
              {view === 'settings' && <SettingsPage onBack={backToChat} onNavigate={setView} onOpenContext={() => { setView('chat'); setContextPanelOpen(true) }} onOpenShare={() => setShareDialogOpen(true)} onOpenAbout={() => setAboutDialogOpen(true)} showToast={showToast} />}
              {view === 'debug' && <DebugConsole />}
              {view === 'im' && <IMManagement />}
              {view === 'files' && <FileBrowser onBack={backToChat} />}
              {view === 'mcp' && <MCPServers onBack={backToChat} />}
              {view === 'lanchat' && <LanChatView onUnreadChange={setLanChatUnread} />}
              {view === 'cron' && <CronManagement onBack={backToChat} />}
            </div>

            {contextPanelOpen && view === 'chat' && (
              <ContextPanel
                onClose={() => setContextPanelOpen(false)}
                statusBarData={statusBarData}
              />
            )}
            {view === 'chat' && (
              <PreviewPanel workspace={currentWorkspace} openSignal={previewSignal} />
            )}
          </div>

          {}
          <StatusBar
            onContextToggle={() => setContextPanelOpen(prev => !prev)}
            data={statusBarData}
            zoom={zoom}
            onZoomIn={zoomIn}
            onZoomOut={zoomOut}
            onZoomReset={resetZoom}
          />
        </>
      )}

      {}
      {cmdPaletteOpen && (
        <CommandPalette
          onClose={() => setCmdPaletteOpen(false)}
          actions={cmdPaletteActions}
        />
      )}
      {shareDialogOpen && <RealShareDialog onClose={() => setShareDialogOpen(false)} />}
      {aboutDialogOpen && <AboutDialog onClose={() => setAboutDialogOpen(false)} />}
      {kbShortcutsOpen && <KeyboardShortcuts onClose={() => setKbShortcutsOpen(false)} />}
      {updateNotifOpen && <UpdateNotification onClose={() => setUpdateNotifOpen(false)} />}
      {approvalRequest && <ApprovalDialog request={approvalRequest} onClose={() => setApprovalRequest(null)} />}
      {askUserRequest && <AskUserDialog request={askUserRequest} onClose={() => setAskUserRequest(null)} />}
      {pairingRequest && <PairingCodeDialog request={pairingRequest} onClose={() => setPairingRequest(null)} />}
      <LanChatApprovalDialog />
      <ToastContainer toasts={toasts} onDismiss={dismissToast} />
    </div>
  )
}

export function Layout({ onOpenRoom, hideDragBar }: { onOpenRoom?: () => void; hideDragBar?: boolean } = {}) {
  const initialFromOS = useMemo(() => detectSystemLocale(), [])

  const handleLocaleChange = useCallback(async (locale: Locale) => {
    try {
      await App.UpdateConfig({ language: locale })
    } catch {
    }
  }, [])

  return (
    <I18nProvider initialLocale={initialFromOS} onLocaleChange={handleLocaleChange}>
      <LayoutInner onOpenRoom={onOpenRoom} hideDragBar={hideDragBar} />
    </I18nProvider>
  )
}
