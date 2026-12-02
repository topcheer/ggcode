import React from 'react'

interface State { error: Error | null }

/**
 * Top-level render-error boundary.
 *
 * Without it a single uncaught exception in any component unmounts the whole
 * React tree and the WebView shows a blank page with no diagnostics (seen
 * when typing "/" crashed ChatView: a ref was read from a useMemo before its
 * declaration). The boundary keeps the window alive, shows the error and offers
 * a retry / reload. Text is deliberately bilingual and static: it must render
 * even when the crash happened inside the i18n provider.
 */
export class ErrorBoundary extends React.Component<React.PropsWithChildren, State> {
  state: State = { error: null }

  static getDerivedStateFromError(error: Error): State {
    return { error }
  }

  componentDidCatch(error: Error, info: React.ErrorInfo) {
    // Wails does not forward JS console output in production builds; this is
    // still the only hook the Go side / Web Inspector can see.
    console.error('[desktop] uncaught render error:', error, info.componentStack)
  }

  render() {
    if (!this.state.error) return this.props.children
    return <CrashScreen error={this.state.error} onRetry={() => this.setState({ error: null })} />
  }
}

function CrashScreen({ error, onRetry }: { error: Error; onRetry: () => void }) {
  const [copied, setCopied] = React.useState(false)
  const details = `${error.name}: ${error.message}\n\n${error.stack ?? '(no stack)'}`
  const copy = async () => {
    try { await navigator.clipboard.writeText(details); setCopied(true); setTimeout(() => setCopied(false), 1500) } catch { /* clipboard unavailable */ }
  }
  const btn: React.CSSProperties = {
    height: 34, padding: '0 14px', borderRadius: 'var(--radius-md)', fontSize: 13, cursor: 'pointer',
    background: 'var(--color-surface)', border: '1px solid var(--color-border)', color: 'var(--text-primary)',
  }
  return (
    <div style={{
      height: '100vh', overflow: 'auto', boxSizing: 'border-box', padding: '48px 32px',
      display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', gap: 16,
      background: 'var(--color-bg)', color: 'var(--text-primary)', fontFamily: 'inherit',
    }}>
      <div style={{ fontSize: 18, fontWeight: 600 }}>界面渲染出错 / Something went wrong rendering the UI</div>
      <div style={{ fontSize: 13, color: 'var(--text-secondary)', textAlign: 'center', maxWidth: 560 }}>
        页面遇到未捕获的异常。你可以重试或重新加载窗口；会话数据不受影响。
        <br />
        The view hit an uncaught exception. Retry or reload the window; your session data is unaffected.
      </div>
      <code style={{
        fontSize: 12, color: 'var(--color-primary)', maxWidth: 720, wordBreak: 'break-all', textAlign: 'center',
        padding: '6px 10px', background: 'var(--color-surface)', borderRadius: 'var(--radius-md)',
      }}>{error.name}: {error.message}</code>
      <div style={{ display: 'flex', gap: 10 }}>
        <button type="button" style={{ ...btn, borderColor: 'var(--color-primary)' }} onClick={onRetry}>重试 / Retry</button>
        <button type="button" style={btn} onClick={() => window.location.reload()}>重新加载 / Reload</button>
        <button type="button" style={btn} onClick={copy}>{copied ? '已复制 / Copied' : '复制详情 / Copy details'}</button>
      </div>
      <pre style={{
        fontSize: 11, color: 'var(--text-tertiary)', maxWidth: 760, overflow: 'auto', margin: 0,
        padding: '8px 10px', background: 'var(--color-surface)', borderRadius: 'var(--radius-md)',
        whiteSpace: 'pre-wrap', wordBreak: 'break-all', maxHeight: 200, textAlign: 'left',
      }}>{error.stack}</pre>
    </div>
  )
}
