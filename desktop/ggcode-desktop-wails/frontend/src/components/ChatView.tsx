import React, { useState, useRef, useEffect, useCallback, useMemo } from 'react'
import { ArrowUp, Square, Share2, ChevronDown, ChevronRight, ClipboardPaste, User, Copy, Check, ClipboardCopy, Search, X, ChevronUp, Download, ImagePlus, Plus, RefreshCw, FileDiff, FlaskConical, Bug } from 'lucide-react'
import * as App from '../../wailsjs/go/main/App'
import { ClipboardGetText, EventsOn, BrowserOpenURL } from '../../wailsjs/runtime/runtime'
import { marked } from 'marked'
import hljs from 'highlight.js'
import { useTranslation } from '../i18n'
import { SkeletonMessages } from './Skeleton'
import { ContextMenu, type ContextMenuItem } from './ContextMenu'
import { TeamBoard, type TeamBoardSnapshot } from './TeamBoard'
import { appendBufferedChunks, appendUserMessage, finishAssistantMessage, finishAssistantRun, parseStreamData } from './chatStreamState'
import { useStreamBuffer, type BufferedChunk } from '../hooks/useStreamBuffer'
import { prefersReducedMotion } from '../utils/motion'
import { sanitizeMarkdownHTML, sanitizeSVGHTML } from '../utils/sanitize'

marked.setOptions({ gfm: true, breaks: true })

function splitContent(content: string): { type: 'markdown' | 'mermaid' | 'svg'; text: string }[] {
  const segments: { type: 'markdown' | 'mermaid' | 'svg'; text: string }[] = []
  let i = 0
  while (i < content.length) {
    const fenceMatch = content.slice(i).match(/```(mermaid|svg)\n?/)
    if (!fenceMatch) {
      const rest = content.slice(i)
      if (rest) segments.push({ type: 'markdown', text: rest })
      break
    }
    const lang = fenceMatch[1] as 'mermaid' | 'svg'
    const absStart = i + fenceMatch.index!

    const before = content.slice(i, absStart)
    if (before) segments.push({ type: 'markdown', text: before })

    const afterOpen = absStart + fenceMatch[0].length
    const closeFence = content.indexOf('\n```', afterOpen)
    if (closeFence === -1) {
      break
    }
    const blockSrc = content.slice(afterOpen, closeFence)
    segments.push({ type: lang, text: blockSrc })
    i = closeFence + 4
  }
  return segments
}

function safeMarkdown(text: string): string {
  if (!text) return ''
  try {
    return sanitizeMarkdownHTML(marked.parse(text) as string)
  } catch {
    return text.replace(/</g, '&lt;').replace(/>/g, '&gt;')
  }
}

// Highlighted HTML cache. During streaming the message's innerHTML is rebuilt on
// every flush, which wipes `data-highlighted` and used to re-run highlight.js
// on every code block each time (with language auto-detection for untagged
// blocks). Keyed by language + source text, so a settled block costs a map
// lookup; auto-detection is off (untagged blocks stay plain text) and very long
// blocks are not highlighted at all.
const highlightCache = new Map<string, string>()
const HIGHLIGHT_CACHE_MAX = 500
const HIGHLIGHT_MAX_LINES = 2000

function applyHighlighted(code: HTMLElement, lang: string) {
  const text = code.textContent || ''
  if (!lang || !hljs.getLanguage(lang)) return
  if (text.split('\n').length > HIGHLIGHT_MAX_LINES) return
  const key = `${lang}\u0000${text}`
  let html = highlightCache.get(key)
  if (html === undefined) {
    try {
      html = hljs.highlight(text, { language: lang, ignoreIllegals: true }).value
    } catch {
      return
    }
    if (highlightCache.size >= HIGHLIGHT_CACHE_MAX) highlightCache.clear()
    highlightCache.set(key, html)
  }
  code.innerHTML = html
  code.classList.add('hljs', `language-${lang}`)
}

export interface CodeBlockLabels { copy: string; copied: string; expandLines: (n: number) => string; collapse: string }

function enhanceCodeBlocks(container: HTMLElement, labels: CodeBlockLabels) {
  const preBlocks = container.querySelectorAll('pre')
  preBlocks.forEach((pre) => {
    if (pre.querySelector('.code-block-header')) return

    const code = pre.querySelector('code')
    if (!code) return

    const langClass = Array.from(code.classList).find((c: string) => c.startsWith('language-'))
    const lang = langClass ? langClass.replace('language-', '') : ''

    try {
      if (!code.hasAttribute('data-highlighted')) {
        applyHighlighted(code, lang)
        code.setAttribute('data-highlighted', 'true')
      }
    } catch {  }

    pre.style.position = 'relative'

    const header = document.createElement('div')
    header.className = 'code-block-header'
    header.style.cssText = 'display:flex;align-items:center;justify-content:space-between;padding:2px 0 6px;font-size:11px;color:var(--text-tertiary);font-family:var(--font-mono,SF Mono,monospace);'

    const langSpan = document.createElement('span')
    langSpan.textContent = lang || 'text'
    langSpan.style.cssText = 'opacity:0.7;text-transform:lowercase;'
    header.appendChild(langSpan)

    const copyBtn = document.createElement('button')
    copyBtn.textContent = labels.copy
    copyBtn.type = 'button'
    copyBtn.style.cssText = 'padding:1px 8px;border-radius:3px;border:1px solid var(--color-border);background:var(--color-surface);color:var(--text-tertiary);cursor:pointer;font-size:11px;opacity:0;transition:opacity var(--motion-fast);'
    copyBtn.addEventListener('mouseenter', () => { copyBtn.style.opacity = '1' })
    copyBtn.addEventListener('mouseleave', () => { copyBtn.style.opacity = '0' })

    pre.addEventListener('mouseenter', () => { copyBtn.style.opacity = '1' })
    pre.addEventListener('mouseleave', () => { copyBtn.style.opacity = '0' })

    copyBtn.addEventListener('click', (e) => {
      e.preventDefault()
      e.stopPropagation()
      const text = code.textContent || ''
      navigator.clipboard.writeText(text).then(() => {
        copyBtn.textContent = labels.copied
        copyBtn.style.color = 'var(--color-success)'
        copyBtn.style.borderColor = 'var(--color-success)'
        copyBtn.style.opacity = '1'
        setTimeout(() => {
          copyBtn.textContent = labels.copy
          copyBtn.style.color = ''
          copyBtn.style.borderColor = ''
          copyBtn.style.opacity = '0'
        }, 1500)
      }).catch(() => {})
    })
    header.appendChild(copyBtn)

    pre.insertBefore(header, code)

    pre.style.paddingTop = '4px'

    const lineCount = (code.textContent || '').split('\n').length
    if (lineCount > 30) {
      const collapsedMaxHeight = '420px'
      pre.style.maxHeight = collapsedMaxHeight
      pre.style.overflow = 'hidden'
      pre.style.position = 'relative'

      const expandBtn = document.createElement('button')
      expandBtn.textContent = labels.expandLines(lineCount)
      expandBtn.type = 'button'
      expandBtn.style.cssText = 'position:absolute;bottom:0;left:0;right:0;padding:6px 0;background:linear-gradient(transparent,var(--color-surface));border:none;color:var(--color-primary);cursor:pointer;font-size:11px;font-family:var(--font-mono,monospace);text-align:center;transition:background var(--motion-fast);'
      let expanded = false
      expandBtn.addEventListener('click', (e) => {
        e.preventDefault()
        e.stopPropagation()
        expanded = !expanded
        if (expanded) {
          pre.style.maxHeight = ''
          pre.style.overflow = ''
          expandBtn.textContent = labels.collapse
          expandBtn.style.position = 'sticky'
          expandBtn.style.background = 'var(--color-surface)'
        } else {
          pre.style.maxHeight = collapsedMaxHeight
          pre.style.overflow = 'hidden'
          expandBtn.textContent = labels.expandLines(lineCount)
          expandBtn.style.position = 'absolute'
          expandBtn.style.background = 'linear-gradient(transparent,var(--color-surface))'
        }
      })
      pre.appendChild(expandBtn)
    }
    const anchors = container.querySelectorAll<HTMLAnchorElement>('a[href]')
    anchors.forEach((a) => {
      if (a.getAttribute('data-external')) return
      const href = a.getAttribute('href') || ''
      if (href.startsWith('http://') || href.startsWith('https://')) {
        a.setAttribute('data-external', 'true')
        a.addEventListener('click', (e) => {
          e.preventDefault()
          e.stopPropagation()
          BrowserOpenURL(href)
        })
      }
    })
  })
}

function enhanceDiffBlocks(container: HTMLElement) {
  const diffBlocks = container.querySelectorAll<HTMLPreElement>('pre code.language-diff')
  diffBlocks.forEach((code) => {
    if (code.getAttribute('data-diff-enhanced')) return
    code.setAttribute('data-diff-enhanced', 'true')
    const lines = (code.textContent || '').split('\n')
    code.innerHTML = lines.map((line) => {
      const escaped = line.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
      if (line.startsWith('+') && !line.startsWith('+++')) {
        return `<span class="diff-add">${escaped}</span>`
      }
      if (line.startsWith('-') && !line.startsWith('---')) {
        return `<span class="diff-del">${escaped}</span>`
      }
      if (line.startsWith('@@')) {
        return `<span class="diff-hunk">${escaped}</span>`
      }
      return escaped
    }).join('\n')
  })
}

const MessageContent = React.memo(function MessageContent({ content, streaming }: { content: string; streaming?: boolean }) {
  const { t } = useTranslation()
  const labels = useMemo<CodeBlockLabels>(() => ({
    copy: t('code.copy'), copied: t('code.copied'), collapse: t('code.collapse'),
    expandLines: (n: number) => t('code.expandLines', { n }),
  }), [t])
  const segments = useMemo(() => splitContent(content), [content])
  const htmlCache = useMemo(() => segments.map(seg => {
    if (seg.type === 'markdown') return { type: 'markdown' as const, html: safeMarkdown(seg.text) }
    if (seg.type === 'svg') return { type: 'svg' as const, html: sanitizeSVGHTML(seg.text) }
    return { type: 'mermaid' as const, text: seg.text }
  }), [segments])
  const containerRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (containerRef.current) {
      enhanceCodeBlocks(containerRef.current, labels)
      enhanceDiffBlocks(containerRef.current)
    }
  }, [htmlCache, labels])

  return (
    <div ref={containerRef} className={streaming ? 'msg-content is-streaming' : 'msg-content'}>
      {htmlCache.map((seg, i) => {
        if (seg.type === 'markdown') {
          return <div key={i} className="markdown-body" dangerouslySetInnerHTML={{ __html: seg.html }} />
        }
        if (seg.type === 'svg') {
          return <div key={i} className="svg-rendered" dangerouslySetInnerHTML={{ __html: seg.html }} />
        }
        return (
          <pre key={i} className="mermaid-src">
            <code className="language-mermaid">{seg.text}</code>
          </pre>
        )
      })}
      {/* Inline caret rendered via CSS ::after on the last block, so it sits at the
          end of the text instead of on its own line (style.css .is-streaming). */}
    </div>
  )
})

type ChatRole = 'user' | 'assistant' | 'system' | 'tool' | 'reasoning' | 'error'

interface PastedImageAttachment {
  id: string
  mimeType: string
  data: string
  previewUrl: string
  name?: string
}

interface ChatMessage {
  id: string
  role: ChatRole
  content: string
  images?: PastedImageAttachment[]
  toolName?: string
  toolID?: string
  toolArgs?: string
  toolDisplayName?: string
  toolDetail?: string
  agentID?: string
  teammateName?: string
  isError?: boolean
  streaming?: boolean
  timestamp: number
  toolDurationSec?: number
  source?: string
  lanchatFrom?: string
  deliveryStatus?: 'pending' | 'sent' | 'failed'
  reasoningDuration?: number
  responseDuration?: number
  runSummary?: RunSummaryData
}

interface RunSummaryData {
  durationSec: number
  toolCalls: number
  errors: number
  inputTokens?: number
  outputTokens?: number
  filesEdited?: number
}

// #5633: mid-run injected guidance is stored verbatim in the session
// (first text block = LLM-facing preamble), but it must never render as
// user-visible content when a session is reloaded. Strip the known
// preamble families; keep the real payload that follows.
function stripGuidancePreamble(raw: string): string {
  const markers = [
    'New user guidance arrived while you were working',
    'The user RETRACTED the request',
  ]
  for (const marker of markers) {
    if (raw.startsWith(marker)) {
      const sep = raw.indexOf('\n\n')
      const stripped = sep >= 0 ? raw.slice(sep + 2) : ''
      // Preamble-only message (e.g. retraction notice): hide entirely
      // rather than rendering the raw LLM-facing instruction.
      return stripped.trim()
    }
  }
  return raw
}

function parseLanChatContent(raw: string): { from: string; content: string } | null {
  const match = raw.match(/\[LAN Chat from (.+?)\]:\s*/m)
  if (!match) return null
  const from = match[1]
  let content = raw.slice(match.index! + match[0].length)
  return { from, content }
}

interface AgentPanel {
  id: string
  name: string
  kind: 'subagent' | 'teammate'
  status: 'running' | 'completed' | 'failed' | 'idle'
  task: string
  messages: ChatMessage[]
  reasoningBuf: string
}

interface StreamEvent {
  type: 'text' | 'tool_call_chunk' | 'tool_call_done' | 'tool_result' | 'done' | 'error' | 'reasoning' | 'reasoning_done' | 'run_done' | 'system'
    | 'subagent_text' | 'subagent_reasoning' | 'subagent_tool_call' | 'subagent_tool_result' | 'subagent_done'
    | 'swarm_text' | 'swarm_tool_call' | 'swarm_tool_result' | 'swarm_spawned' | 'swarm_idle' | 'swarm_board_updated' | 'usage_update' | 'user_message'
  data: unknown
}

interface TextPayload { content: string }
interface ToolCallPayload { id: string; name: string; arguments?: string; displayName?: string; detail?: string }
interface ToolResultPayload { id?: string; name: string; result: string; isError: boolean }
interface DonePayload { inputTokens?: number; outputTokens?: number }
interface ErrorPayload { message: string }
interface ReasoningPayload { content: string }

interface StatusBarState {
  vendor: string
  model: string
  mode: string
  effort: string
  contextUsed: number
  contextTotal: number
  usagePercent: number
  compactRemainingPercent: number
  inputTokens: number
  outputTokens: number
  cacheRead: number
  cacheWrite: number
  cacheHit: number
  pricingType: string
  planLabel: string
  status: string
}

let idCounter = 0
function nextID(): string {
  return `msg-${Date.now()}-${++idCounter}`
}

function parseJSON<T>(raw: unknown): T | null {
  return parseStreamData<T>(raw)
}

function formatTokens(n: number): string {
  if (n >= 1_000_000 && n % 1_000_000 === 0) return `${n / 1_000_000}m`
  if (n >= 1_000 && n % 1_000 === 0) return `${n / 1_000}k`
  return String(n)
}

function sameMessageShape(a: ChatMessage, b: ChatMessage): boolean {
  return a.role === b.role &&
    a.content === b.content &&
    a.toolName === b.toolName &&
    a.toolID === b.toolID &&
    a.toolArgs === b.toolArgs &&
    a.toolDisplayName === b.toolDisplayName &&
    a.toolDetail === b.toolDetail &&
    a.isError === b.isError &&
    a.streaming === b.streaming
}

function materializeHistory(history: any[], previous: ChatMessage[]): ChatMessage[] {
  const next = history.map((h: any, index: number) => {
    const candidate: ChatMessage = {
      id: h.id || h.ID || previous[index]?.id || nextID(),
      role: (h.role || 'assistant') as ChatRole,
      content: h.content || '',
      toolName: h.toolName,
      toolID: h.toolID,
      toolArgs: h.toolArgs,
      toolDisplayName: h.toolDisplayName,
      toolDetail: h.toolDetail,
      isError: h.isError,
      streaming: !!h.streaming,
      timestamp: previous[index]?.timestamp || Date.now(),
    }
    if (candidate.role === 'user' && typeof candidate.content === 'string') {
      candidate.content = stripGuidancePreamble(candidate.content)
      const parsed = parseLanChatContent(candidate.content)
      if (parsed) {
        candidate.content = parsed.content
        candidate.source = 'lanchat'
        candidate.lanchatFrom = parsed.from
      }
    }
    const prev = previous[index]
    if (prev && sameMessageShape(prev, candidate)) {
      return prev
    }
    return candidate
  })
  if (next.length === previous.length && next.every((msg, index) => msg === previous[index])) {
    return previous
  }
  return next
}

const MAX_RENDERED_MESSAGES = 500

function appendAndTrim(prev: ChatMessage[], ...newMsgs: ChatMessage[]): ChatMessage[] {
  const combined = [...prev, ...newMsgs]
  if (combined.length <= MAX_RENDERED_MESSAGES) return combined
  return combined.slice(-MAX_RENDERED_MESSAGES)
}

function isNearBottom(el: HTMLElement | null, threshold = 200): boolean {
  if (!el) return true
  return el.scrollHeight - el.scrollTop - el.clientHeight <= threshold
}

function getTabAutoScroll(state: Record<string, boolean>, tab: string): boolean {
  return state[tab] ?? true
}

function imageFromClipboardAttachment(att: any): PastedImageAttachment | null {
  if (att?.kind !== 'image' || !att.data) return null
  const mimeType = att.mimeType || 'image/png'
  return {
    id: nextID(),
    mimeType,
    data: att.data,
    previewUrl: `data:${mimeType};base64,${att.data}`,
    name: att.name || 'clipboard-image',
  }
}

function formatTextAttachment(att: any): string {
  const name = att?.name || 'clipboard-file'
  const path = att?.path ? ` (${att.path})` : ''
  return `\n\n--- ${name}${path} ---\n${att.content || ''}\n--- end ${name} ---`
}

function detectCodeLanguage(text: string): string | null {
  const t = text.trim()
  const first50 = t.slice(0, 50)

  if (/^#!\/(usr\/)?bin\//.test(t)) {
    if (/bash|sh|zsh/.test(first50)) return 'bash'
    if (/python/.test(first50)) return 'python'
    if (/node/.test(first50)) return 'javascript'
    if (/ruby/.test(first50)) return 'ruby'
    return 'bash'
  }

  if (/^(FROM|RUN|COPY|ADD|CMD|ENTRYPOINT|ENV|ARG|WORKDIR|EXPOSE|VOLUME|LABEL|HEALTHCHECK)\s/m.test(t)) return 'dockerfile'

  if (/^package\s+\w+/m.test(t) || /\bfunc\s+(\(\s*\w+\s+\*?\w+\s*\)\s+)?\w+\s*\(/.test(t)) return 'go'

  if (/^(pub\s+)?(fn|impl|trait|use|mod|struct|enum|match)\s/m.test(t)) return 'rust'

  if (/^(def |class |import |from )/m.test(t) || /^\s+(if |elif |else:|for |while |try:|except|finally:)/m.test(t)) return 'python'

  if (/\b(import|export)\s+/.test(t) || /\binterface\s+\w+/.test(t)) return 'typescript'
  if (/=>/.test(t) || /\bconst\s+\w+\s*=/.test(t) || /\blet\s+\w+\s*=/.test(t)) return 'javascript'

  if (/\b(public|private|protected)\s+(static\s+)?(class|void|int|String|boolean)\b/.test(t)) return 'java'

  if (/^#include\s+[<\"]/.test(t) || /\bint\s+main\s*\(/.test(t)) return 'cpp'

  if (/\b(SELECT|INSERT|UPDATE|DELETE|CREATE|ALTER|DROP)\s+/i.test(t) && /\b(FROM|INTO|TABLE|SET|WHERE)\b/i.test(t)) return 'sql'

  if (/^<\?xml/.test(t) || /^<!DOCTYPE\s+html/i.test(t) || /^<html/i.test(t)) return 'html'

  if (/^[\w\-.#:\[\]>,\s]+\s*\{[^}]*[:;]/m.test(t)) return 'css'

  if (/^[\w\-.]+\s*:\s/m.test(t) && /\n[\w\-.]+\s*:\s/m.test(t)) return 'yaml'

  if (/^[{[]/.test(t) && /[}\]]\s*$/.test(t)) return 'json'

  if (/^(echo |cd |ls |mkdir |rm |cp |mv |sudo |apt |brew |git |npm |yarn |pip |cargo |go |docker |kubectl )/m.test(t)) return 'bash'

  return null
}

function isLikelyCode(text: string): { isCode: boolean; language: string | null } {
  const trimmed = text.trim()
  if (trimmed.length < 10) return { isCode: false, language: null }

  if (/^https?:\/\//.test(trimmed)) return { isCode: false, language: null }

  const lines = trimmed.split('\n')

  if (/\t/.test(text) && lines.length > 1) {
    return { isCode: true, language: detectCodeLanguage(text) }
  }

  const indentedLines = lines.filter(l => /^ {4,}\S/.test(l))
  if (indentedLines.length >= 2) {
    return { isCode: true, language: detectCodeLanguage(text) }
  }

  const language = detectCodeLanguage(text)
  if (language) {
    return { isCode: true, language }
  }

  const semicolonLines = lines.filter(l => /;\s*$/.test(l))
  if (semicolonLines.length >= 3 && lines.length > 2) {
    return { isCode: true, language: null }
  }

  if (/\{/.test(text) && /\}/.test(text)) {
    const braceLines = lines.filter(l => /[{}]/.test(l))
    if (braceLines.length >= 3) {
      return { isCode: true, language: null }
    }
  }

  return { isCode: false, language: null }
}

interface SlashCommand {
  cmd: string
  desc: string
  category: 'chat' | 'config' | 'session' | 'code' | 'system'
}

const SLASH_COMMANDS: SlashCommand[] = [
  { cmd: '/help', desc: 'Show available commands', category: 'system' },
  { cmd: '/model', desc: 'Switch or view AI model', category: 'config' },
  { cmd: '/mode', desc: 'Change permission mode (auto/supervised/plan/bypass)', category: 'config' },
  { cmd: '/clear', desc: 'Clear chat history', category: 'chat' },
  { cmd: '/compact', desc: 'Compact context window', category: 'chat' },
  { cmd: '/context', desc: 'Show context usage details', category: 'chat' },
  { cmd: '/cost', desc: 'Show token usage and cost', category: 'chat' },
  { cmd: '/copy', desc: 'Copy conversation to clipboard', category: 'chat' },
  { cmd: '/export', desc: 'Download conversation as markdown file', category: 'chat' },
  { cmd: '/sessions', desc: 'Browse and switch sessions', category: 'session' },
  { cmd: '/config', desc: 'View or edit configuration', category: 'config' },
  { cmd: '/status', desc: 'Show runtime status', category: 'system' },
  { cmd: '/skills', desc: 'Browse available skills', category: 'system' },
  { cmd: '/mcp', desc: 'Manage MCP servers', category: 'system' },
  { cmd: '/review', desc: 'Review code changes (git diff)', category: 'code' },
  { cmd: '/diff', desc: 'Show working tree diff', category: 'code' },
  { cmd: '/reflect', desc: 'Trigger self-reflection', category: 'system' },
  { cmd: '/undo', desc: 'Undo last file edit', category: 'code' },
  { cmd: '/regenerate', desc: 'Regenerate last response', category: 'chat' },
  { cmd: '/todo', desc: 'Task management', category: 'system' },
  { cmd: '/init', desc: 'Initialize project memory files', category: 'system' },
  { cmd: '/lang', desc: 'Change interface language', category: 'config' },
  { cmd: '/bug', desc: 'Report a bug', category: 'system' },
]

function getActivityLabel(toolName: string, t: (key: string) => string): string {
  switch (toolName) {
    case 'read_file':
    case 'multi_file_read':
      return t('chat.activity.reading')
    case 'edit_file':
    case 'multi_edit_file':
    case 'multi_file_edit':
      return t('chat.activity.editing')
    case 'write_file':
    case 'multi_file_write':
      return t('chat.activity.writing')
    case 'run_command':
    case 'start_command':
      return t('chat.activity.running')
    case 'grep':
    case 'search_files':
    case 'glob':
      return t('chat.activity.searching')
    case 'list_directory':
      return t('chat.activity.browsing')
    case 'git_status':
    case 'git_diff':
    case 'git_log':
    case 'git_add':
    case 'git_commit':
    case 'git_branch_list':
    case 'git_remote':
    case 'git_show':
    case 'git_blame':
    case 'git_stash':
    case 'git_stash_list':
      return t('chat.activity.git')
    case 'lsp_definition':
    case 'lsp_references':
    case 'lsp_hover':
    case 'lsp_symbols':
    case 'lsp_workspace_symbols':
    case 'lsp_diagnostics':
    case 'lsp_rename':
    case 'lsp_code_actions':
    case 'lsp_implementation':
    case 'lsp_prepare_call_hierarchy':
    case 'lsp_incoming_calls':
    case 'lsp_outgoing_calls':
      return t('chat.activity.analyzing')
    case 'web_search':
    case 'web_fetch':
      return t('chat.activity.searching')
    case 'browser':
      return t('chat.activity.browsing')
    case 'task_create':
    case 'task_update':
    case 'task_get':
    case 'task_list':
    case 'task_stop':
      return t('chat.activity.managing')
    case 'spawn_agent':
    case 'wait_agent':
    case 'list_agents':
      return t('chat.activity.subagent')
    case 'enter_plan_mode':
    case 'exit_plan_mode':
      return t('chat.activity.planMode')
    case 'ask_user':
      return t('chat.activity.waiting')
    case 'save_memory':
      return t('chat.activity.saving')
    case 'sleep':
      return t('chat.activity.waiting')
    default:
      if (toolName.startsWith('mcp_'))
        return t('chat.activity.running')
      return t('status.thinking')
  }
}

export function ChatView({ onShare, sessionId, workspace, onWorkspaceSelected, showToast, onNewSession }: { onShare?: () => void; sessionId?: string; workspace?: string; onWorkspaceSelected?: (dir: string) => void; showToast?: (type: 'success' | 'error' | 'info', message: string) => void; onNewSession?: () => void }) {
  const { t } = useTranslation()
  const [messages, setMessages] = useState<ChatMessage[]>([])
  const [agentPanels, setAgentPanels] = useState<Map<string, AgentPanel>>(new Map())
  const [activeTab, setActiveTab] = useState<string>('main')
  const [input, setInput] = useState('')
  const [inputHistory, setInputHistory] = useState<string[]>([])
  const historyIdxRef = useRef(-1)
  const [isStreaming, setIsStreaming] = useState(false)
  const [thinking, setThinking] = useState(false)
  const [currentActivity, setCurrentActivity] = useState<string | null>(null)
  const [historyLoading, setHistoryLoading] = useState(false)
  const [agentElapsed, setAgentElapsed] = useState(0)
  const [statusBar, setStatusBar] = useState<StatusBarState>({
    vendor: '', model: '', mode: 'auto', effort: 'auto', contextUsed: 0, contextTotal: 0, usagePercent: 0, compactRemainingPercent: 0, inputTokens: 0, outputTokens: 0, cacheRead: 0, cacheWrite: 0, cacheHit: 0, pricingType: '', planLabel: '', status: 'ready',
  })
  const [modelPickerOpen, setModelPickerOpen] = useState(false)
  const [availableModels, setAvailableModels] = useState<string[]>([])
  const [teamBoard, setTeamBoard] = useState<TeamBoardSnapshot[]>([])
  const [teamBoardOpen, setTeamBoardOpen] = useState(false)
  const teamBoardDismissedRef = useRef(false)
  const windowFocusedRef = useRef(true)
  const titleFlashRef = useRef<{ interval: ReturnType<typeof setInterval> | null; origTitle: string }>({ interval: null, origTitle: '' })

  useEffect(() => {
    const origTitle = document.title
    titleFlashRef.current.origTitle = origTitle

    const handleFocus = () => {
      windowFocusedRef.current = true
      if (titleFlashRef.current.interval) {
        clearInterval(titleFlashRef.current.interval)
        titleFlashRef.current.interval = null
        document.title = titleFlashRef.current.origTitle
      }
      if (/^\(\d+\) /.test(document.title)) {
        document.title = titleFlashRef.current.origTitle
      }
    }
    const handleBlur = () => {
      windowFocusedRef.current = false
    }
    window.addEventListener('focus', handleFocus)
    window.addEventListener('blur', handleBlur)
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'visible') handleFocus()
    })
    return () => {
      window.removeEventListener('focus', handleFocus)
      window.removeEventListener('blur', handleBlur)
      if (titleFlashRef.current.interval) clearInterval(titleFlashRef.current.interval)
    }
  }, [])

  const notifyTaskDone = useCallback(() => {
    if (windowFocusedRef.current) return
    if (titleFlashRef.current.interval) return
    const orig = titleFlashRef.current.origTitle || 'ggcode'
    let toggle = false
    titleFlashRef.current.interval = setInterval(() => {
      toggle = !toggle
      document.title = toggle ? '✅ Response Ready — ggcode' : orig
    }, 1000)
  }, [])

  useEffect(() => {
    if (!thinking && !isStreaming) {
      setAgentElapsed(0)
      return
    }
    const start = Date.now()
    const interval = setInterval(() => {
      setAgentElapsed(Math.floor((Date.now() - start) / 1000))
    }, 1000)
    return () => clearInterval(interval)
  }, [thinking, isStreaming])

  const [searchOpen, setSearchOpen] = useState(false)
  const [searchQuery, setSearchQuery] = useState('')
  const [searchMatchIdx, setSearchMatchIdx] = useState(0)
  const searchInputRef = useRef<HTMLInputElement>(null)

  const [slashOpen, setSlashOpen] = useState(false)
  const [slashIdx, setSlashIdx] = useState(0)
  const slashListRef = useRef<HTMLDivElement>(null)
  // Declared BEFORE slashFiltered: the useMemo callback runs synchronously at
  // its call site, so a ref declared further down the component body is still
  // in its temporal dead zone there (typing "/" then threw ReferenceError and
  // unmounted the whole tree). Keep this above every render-time reader.
  const inputRef = useRef<HTMLTextAreaElement>(null)

  const slashFiltered = useMemo(() => {
    const trimmed = input.trimStart()
    if (!trimmed.startsWith('/')) return []
    const beforeCursor = input.slice(0, inputRef.current?.selectionStart ?? input.length)
    const lineStart = beforeCursor.lastIndexOf('\n') + 1
    const linePrefix = beforeCursor.slice(lineStart)
    if (!linePrefix.startsWith('/')) return []
    if (linePrefix.includes(' ')) return []
    const query = linePrefix.toLowerCase()
    return SLASH_COMMANDS.filter(c => c.cmd.startsWith(query))
  }, [input])

  useEffect(() => {
    if (slashFiltered.length > 0 && !slashOpen) {
      setSlashOpen(true)
      setSlashIdx(0)
    } else if (slashFiltered.length === 0 && slashOpen) {
      setSlashOpen(false)
    }
  }, [slashFiltered, slashOpen])

  const [selfNick, setSelfNick] = useState('')
  const [selfRole, setSelfRole] = useState('')
  const [selfTeam, setSelfTeam] = useState('')
  const [identityOpen, setIdentityOpen] = useState(false)
  const [editNick, setEditNick] = useState('')
  const [editRole, setEditRole] = useState('')
  const [editTeam, setEditTeam] = useState('')

  useEffect(() => {
    let mounted = true
    const refresh = async () => {
      try {
        const s = await App.LanChatSelf() as any
        if (mounted && s) {
          setSelfNick(s.human_nick || '')
          setSelfRole(s.role || '')
          setSelfTeam(s.team || '')
        }
      } catch {}
    }
    refresh()
    const off = EventsOn('lanchat:identity_updated', refresh)
    return () => { mounted = false; off() }
  }, [])

  const refreshTeamBoard = useCallback(async () => {
    try {
      const getter = (App as unknown as { GetTeamBoard?: () => Promise<TeamBoardSnapshot[]> }).GetTeamBoard
      if (!getter) return
      const board = await getter()
      const teams = board || []
      setTeamBoard(teams)
      if (teams.length > 0 && !teamBoardDismissedRef.current) {
        setTeamBoardOpen(true)
      }
    } catch {
    }
  }, [])

  const closeTeamBoard = useCallback(() => {
    teamBoardDismissedRef.current = true
    setTeamBoardOpen(false)
  }, [])

  const openTeamBoard = useCallback(() => {
    teamBoardDismissedRef.current = false
    setTeamBoardOpen(true)
    void refreshTeamBoard()
  }, [refreshTeamBoard])

  const selectTeammatePanel = useCallback((teammateID: string) => {
    if (agentPanels.has(teammateID)) {
      setActiveTab(teammateID)
    }
  }, [agentPanels])

  const updateAgentPanel = useCallback((agentID: string, updater: (panel: AgentPanel) => AgentPanel) => {
    setAgentPanels(prev => {
      const next = new Map(prev)
      const panel = next.get(agentID)
      if (panel) {
        next.set(agentID, updater(panel))
      }
      return next
    })
  }, [])

  const ensureAgentPanel = useCallback((agentID: string, name: string, kind: 'subagent' | 'teammate') => {
    setAgentPanels(prev => {
      if (prev.has(agentID)) return prev
      const next = new Map(prev)
      next.set(agentID, { id: agentID, name, kind, status: 'running', task: '', messages: [], reasoningBuf: '' })
      return next
    })
  }, [])

  const removeAgentPanel = useCallback((agentID: string) => {
    setAgentPanels(prev => {
      const next = new Map(prev)
      next.delete(agentID)
      return next
    })
    setActiveTab(prev => prev === agentID ? 'main' : prev)
  }, [])

  const messagesRef = useRef<ChatMessage[]>([])

  const loadedSessionRef = useRef<string | undefined>(undefined)

  useEffect(() => {
    if (!sessionId) {
      if (sessionId === '' && loadedSessionRef.current !== undefined && !runActiveRef.current) {
        loadedSessionRef.current = undefined
        setMessages([])
        messagesRef.current = []
        setThinking(false)
      }
      App.GetCurrentSessionID().then((id: any) => {
        if (typeof id === 'string' && id) {
        }
      }).catch(() => {})
      return
    }

    if (sessionId === loadedSessionRef.current) return
    loadedSessionRef.current = sessionId

    if (runActiveRef.current) return

    setMessages([])
    messagesRef.current = []
    setThinking(false)
    setHistoryLoading(true)
    let cancelled = false
    App.GetSessionHistory().then((history: any[]) => {
      if (cancelled || runActiveRef.current) { setHistoryLoading(false); return }
      if (!history || history.length === 0) {
        setHistoryLoading(false)
        return
      }
      autoScrollByTabRef.current.main = true
      const MAX_INITIAL = 50
      const trimmed = history.length > MAX_INITIAL ? history.slice(-MAX_INITIAL) : history
      const loaded = materializeHistory(trimmed, messagesRef.current)
      if (cancelled || runActiveRef.current) { setHistoryLoading(false); return }
      messagesRef.current = loaded
      setMessages(loaded)
      setHistoryLoading(false)
      // Restore the scroll position saved for this session (D24): the pending
      // ref is consumed by the effect below once the history has rendered.
      scrollRestorePendingRef.current = sessionId
    }).catch(() => { setHistoryLoading(false) })
    return () => { cancelled = true }
  }, [sessionId])

  // #5308: 草稿归属守卫——切换会话后的首次保存运行必须跳过，
  // 否则同次 commit 内 A 先以旧闭包 input 覆写新会话的 draft 键
  const draftSessionRef = useRef<string | undefined>(undefined)
  useEffect(() => {
    if (!sessionId || !input) return
    if (draftSessionRef.current !== sessionId) {
      // 刚切换进来：input 还是旧会话残留，不得写入 draft:<新会话>
      draftSessionRef.current = sessionId
      return
    }
    try { sessionStorage.setItem(`draft:${sessionId}`, input) } catch {}
  }, [input, sessionId])
  useEffect(() => {
    if (!sessionId) { setInput(''); return }
    try {
      const draft = sessionStorage.getItem(`draft:${sessionId}`)
      setInput(draft ?? '')
    } catch { setInput('') }
    // #5308: 恢复完成后草稿归属即本会话，此后保存正常守门
    draftSessionRef.current = sessionId
  }, [sessionId])

  useEffect(() => {
    const sid = scrollRestorePendingRef.current
    if (!sid) return
    scrollRestorePendingRef.current = null
    try {
      const saved = sessionStorage.getItem(`scroll:${sid}`)
      if (saved !== null && scrollContainerRef.current) {
        const scrollTop = parseInt(saved, 10)
        if (!isNaN(scrollTop)) {
          requestAnimationFrame(() => {
            if (scrollContainerRef.current) {
              scrollContainerRef.current.scrollTop = scrollTop
              suppressNextScrollEventRef.current = true
            }
          })
        }
      }
    } catch {}
  }, [messages])

  const streamingMsgID = useRef<string | null>(null)
  const isStreamingRef = useRef(false)
  const runActiveRef = useRef(false)
  const runMetricsRef = useRef<{ startTime: number; toolCalls: number; errors: number; fileEdits: number; inputTokens: number; outputTokens: number }>({ startTime: 0, toolCalls: 0, errors: 0, fileEdits: 0, inputTokens: 0, outputTokens: 0 })

  useEffect(() => {
    isStreamingRef.current = isStreaming
  }, [isStreaming])

  const messagesEndRef = useRef<HTMLDivElement>(null)
  const scrollContainerRef = useRef<HTMLDivElement>(null)
  const autoScrollByTabRef = useRef<Record<string, boolean>>({ main: true })
  const lastManualScrollAtByTabRef = useRef<Record<string, number>>({})
  const suppressNextScrollEventRef = useRef(false)
  const scrollRestorePendingRef = useRef<string | null>(null)
  const [showScrollBtn, setShowScrollBtn] = useState(false)
  const [unreadCount, setUnreadCount] = useState(0)
  const [contextBannerDismissed, setContextBannerDismissed] = useState(false)
  useEffect(() => {
    const delta = messages.length - prevMsgCountRef.current
    if (delta > 0 && showScrollBtn) {
      setUnreadCount(c => c + delta)
    }
    prevMsgCountRef.current = messages.length
  }, [messages, showScrollBtn])

  useEffect(() => { if (!showScrollBtn) setUnreadCount(0) }, [showScrollBtn])
  useEffect(() => { if (statusBar.usagePercent < 80) setContextBannerDismissed(false) }, [statusBar.usagePercent])
  const [isDragOver, setIsDragOver] = useState(false)
  const dragCounterRef = useRef(0)

  useEffect(() => {
    const offFileDrop = EventsOn('file:drop', (data: { paths: string[] }) => {
      if (!data?.paths || data.paths.length === 0) return
      const pathRefs = data.paths.map((p: string) => `\`${p}\``).join('\n')
      setInput(prev => {
        const sep = prev && !prev.endsWith('\n') ? '\n' : ''
        return `${prev}${sep}${pathRefs}\n`
      })
      requestAnimationFrame(() => inputRef.current?.focus())
    })
    return () => { offFileDrop() }
  }, [])

  useEffect(() => {
    const offTrayNew = EventsOn('tray:new-session', () => {
      if (onNewSession) onNewSession()
    })
    return () => { offTrayNew() }
  }, [onNewSession])

  const scrollRafRef = useRef<number | null>(null)
  const scrollSaveTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const programmaticScrollRef = useRef(false)
  const prevMsgCountRef = useRef(0)

  const doScrollToBottom = useCallback(() => {
    if (scrollRafRef.current !== null) return
    scrollRafRef.current = requestAnimationFrame(() => {
      scrollRafRef.current = null
      const c = scrollContainerRef.current
      if (c) {
        programmaticScrollRef.current = true
        c.scrollTop = c.scrollHeight
      }
    })
  }, [])

  const lastMsgSigRef = useRef('')
  const lastScrollTimeRef = useRef(0)
  useEffect(() => {
    const last = messages[messages.length - 1]
    const sig = `${messages.length}:${last?.id ?? ''}:${last?.content?.length ?? 0}`
    const changed = sig !== lastMsgSigRef.current
    lastMsgSigRef.current = sig

    if (changed && getTabAutoScroll(autoScrollByTabRef.current, activeTab)) {
      const now = Date.now()
      if (now - lastScrollTimeRef.current >= 80) {
        lastScrollTimeRef.current = now
        doScrollToBottom()
      }
    }
  }, [messages, activeTab, doScrollToBottom])

  useEffect(() => {
    return () => {
      if (scrollRafRef.current !== null) {
        cancelAnimationFrame(scrollRafRef.current)
        scrollRafRef.current = null
      }
    }
  }, [])

  useEffect(() => {
    messagesRef.current = messages
  }, [messages])

  // D10: the former 10 s "re-arm auto-scroll and yank to bottom" timer is gone.
  // It interrupted users who were reading earlier messages during a run;
  // follow is re-enabled only when the user scrolls back near the bottom
  // (onScroll) or presses the jump button.

  useEffect(() => {
    const blocks = document.querySelectorAll('.mermaid-src:not([data-done]):not([data-fail])')
    if (blocks.length === 0) return
    let cancelled = false;
    (async () => {
      const mermaid = (await import('mermaid')).default
      // D7: keyed on `messages` so streamed diagrams render once their closing
      // fence arrives, and follow the active theme instead of assuming dark.
      mermaid.initialize({ startOnLoad: false, theme: document.documentElement.classList.contains('dark') ? 'dark' : 'default', securityLevel: 'loose' })
      for (const block of Array.from(blocks)) {
        if (cancelled) break
        const code = block.querySelector('code')
        const src = code?.textContent || ''
        if (!src.trim()) continue
        try {
          const id = `mermaid-svg-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`
          const { svg } = await mermaid.render(id, src)
          block.setAttribute('data-done', '1')
          const wrapper = document.createElement('div')
          wrapper.className = 'mermaid-rendered'
          wrapper.innerHTML = svg
          block.replaceWith(wrapper)
        } catch (e: any) {
          const msg = String(e?.message || e || '')
          if (msg.includes('Parse error') || msg.includes('Lexical error') || msg.includes('unexpected')) {
            block.setAttribute('data-fail', '1')
          } else {
            block.setAttribute('data-done', '1')
          }
        }
      }
    })()
    return () => { cancelled = true }
  }, [sessionId, messages])

  // D13: text/reasoning deltas are coalesced by useStreamBuffer (>=30ms, one
  // setMessages per flush) instead of one state update + markdown re-parse per
  // network delta. Every other event flushes first so tool calls stay ordered
  // after the text that preceded them.
  const { buffer: bufferStream, flush: flushStream } = useStreamBuffer(useCallback((chunks: BufferedChunk[]) => {
    setCurrentActivity('Writing response...')
    setMessages(prev => {
      const result = appendBufferedChunks(prev, streamingMsgID.current, chunks, nextID)
      streamingMsgID.current = result.streamingMessageID
      return result.messages
    })
  }, []), true)

  const handleStreamEvent = useCallback((evt: StreamEvent) => {
      const raw = evt.data

      if (evt.type !== 'text' && evt.type !== 'reasoning') flushStream()

      switch (evt.type) {
        case 'text': {
          const p = parseJSON<{ content: string; message_id?: string }>(raw)
          if (!p || !p.content) break
          setCurrentActivity('Writing response...')
          bufferStream({ type: 'text', content: p.content, messageID: p.message_id })
          break
        }
        case 'reasoning': {
          const p = parseJSON<{ content: string; message_id?: string }>(raw)
          if (!p || !p.content) break
          bufferStream({ type: 'reasoning', content: p.content, messageID: p.message_id })
          break
        }
        case 'reasoning_done': {
          const doneTime = Date.now()
          setMessages(prev => prev.map(m =>
            m.role === 'reasoning' && m.streaming
              ? { ...m, streaming: false, reasoningDuration: Math.max(1, Math.round((doneTime - m.timestamp) / 1000)) }
              : m
          ))
          break
        }
        case 'tool_call_done': {
          const p = parseJSON<{ id?: string; toolID?: string; tool_id?: string; name: string; arguments?: string; displayName?: string; detail?: string }>(raw)
          const toolID = p?.toolID || p?.tool_id || p?.id
          if (!p?.name || !toolID) break

          if (p.name === 'exit_plan_mode') {
            const planArgs = parseJSON<{ plan: string }>(p.arguments || '{}')
            if (planArgs?.plan) {
              setMessages(prev => appendAndTrim(prev, {
                id: nextID(), role: 'assistant' as const,
                content: planArgs.plan, streaming: false,
                timestamp: Date.now(),
              }))
            }
            break
          }

          if (p.name === 'enter_plan_mode') {
            setMessages(prev => appendAndTrim(prev, {
              id: nextID(), role: 'assistant' as const,
              content: 'Entering plan mode...', streaming: false,
              timestamp: Date.now(),
            }))
            break
          }

          runMetricsRef.current.toolCalls++
          setCurrentActivity(getActivityLabel(p.name, t as (key: string) => string))
          if (p.name === 'edit_file' || p.name === 'write_file' || p.name === 'multi_edit_file' || p.name === 'multi_file_write' || p.name === 'multi_file_edit') {
            runMetricsRef.current.fileEdits++
          }

          setMessages(prev => {
            const exists = prev.some(m => m.role === 'tool' && m.toolID === toolID)
            if (exists) return prev
            const doneAt = Date.now()
            const msgs = prev.map(m =>
              m.streaming && m.role !== 'tool'
                ? { ...m, streaming: false, responseDuration: m.timestamp ? Math.max(1, Math.round((doneAt - m.timestamp) / 1000)) : undefined }
                : m
            )
            msgs.push({
              id: nextID(), role: 'tool' as const,
              content: '', toolName: p.name, toolID,
              toolArgs: p.arguments, toolDisplayName: p.displayName,
              toolDetail: p.detail, streaming: true,
              timestamp: Date.now(),
            })
            return msgs
          })
          break
        }
        case 'tool_result': {
          const p = parseJSON<{ id?: string; toolID?: string; tool_id?: string; result?: string; isError?: boolean; displayName?: string; detail?: string }>(raw)
          const toolID = p?.toolID || p?.tool_id || p?.id
          if (!toolID) break
          if (p.isError) runMetricsRef.current.errors++
          setMessages(prev => prev.map(m =>
            m.role === 'tool' && m.toolID === toolID
              ? { ...m, content: p.result || '', isError: !!p.isError, toolDisplayName: p.displayName || m.toolDisplayName, toolDetail: p.detail || m.toolDetail, streaming: false, toolDurationSec: m.timestamp ? Math.max(1, Math.round((Date.now() - m.timestamp) / 1000)) : undefined }
              : m
          ))
          break
        }
        case 'done': {
          const p = parseJSON<{ message_id?: string }>(raw)
          setThinking(false)
          setCurrentActivity(null)
          streamingMsgID.current = null
          setMessages(prev => finishAssistantMessage(prev, p?.message_id))
          break
        }
        case 'error': {
          const p = parseJSON<{ message: string }>(raw)
          setMessages(prev => appendAndTrim(prev, {
            id: nextID(), role: 'error' as const,
            content: p?.message || 'Error', timestamp: Date.now(),
          }))
          break
        }
        case 'user_message': {
          const p = parseJSON<{ text: string; source: string }>(raw)
          if (p?.text) {
            streamingMsgID.current = null
            let displayContent = p.text
            let lanchatFrom: string | undefined
            const parsed = parseLanChatContent(p.text)
            if (parsed) {
              displayContent = parsed.content
              lanchatFrom = parsed.from
            }
            setMessages(prev => appendUserMessage(prev, {
              id: nextID(), role: 'user' as const,
              content: displayContent,
              timestamp: Date.now(),
              ...(lanchatFrom ? { source: 'lanchat', lanchatFrom } : p.source ? { source: p.source } : {}),
            }))
            if (p.source && p.source !== 'desktop') {
              runActiveRef.current = true
              runMetricsRef.current = { startTime: Date.now(), toolCalls: 0, errors: 0, fileEdits: 0, inputTokens: 0, outputTokens: 0 }
              setIsStreaming(true)
              setThinking(true)
              setCurrentActivity(null)
              setStatusBar(s => ({ ...s, status: 'working' }))
            }
          }
          break
        }
        case 'system': {
          const p = parseJSON<{ text: string }>(raw)
          if (!p?.text) break
          setMessages(prev => appendAndTrim(prev, {
            id: nextID(), role: 'system' as ChatRole,
            content: p.text,
            timestamp: Date.now(),
          }))
          break
        }
        case 'run_done': {
          setIsStreaming(false)
          runActiveRef.current = false
          setThinking(false)
          setCurrentActivity(null)
          streamingMsgID.current = null
          setStatusBar(s => ({ ...s, status: 'idle' }))
          notifyTaskDone()
          setMessages(prev => finishAssistantRun(prev))
          const rm = runMetricsRef.current
          const dur = rm.startTime ? Math.max(1, Math.round((Date.now() - rm.startTime) / 1000)) : 0
          if (dur >= 3 || rm.toolCalls > 0 || rm.errors > 0) {
            const totalTokens = rm.inputTokens + rm.outputTokens
            setMessages(prev => appendAndTrim(prev, {
              id: nextID(), role: 'system' as ChatRole, content: '', timestamp: Date.now(),
              runSummary: { durationSec: dur, toolCalls: rm.toolCalls, errors: rm.errors, inputTokens: rm.inputTokens || undefined, outputTokens: rm.outputTokens || undefined, filesEdited: rm.fileEdits || undefined },
            }))
            void totalTokens
          }
          setAgentPanels(prev => {
            const next = new Map<string, AgentPanel>()
            for (const [id, panel] of prev) {
              if (panel.status === 'running') {
                next.set(id, { ...panel, status: 'completed', messages: panel.messages.map(m => m.streaming ? { ...m, streaming: false } : m) })
              }
            }
            return next
          })
          break
        }
        case 'usage_update': {
          const p = parseJSON<any>(raw)
          if (p?.inputTokens != null) runMetricsRef.current.inputTokens = p.inputTokens
          if (p?.outputTokens != null) runMetricsRef.current.outputTokens = p.outputTokens
          setStatusBar(s => ({
            ...s,
            inputTokens: p?.inputTokens ?? s.inputTokens,
            outputTokens: p?.outputTokens ?? s.outputTokens,
            cacheRead: p?.cacheRead ?? s.cacheRead,
            cacheWrite: p?.cacheWrite ?? s.cacheWrite,
            cacheHit: p?.cacheHit ?? s.cacheHit,
            contextUsed: p?.contextUsed ?? s.contextUsed,
            contextTotal: p?.contextTotal ?? s.contextTotal,
            usagePercent: p?.usagePercent ?? s.usagePercent,
            compactRemainingPercent: p?.compactRemainingPercent ?? s.compactRemainingPercent,
            pricingType: p?.pricingType ?? s.pricingType,
            planLabel: p?.planLabel ?? s.planLabel,
          }))
          break
        }
        case 'swarm_board_updated': {
          void refreshTeamBoard()
          break
        }

        case 'subagent_text': {
          const p = parseJSON<{ agentID: string; title?: string; content: string }>(raw)
          if (!p) break
          ensureAgentPanel(p.agentID, p.title || p.agentID, 'subagent')
          updateAgentPanel(p.agentID, panel => {
            const msgs = [...panel.messages]
            const idx = msgs.findIndex(m => m.role === 'assistant' && m.streaming)
            if (idx >= 0) {
              msgs[idx] = { ...msgs[idx], content: msgs[idx].content + p.content }
            } else {
              msgs.push({ id: nextID(), role: 'assistant', content: p.content, streaming: true, timestamp: Date.now() })
            }
            return { ...panel, messages: msgs }
          })
          break
        }
        case 'subagent_reasoning': {
          const p = parseJSON<{ agentID: string; title?: string; content: string }>(raw)
          if (!p || p.content === '__redacted_thinking__' || !p.content) break
          ensureAgentPanel(p.agentID, p.title || p.agentID, 'subagent')
          updateAgentPanel(p.agentID, panel => {
            const msgs = [...panel.messages]
            const idx = msgs.findIndex(m => m.role === 'reasoning' && m.streaming)
            if (idx >= 0) {
              msgs[idx] = { ...msgs[idx], content: msgs[idx].content + p.content }
            } else {
              msgs.push({ id: nextID(), role: 'reasoning', content: p.content, streaming: true, timestamp: Date.now() })
            }
            return { ...panel, messages: msgs }
          })
          break
        }
        case 'subagent_tool_call': {
          const p = parseJSON<ToolCallPayload & { agentID: string; title?: string }>(raw)
          if (!p) break
          ensureAgentPanel(p.agentID, p.title || p.agentID, 'subagent')
          updateAgentPanel(p.agentID, panel => {
            const closeAt = Date.now()
            const msgs = panel.messages.map(m =>
              m.streaming && m.role !== 'tool'
                ? { ...m, streaming: false, responseDuration: m.timestamp ? Math.max(1, Math.round((closeAt - m.timestamp) / 1000)) : undefined }
                : m
            )
            msgs.push({
              id: nextID(), role: 'tool' as ChatRole, content: '',
              toolName: p.name, toolID: p.id, toolArgs: p.arguments,
              toolDisplayName: p.displayName, toolDetail: p.detail,
              streaming: true, timestamp: Date.now(),
            })
            return { ...panel, messages: msgs }
          })
          break
        }
        case 'subagent_tool_result': {
          const p = parseJSON<ToolResultPayload & { agentID: string; title?: string }>(raw)
          if (!p) break
          updateAgentPanel(p.agentID, panel => {
            const msgs = [...panel.messages]
            const idx = msgs.findIndex(m => m.role === 'tool' && m.toolID === p.id)
            if (idx >= 0) msgs[idx] = { ...msgs[idx], content: p.result, isError: p.isError, streaming: false }
            return { ...panel, messages: msgs }
          })
          break
        }

        case 'swarm_text': {
          const p = parseJSON<{ teammateID: string; teammateName: string; content: string }>(raw)
          if (!p) break
          ensureAgentPanel(p.teammateID, p.teammateName, 'teammate')
          updateAgentPanel(p.teammateID, panel => {
            const msgs = [...panel.messages]
            const idx = msgs.findIndex(m => m.role === 'assistant' && m.streaming)
            if (idx >= 0) {
              msgs[idx] = { ...msgs[idx], content: msgs[idx].content + p.content }
            } else {
              msgs.push({ id: nextID(), role: 'assistant', content: p.content, streaming: true, timestamp: Date.now() })
            }
            return { ...panel, messages: msgs }
          })
          break
        }
        case 'swarm_tool_call': {
          const p = parseJSON<ToolCallPayload & { teammateID: string; teammateName: string }>(raw)
          if (!p) break
          ensureAgentPanel(p.teammateID, p.teammateName, 'teammate')
          updateAgentPanel(p.teammateID, panel => {
            const closeAt = Date.now()
            const msgs = panel.messages.map(m =>
              m.streaming && m.role !== 'tool'
                ? { ...m, streaming: false, responseDuration: m.timestamp ? Math.max(1, Math.round((closeAt - m.timestamp) / 1000)) : undefined }
                : m
            )
            msgs.push({
              id: nextID(), role: 'tool' as ChatRole, content: '',
              toolName: p.name, toolID: p.id, toolArgs: p.arguments,
              toolDisplayName: p.displayName, toolDetail: p.detail,
              teammateName: p.teammateName, streaming: true, timestamp: Date.now(),
            })
            return { ...panel, messages: msgs }
          })
          break
        }
        case 'swarm_tool_result': {
          const p = parseJSON<ToolResultPayload & { teammateID: string; teammateName: string }>(raw)
          if (!p) break
          updateAgentPanel(p.teammateID, panel => {
            const msgs = [...panel.messages]
            const idx = msgs.findIndex(m => m.role === 'tool' && m.toolID === p.id)
            if (idx >= 0) msgs[idx] = { ...msgs[idx], content: p.result, isError: p.isError, streaming: false }
            return { ...panel, messages: msgs }
          })
          break
        }
        case 'swarm_spawned': {
          const p = parseJSON<{ teammateID: string; teammateName: string; teamID: string }>(raw)
          if (!p) break
          ensureAgentPanel(p.teammateID, p.teammateName, 'teammate')
          setMessages(prev => appendAndTrim(prev, {
            id: nextID(), role: 'system' as ChatRole,
            content: `Teammate "${p.teammateName}" spawned`,
            timestamp: Date.now(),
          }))
          break
        }
        case 'swarm_idle': {
          const p = parseJSON<{ teammateID: string; teammateName: string; content: string }>(raw)
          if (!p) break
          updateAgentPanel(p.teammateID, panel => ({
            ...panel,
            status: p.content ? 'completed' : 'idle',
            messages: panel.messages.map(m => m.streaming ? { ...m, streaming: false } : m),
          }))
          break
        }
        case 'subagent_done': {
          const p = parseJSON<{ agentID: string; title: string; isError: boolean }>(raw)
          if (!p) break
          updateAgentPanel(p.agentID, panel => ({
            ...panel,
            status: p.isError ? 'failed' as const : 'completed' as const,
            messages: panel.messages.map(m => m.streaming ? { ...m, streaming: false } : m),
          }))
          break
        }
      }
    }, [ensureAgentPanel, refreshTeamBoard, updateAgentPanel, bufferStream, flushStream])

  useEffect(() => {
    const off = EventsOn('chat:stream', (evt: StreamEvent) => {
      if (!evt?.type) return
      try {
        handleStreamEvent(evt)
      } catch (err) {
        console.error('[chat] handle stream event failed', err, evt)
      }
    })
    return () => { off() }
  }, [handleStreamEvent])

  useEffect(() => {
    void refreshTeamBoard()
  }, [])

  useEffect(() => {
    async function load() {
      try {
        const info = await App.GetModelInfo() as Record<string, any> | null
        if (info) {
          setStatusBar(s => ({
            ...s,
            vendor: info.vendor ?? '',
            model: info.model ?? '',
            mode: info.mode ?? s.mode,
            effort: info.effort ?? s.effort,
            contextTotal: info.contextTotal ?? info.contextWindow ?? 0,
            contextUsed: info.contextUsed ?? s.contextUsed,
            usagePercent: info.usagePercent ?? s.usagePercent,
            compactRemainingPercent: info.compactRemainingPercent ?? s.compactRemainingPercent,
          }))
        }
      } catch {
      }
    }
    load()
  }, [sessionId])

  const [pastedImages, setPastedImages] = useState<PastedImageAttachment[]>([])

  const pastedImagesRef = useRef<PastedImageAttachment[]>([])
  // D12: attachments belong to the session they were pasted in. Without this
  // reset an image attached in session A was sent with session B's first message.
  useEffect(() => {
    if (pastedImagesRef.current.length > 0) setPastedImages([])
    pastedImagesRef.current = []
  }, [sessionId])
  useEffect(() => { pastedImagesRef.current = pastedImages }, [pastedImages])

  const markMessageDelivery = useCallback((id: string, deliveryStatus: ChatMessage['deliveryStatus']) => {
    setMessages(prev => prev.map(msg => msg.id === id ? { ...msg, deliveryStatus } : msg))
  }, [])

  const sendUserText = useCallback(async (text: string, existingID?: string, images: PastedImageAttachment[] = []) => {
    const messageID = existingID || nextID()
    if (!existingID) {
      const userMsg: ChatMessage = {
        id: messageID,
        role: 'user',
        content: text,
        images,
        timestamp: Date.now(),
        deliveryStatus: 'pending',
      }
      streamingMsgID.current = null
      setMessages(prev => appendUserMessage(prev, userMsg))
    } else {
      markMessageDelivery(messageID, 'pending')
    }

    const wasStreaming = isStreaming
    if (!wasStreaming) {
      runActiveRef.current = true
      runMetricsRef.current = { startTime: Date.now(), toolCalls: 0, errors: 0, fileEdits: 0, inputTokens: 0, outputTokens: 0 }
      setIsStreaming(true)
      setThinking(true)
      setCurrentActivity(null)
      setStatusBar(s => ({ ...s, status: 'working' }))
    }

    try {
      if (images.length > 0) {
        await App.SendMessageWithImages(text, images.map(img => ({
          mimeType: img.mimeType,
          data: img.data,
          name: img.name,
        })))
      } else {
        await App.SendMessage(text)
      }
      markMessageDelivery(messageID, 'sent')
    } catch (err: any) {
      const message = err?.message ?? String(err)
      markMessageDelivery(messageID, 'failed')
      showToast?.('error', `Failed to send message: ${message}`)
      if (!wasStreaming) {
        runActiveRef.current = false
        setIsStreaming(false)
        setThinking(false)
        setStatusBar(s => ({ ...s, status: 'error' }))
      }
      setMessages(prev => appendAndTrim(prev, {
        id: nextID(),
        role: 'error' as const,
        content: message,
        timestamp: Date.now(),
      }))
    }
  }, [isStreaming, markMessageDelivery, showToast])

  const [exported, setExported] = useState(false)
  const handleExportConversation = useCallback(() => {
    const lines = messages.filter(m => !m.toolName && m.content).map(m => {
      const role = m.role === 'user' ? '**User**' : m.agentID ? `**Agent (${m.agentID})**` : '**Assistant**'
      const ts = m.timestamp ? new Date(m.timestamp).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) : ''
      return `${role}${ts ? ` _${ts}_` : ''}\n\n${m.content}\n`
    })
    const text = lines.join('\n---\n\n')
    navigator.clipboard.writeText(text).then(() => {
      setExported(true)
      showToast?.('success', t('toast.copiedMessages', { count: lines.length }))
      setTimeout(() => setExported(false), 2000)
    }).catch(() => {
      showToast?.('error', t('toast.copyConversationFailed'))
    })
  }, [messages, showToast])

  const [downloaded, setDownloaded] = useState(false)
  const handleDownloadConversation = useCallback(() => {
    const lines = messages.filter(m => !m.toolName && m.content).map(m => {
      const role = m.role === 'user' ? '**User**' : m.agentID ? `**Agent (${m.agentID})**` : '**Assistant**'
      const ts = m.timestamp
        ? new Date(m.timestamp).toLocaleString([], { year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
        : ''
      return `${role}${ts ? ` _${ts}_` : ''}\n\n${m.content}\n`
    })
    const header = `# ggcode Conversation\n\nExported: ${new Date().toLocaleString()}\nMessages: ${lines.length}\n\n---\n\n`
    const text = header + lines.join('\n---\n\n')
    const blob = new Blob([text], { type: 'text/markdown;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    const now = new Date()
    const stamp = `${now.getFullYear()}${String(now.getMonth() + 1).padStart(2, '0')}${String(now.getDate()).padStart(2, '0')}-${String(now.getHours()).padStart(2, '0')}${String(now.getMinutes()).padStart(2, '0')}`
    a.download = `ggcode-conversation-${stamp}.md`
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
    URL.revokeObjectURL(url)
    setDownloaded(true)
    showToast?.('success', `Downloaded ${lines.length} messages as markdown`)
    setTimeout(() => setDownloaded(false), 2000)
  }, [messages, showToast])

  const handleSend = useCallback(async () => {
    const text = input.trim()
    if (!text && pastedImages.length === 0) return

    if (text) {
      setInputHistory(prev => {
        if (prev.length > 0 && prev[prev.length - 1] === text) return prev
        return [...prev.slice(-49), text]
      })
    }
    historyIdxRef.current = -1

    if (text === '/copy' || text === '/export') {
      setInput('')
      if (sessionId) { try { sessionStorage.removeItem(`draft:${sessionId}`) } catch {} }
      if (inputRef.current) { inputRef.current.style.height = 'auto' }
      if (text === '/copy') handleExportConversation()
      else handleDownloadConversation()
      return
    }

    const images = pastedImages
    setInput('')
    if (sessionId) { try { sessionStorage.removeItem(`draft:${sessionId}`) } catch {} }
    setPastedImages([])
    if (inputRef.current) {
      inputRef.current.style.height = 'auto'
    }
    await sendUserText(text || 'Please analyze this image.', undefined, images)
  }, [input, pastedImages, sendUserText, handleExportConversation, handleDownloadConversation, sessionId])

  const handleDragEnter = useCallback((e: React.DragEvent) => {
    if (!e.dataTransfer?.types?.includes('Files')) return
    e.preventDefault()
    dragCounterRef.current++
    setIsDragOver(true)
  }, [])

  const handleDragLeave = useCallback((e: React.DragEvent) => {
    e.preventDefault()
    dragCounterRef.current--
    if (dragCounterRef.current <= 0) {
      dragCounterRef.current = 0
      setIsDragOver(false)
    }
  }, [])

  const handleDragOver = useCallback((e: React.DragEvent) => {
    if (!e.dataTransfer?.types?.includes('Files')) return
    e.preventDefault()
    e.dataTransfer.dropEffect = 'copy'
  }, [])

  const fileInputRef = useRef<HTMLInputElement>(null)

  const handleFilePick = useCallback((e: React.ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(e.target.files || [])
    const imageFiles = files.filter(f => f.type.startsWith('image/'))
    e.target.value = ''
    if (imageFiles.length === 0) return
    void Promise.all(imageFiles.map(file => new Promise<PastedImageAttachment>((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => {
        const previewUrl = String(reader.result || '')
        const comma = previewUrl.indexOf(',')
        resolve({
          id: nextID(),
          mimeType: file.type || 'image/png',
          data: comma >= 0 ? previewUrl.slice(comma + 1) : previewUrl,
          previewUrl,
          name: file.name || 'attached-image',
        })
      }
      reader.onerror = () => reject(reader.error || new Error('Failed to read attached image'))
      reader.readAsDataURL(file)
    }))).then(images => {
      setPastedImages(prev => [...prev, ...images])
    }).catch(err => {
      showToast?.('error', err?.message || t('toast.imageProcessFailed'))
    })
  }, [showToast])

  const handleDrop = useCallback((e: React.DragEvent) => {
    e.preventDefault()
    dragCounterRef.current = 0
    setIsDragOver(false)
    const files = Array.from(e.dataTransfer?.files || [])
    const imageFiles = files.filter(f => f.type.startsWith('image/'))
    if (imageFiles.length === 0) return
    void Promise.all(imageFiles.map(file => new Promise<PastedImageAttachment>((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => {
        const previewUrl = String(reader.result || '')
        const comma = previewUrl.indexOf(',')
        resolve({
          id: nextID(),
          mimeType: file.type || 'image/png',
          data: comma >= 0 ? previewUrl.slice(comma + 1) : previewUrl,
          previewUrl,
          name: file.name || 'dropped-image',
        })
      }
      reader.onerror = () => reject(reader.error || new Error('Failed to read dropped image'))
      reader.readAsDataURL(file)
    }))).then(images => {
      setPastedImages(prev => [...prev, ...images])
    }).catch(err => {
      showToast?.('error', err?.message || t('toast.imageDropFailed'))
    })
  }, [showToast])

  const handlePaste = useCallback((e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    const items = Array.from(e.clipboardData?.items || [])
    const imageFiles = items
      .filter(item => item.kind === 'file' && item.type.startsWith('image/'))
      .map(item => item.getAsFile())
      .filter((file): file is File => !!file)
    if (imageFiles.length > 0) {
      e.preventDefault()
    void Promise.all(imageFiles.map(file => new Promise<PastedImageAttachment>((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => {
        const previewUrl = String(reader.result || '')
        const comma = previewUrl.indexOf(',')
        resolve({
          id: nextID(),
          mimeType: file.type || 'image/png',
          data: comma >= 0 ? previewUrl.slice(comma + 1) : previewUrl,
          previewUrl,
          name: file.name || 'pasted-image',
        })
      }
      reader.onerror = () => reject(reader.error || new Error('Failed to read pasted image'))
      reader.readAsDataURL(file)
    }))).then(images => {
      setPastedImages(prev => [...prev, ...images])
    }).catch(err => {
      showToast?.('error', err?.message || t('toast.imagePasteFailed'))
    })
      return
    }

    const text = e.clipboardData?.getData('text/plain') || ''
    if (text.trim().length < 10) return

    const detection = isLikelyCode(text)
    if (!detection.isCode) return

    e.preventDefault()
    const lang = detection.language || ''
    const needsLeadingNewline = input.length > 0 && !input.endsWith('\n')
    const fenced = `${needsLeadingNewline ? '\n' : ''}\`\`\`${lang}\n${text}\n\`\`\`\n`

    const textarea = inputRef.current
    if (textarea) {
      const start = textarea.selectionStart
      const end = textarea.selectionEnd
      const newValue = input.slice(0, start) + fenced + input.slice(end)
      setInput(newValue)
      requestAnimationFrame(() => {
        textarea.focus()
        const pos = start + fenced.length
        textarea.setSelectionRange(pos, pos)
      })
    } else {
      setInput(prev => prev + fenced)
    }

    showToast?.('info', `Code detected${detection.language ? ` (${detection.language})` : ''}, wrapped in code block`)
  }, [showToast, input])

  const handlePasteButton = useCallback(async () => {
    inputRef.current?.focus()

    try {
      if (document.queryCommandSupported?.('paste') && document.execCommand('paste')) {
        return
      }
    } catch {
    }

    try {
      const readClipboardAttachments = (window as any)?.go?.main?.App?.ReadClipboardAttachments
      if (typeof readClipboardAttachments === 'function') {
        const attachments = await App.ReadClipboardAttachments()
        if (attachments?.length) {
          const images = attachments.map(imageFromClipboardAttachment).filter((img): img is PastedImageAttachment => !!img)
          if (images.length > 0) {
            setPastedImages(prev => [...prev, ...images])
          }
          const textBlocks = attachments.filter(att => att.kind === 'text' && att.content).map(formatTextAttachment)
          if (textBlocks.length > 0) {
            setInput(prev => `${prev}${textBlocks.join('')}`)
          }
          const unsupported = attachments.filter(att => att.kind !== 'text' && att.kind !== 'image')
          if (unsupported.length > 0) {
            showToast?.('info', unsupported.map(att => `${att.name}: ${att.error || 'unsupported file'}`).join('\n'))
          }
          if (images.length > 0 || textBlocks.length > 0 || unsupported.length > 0) {
            return
          }
        }
      }

      const readClipboardImage = (window as any)?.go?.main?.App?.ReadClipboardImage
      if (typeof readClipboardImage === 'function') {
        const image = await App.ReadClipboardImage()
        if (image?.data) {
          setPastedImages(prev => [...prev, {
            id: nextID(),
            mimeType: image.mimeType || 'image/png',
            data: image.data,
            previewUrl: `data:${image.mimeType || 'image/png'};base64,${image.data}`,
            name: image.name || 'clipboard-image',
          }])
          return
        }
      }

      const text = await ClipboardGetText()
      if (text) {
        setInput(prev => prev ? `${prev}${text}` : text)
        return
      }
      showToast?.('info', t('toast.clipboardEmpty'))
    } catch (err: any) {
      showToast?.('error', err?.message || t('toast.clipboardPasteFailed'))
    }
  }, [showToast])

  const handleRetrySend = useCallback((id: string, text: string, images?: PastedImageAttachment[]) => {
    void sendUserText(text, id, images || [])
  }, [sendUserText])

  const handleEditMessage = useCallback((text: string) => {
    setInput(text)
    requestAnimationFrame(() => {
      const el = inputRef.current
      if (el) {
        el.focus()
        el.setSelectionRange(text.length, text.length)
        el.style.height = 'auto'
        el.style.height = Math.min(el.scrollHeight, 200) + 'px'
      }
    })
  }, [])

  // D27: cancel must not depend on a `run_done` event arriving. Reset the
  // streaming state locally, close open streams and append a system row; a
  // late `run_done` is harmless (state is already idle).
  const handleCancel = useCallback(() => {
    try {
      App.CancelMessage()
    } catch {  }
    flushStream()
    setIsStreaming(false)
    runActiveRef.current = false
    setThinking(false)
    setCurrentActivity(null)
    streamingMsgID.current = null
    setStatusBar(s => ({ ...s, status: 'idle' }))
    setMessages(prev => appendAndTrim(finishAssistantRun(prev), {
      id: nextID(), role: 'system' as ChatRole, content: t('chat.cancelled'), timestamp: Date.now(),
    }))
  }, [flushStream, t])

  const cycleReasoningEffort = useCallback(async () => {
    try {
      const result = await App.CycleReasoningEffort() as Record<string, any>
      if (result?.supported) {
        setStatusBar(s => ({ ...s, effort: result.effort ?? 'auto' }))
      } else {
        showToast?.('info', t('toast.reasoningNotSupported'))
      }
    } catch (err: any) {
      showToast?.('error', err?.message || t('toast.reasoningSwitchFailed', { error: '' }))
    }
  }, [showToast])

  const handleKeyDown = useCallback((e: React.KeyboardEvent) => {
    // D1: Enter/Escape during IME composition (Pinyin candidates, etc.) must
    // keep their IME meaning - never send or cancel the run.
    if (e.nativeEvent?.isComposing || e.keyCode === 229) return
    if (slashOpen && slashFiltered.length > 0) {
      if (e.key === 'ArrowDown') {
        e.preventDefault()
        setSlashIdx(i => (i + 1) % slashFiltered.length)
        return
      }
      if (e.key === 'ArrowUp') {
        e.preventDefault()
        setSlashIdx(i => (i - 1 + slashFiltered.length) % slashFiltered.length)
        return
      }
      if (e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey)) {
        e.preventDefault()
        const sel = slashFiltered[slashIdx]
        if (sel) {
          setInput(prev => sel.cmd + ' ')
          setSlashOpen(false)
        }
        return
      }
      if (e.key === 'Escape') {
        e.preventDefault()
        setSlashOpen(false)
        return
      }
    }
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'g') {
      e.preventDefault()
      void cycleReasoningEffort()
      return
    }
    if (!slashOpen && inputHistory.length > 0) {
      const el = e.currentTarget as HTMLTextAreaElement
      const atStart = el.selectionStart === 0 && el.selectionEnd === 0
      const atEnd = el.selectionStart === input.length && el.selectionEnd === input.length
      if (e.key === 'ArrowUp' && atStart) {
        e.preventDefault()
        if (historyIdxRef.current === -1) {
          historyIdxRef.current = inputHistory.length - 1
        } else if (historyIdxRef.current > 0) {
          historyIdxRef.current--
        }
        const h = inputHistory[historyIdxRef.current]
        setInput(h)
        requestAnimationFrame(() => {
          if (inputRef.current) {
            inputRef.current.style.height = 'auto'
            inputRef.current.style.height = Math.min(inputRef.current.scrollHeight, 200) + 'px'
            inputRef.current.setSelectionRange(h.length, h.length)
          }
        })
        return
      }
      if (e.key === 'ArrowDown' && atEnd && historyIdxRef.current !== -1) {
        e.preventDefault()
        if (historyIdxRef.current < inputHistory.length - 1) {
          historyIdxRef.current++
          const h = inputHistory[historyIdxRef.current]
          setInput(h)
          requestAnimationFrame(() => {
            if (inputRef.current) {
              inputRef.current.style.height = 'auto'
              inputRef.current.style.height = Math.min(inputRef.current.scrollHeight, 200) + 'px'
              inputRef.current.setSelectionRange(h.length, h.length)
            }
          })
        } else {
          historyIdxRef.current = -1
          setInput('')
          if (inputRef.current) { inputRef.current.style.height = 'auto' }
        }
        return
      }
    }
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault()
      handleSend()
    }
  }, [cycleReasoningEffort, handleSend, slashOpen, slashFiltered, slashIdx, inputHistory, input])

  const searchMatches = useMemo(() => {
    if (!searchQuery.trim()) return [] as number[]
    const q = searchQuery.toLowerCase()
    return messages
      .map((msg, i) => ({ idx: i, content: msg.content }))
      .filter(m => m.content.toLowerCase().includes(q))
      .map(m => m.idx)
  }, [messages, searchQuery])

  const searchMatchIds = useMemo(() => {
    if (!searchQuery.trim()) return new Set<string>()
    return new Set(searchMatches.map(idx => messages[idx]?.id).filter(Boolean) as string[])
  }, [searchMatches, messages, searchQuery])

  const activeSearchMatchId = useMemo(() => {
    if (searchMatches.length === 0) return null
    const idx = searchMatches[Math.min(searchMatchIdx, searchMatches.length - 1)]
    return messages[idx]?.id ?? null
  }, [searchMatches, searchMatchIdx, messages])

  useEffect(() => { setSearchMatchIdx(0) }, [searchQuery])

  useEffect(() => {
    if (searchOpen) {
      searchInputRef.current?.focus()
      searchInputRef.current?.select()
    }
  }, [searchOpen])

  useEffect(() => {
    const off = EventsOn('notification', (n: { title: string; body: string; count?: string }) => {
      const c = parseInt(n?.count || '0', 10)
      if (Number.isFinite(c) && c > 0 && !windowFocusedRef.current) {
        const orig = titleFlashRef.current.origTitle || 'GGCode'
        if (!document.title.startsWith('(')) document.title = `(${c}) ${orig}`
      }
    })
    return () => { off() }
  }, [])
  const [deliveryWarn, setDeliveryWarn] = useState<string | null>(null)
  useEffect(() => {
    const off = EventsOn('notification:delivery-failed', (d: { platform?: string; error?: string; hint?: string }) => {
      const parts = [d?.platform, d?.error].filter(Boolean).join(': ')
      setDeliveryWarn(parts || 'notification delivery failed')
      window.setTimeout(() => setDeliveryWarn(null), 8000)
    })
    return () => { off() }
  }, [])
  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      if (e.isComposing || e.keyCode === 229) return
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'f') {
        e.preventDefault()
        e.stopPropagation()
        setSearchOpen(prev => !prev)
        return
      }
      if ((e.metaKey || e.ctrlKey) && e.shiftKey && e.key === 'ArrowDown') {
        e.preventDefault()
        const c = scrollContainerRef.current
        if (c) c.scrollTo({ top: c.scrollHeight, behavior: prefersReducedMotion() ? 'auto' : 'smooth' })
        return
      }
      if ((e.metaKey || e.ctrlKey) && e.shiftKey && e.key === 'ArrowUp') {
        e.preventDefault()
        const c = scrollContainerRef.current
        if (c) c.scrollTo({ top: 0, behavior: prefersReducedMotion() ? 'auto' : 'smooth' })
        return
      }
      // A modal dialog (tool approval, ask-user questionnaire) owns Escape:
      // the approval advertises "Esc deny", and a questionnaire is cancelled
      // only explicitly - neither may cancel the run behind it.
      const modalOpen = !!document.querySelector('[role="dialog"][aria-modal="true"]')
      if (e.key === 'Escape' && searchOpen && !modalOpen) {
        e.preventDefault()
        setSearchOpen(false)
        return
      }
      if (e.key === 'Escape' && runActiveRef.current && !slashOpen && !modalOpen) {
        e.preventDefault()
        handleCancel()
      }
    }
    document.addEventListener('keydown', handler, true)
    return () => document.removeEventListener('keydown', handler, true)
  }, [searchOpen, slashOpen, handleCancel])

  useEffect(() => {
    if (!searchOpen || searchMatches.length === 0) return
    const idx = searchMatches[Math.min(searchMatchIdx, searchMatches.length - 1)]
    if (idx === undefined) return
    // D26: scroll only when the active match changes, not on every streaming tick.
    const msgId = messagesRef.current[idx]?.id
    if (!msgId) return
    const el = document.querySelector(`[data-msg-id="${msgId}"]`)
    if (el) {
      el.scrollIntoView({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: 'center' })
    }
  }, [searchMatchIdx, searchMatches.length, searchOpen])

  const searchNext = useCallback(() => {
    if (searchMatches.length === 0) return
    setSearchMatchIdx(prev => (prev + 1) % searchMatches.length)
  }, [searchMatches.length])

  const searchPrev = useCallback(() => {
    if (searchMatches.length === 0) return
    setSearchMatchIdx(prev => (prev - 1 + searchMatches.length) % searchMatches.length)
  }, [searchMatches.length])

  const statusLabel = statusBar.status === 'working' ? (thinking ? 'Thinking...' : 'Working...')
    : statusBar.status === 'error' ? 'Error'
    : isStreaming ? 'Working...'
    : 'Ready'

  const openModelPicker = async () => {
    try {
      const models = await App.GetAvailableModels()
      if (models && models.length > 0) {
        setAvailableModels(models)
        setModelPickerOpen(true)
      }
    } catch {}
  }
  const selectModel = async (model: string) => {
    setModelPickerOpen(false)
    try {
      await App.SwitchModel(model)
      setStatusBar(s => ({ ...s, model }))
    } catch {}
  }
  useEffect(() => {
    if (!modelPickerOpen) return
    const handler = (e: MouseEvent) => { setModelPickerOpen(false) }
    document.addEventListener('click', handler)
    return () => document.removeEventListener('click', handler)
  }, [modelPickerOpen])
  const shortModel = statusBar.model.split('/').pop() || statusBar.model
  const workspaceLabel = workspace || 'Workspace'
  const modeOptions = ['supervised', 'bypass'] as const
  const cycleMode = async () => {
    const idx = modeOptions.indexOf(statusBar.mode as any)
    const next = modeOptions[idx >= 0 ? (idx + 1) % modeOptions.length : 0]
    try {
      await App.SetPermissionMode(next)
      setStatusBar(s => ({ ...s, mode: next }))
    } catch {}
  }
  const selectWorkspace = async () => {
    try {
      const dir = await App.SelectWorkspace()
      if (dir) {
        onWorkspaceSelected?.(dir)
      }
    } catch {}
  }

  const effortValue = (statusBar.effort || 'auto').toLowerCase()
  const effortTone = effortValue === 'high'
    ? { background: 'rgba(239, 68, 68, 0.12)', border: 'rgba(239, 68, 68, 0.28)', color: 'rgb(248, 113, 113)' }
    : effortValue === 'medium'
      ? { background: 'rgba(234, 179, 8, 0.12)', border: 'rgba(234, 179, 8, 0.28)', color: 'rgb(250, 204, 21)' }
      : effortValue === 'low'
        ? { background: 'rgba(59, 130, 246, 0.11)', border: 'rgba(59, 130, 246, 0.26)', color: 'rgb(96, 165, 250)' }
        : { background: 'var(--color-card)', border: 'var(--color-border)', color: 'var(--text-secondary)' }

  return (
    <div style={{ display: 'flex', height: '100%', minWidth: 0 }}>
      {}
      {deliveryWarn && (
        <div style={{ position: 'fixed', bottom: '1rem', right: '1rem', zIndex: 50, background: 'rgba(220,38,38,0.92)', color: '#fff', padding: '0.5rem 0.75rem', borderRadius: '0.375rem', fontSize: '0.875rem' }}>
          {deliveryWarn}
        </div>
      )}
      <div
        onDragEnter={handleDragEnter}
        onDragLeave={handleDragLeave}
        onDragOver={handleDragOver}
        onDrop={handleDrop}
        style={{ display: 'flex', flexDirection: 'column', height: '100%', minWidth: 0, flex: 1, position: 'relative' }}>
      {}
      {isDragOver && (
        <div style={{
          position: 'absolute', inset: 0, zIndex: 999,
          background: 'rgba(59, 130, 246, 0.08)',
          border: '2px dashed var(--color-primary)',
          borderRadius: 'var(--radius-lg)',
          display: 'flex', alignItems: 'center', justifyContent: 'center',
          pointerEvents: 'none',
        }}>
          <div style={{
            padding: 'var(--spacing-lg) var(--spacing-xl)',
            borderRadius: 'var(--radius-lg)',
            background: 'var(--color-card)',
            border: '1px solid var(--color-primary)',
            fontSize: 14, fontWeight: 600,
            color: 'var(--color-primary)',
          }}>
            Drop images to attach
          </div>
        </div>
      )}
      {}
      <div style={{
        height: 'var(--topbar-height)',
        display: 'flex', alignItems: 'center',
        padding: '0 var(--spacing-lg)', gap: 8,
        borderBottom: '1px solid var(--color-border)',
        flexShrink: 0,
      }}>
        {}
        <button
          onClick={selectWorkspace}
          title={workspace || 'Select workspace'}
          style={{
            padding: '2px 10px', borderRadius: 'var(--radius-sm)',
            background: 'var(--color-card)',
            color: 'var(--text-secondary)',
            border: '1px solid var(--color-border)',
            fontFamily: 'var(--font-mono)', fontSize: 10, fontWeight: 600,
            cursor: 'pointer',
            maxWidth: 420,
            overflowX: 'auto',
            whiteSpace: 'nowrap',
          }}
        >
          {workspaceLabel}
        </button>
        <button
          onClick={cycleMode}
          title={`Permission mode: ${statusBar.mode}. Click to switch.`}
          style={{
            padding: '2px 10px', borderRadius: 'var(--radius-sm)',
            background: statusBar.mode === 'autopilot'
              ? 'var(--color-error)'
              : statusBar.mode === 'bypass'
              ? 'var(--color-warning)'
              : statusBar.mode === 'plan'
              ? 'var(--color-primary)'
              : 'var(--color-card)',
            color: ['autopilot', 'bypass', 'plan'].includes(statusBar.mode)
              ? '#fff'
              : 'var(--text-secondary)',
            border: '1px solid var(--color-border)',
            fontFamily: 'var(--font-mono)', fontSize: 10, fontWeight: 600,
            cursor: 'pointer', textTransform: 'uppercase', letterSpacing: 0.5,
          }}
        >
          {statusBar.mode}
        </button>
        <span style={{ fontSize: 13, fontWeight: 500, color: 'var(--text-secondary)', display: 'flex', alignItems: 'center', gap: 6 }}>
          {(statusLabel === 'Working...' || statusLabel === 'Thinking...') && (
            <span style={{
              display: 'inline-block', width: 6, height: 6, borderRadius: '50%',
              background: 'var(--color-warning)',
              animation: 'pulse 1.2s ease-in-out infinite',
            }} />
          )}
          {statusLabel}
        </span>
        <button
          type="button"
          onClick={() => {
            // The ⌘G shortcut lives on the composer: hand the focus back so
            // the advertised chord works right after a click.
            inputRef.current?.focus()
            cycleReasoningEffort()
          }}
          title={`Reasoning effort: ${statusBar.effort || 'auto'}. Click to switch. Shortcut: Cmd/Ctrl+G.`}
          style={{
            padding: '2px 8px', borderRadius: 'var(--radius-sm)',
            background: effortTone.background,
            border: `1px solid ${effortTone.border}`,
            fontSize: 12, fontWeight: 500, color: effortTone.color,
            cursor: 'pointer',
            transition: 'background 0.15s, border-color 0.15s, color 0.15s',
          }}
        >
          Effort: {statusBar.effort || 'auto'}
        </button>
        <div style={{ flex: 1 }} />

        {}
        <button
          onClick={() => { setEditNick(selfNick); setEditRole(selfRole); setEditTeam(selfTeam); setIdentityOpen(true) }}
          title={t('chat.editNickRoleTeam')}
          style={{
            padding: '2px 8px', borderRadius: 'var(--radius-sm)',
            background: 'var(--color-card)', border: '1px solid var(--color-border)',
            fontFamily: 'var(--font-mono)', fontSize: 10, color: 'var(--text-secondary)',
            cursor: 'pointer', display: 'flex', alignItems: 'center', gap: 4,
            maxWidth: 200, overflow: 'hidden', whiteSpace: 'nowrap',
          }}
        >
          <User size={11} style={{ flexShrink: 0 }} />
          <span style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>
            {selfNick || 'unnamed'}{selfRole || selfTeam ? ` ${[selfRole, selfTeam].filter(Boolean).join('/')}` : ''}
          </span>
        </button>

        {}
        {identityOpen && (
          <div
            onClick={() => setIdentityOpen(false)}
            style={{
              position: 'fixed', top: 0, left: 0, right: 0, bottom: 0,
              background: 'rgba(0,0,0,0.4)', display: 'flex',
              alignItems: 'center', justifyContent: 'center', zIndex: 200,
            }}
          >
            <div
              onClick={e => e.stopPropagation()}
              onKeyDown={e => {
                if (e.key === 'Enter') {
                  const combined = [editNick, editRole, editTeam].map(s => s.trim()).join('@')
                  App.LanChatSetNick(combined).then(() => {
                    setSelfNick(editNick.trim()); setSelfRole(editRole.trim()); setSelfTeam(editTeam.trim())
                    setIdentityOpen(false)
                  }).catch(() => {})
                } else if (e.key === 'Escape') {
                  setIdentityOpen(false)
                }
              }}
              style={{
                background: 'var(--color-card)', border: '1px solid var(--color-border)',
                borderRadius: 'var(--radius-md)', padding: 20, minWidth: 300, maxWidth: 360,
                boxShadow: '0 8px 24px rgba(0,0,0,0.4)',
              }}
            >
              <div style={{ fontSize: 14, fontWeight: 600, marginBottom: 16, color: 'var(--text-primary)' }}>
                Your Identity
              </div>
              <label style={{ fontSize: 11, color: 'var(--text-tertiary)', display: 'block', marginBottom: 4 }}>{t('chat.nickname')}</label>
              <input
                value={editNick} onChange={e => setEditNick(e.target.value)} autoFocus
                placeholder="alice"
                style={{ width: '100%', padding: '6px 10px', marginBottom: 12, fontSize: 13,
                  background: 'var(--color-surface)', border: '1px solid var(--color-border)',
                  borderRadius: 'var(--radius-sm)', color: 'var(--text-primary)', outline: 'none',
                  fontFamily: 'var(--font-mono)' }}
              />
              <label style={{ fontSize: 11, color: 'var(--text-tertiary)', display: 'block', marginBottom: 4 }}>{t('chat.role')}</label>
              <input
                value={editRole} onChange={e => setEditRole(e.target.value)}
                placeholder="developer"
                style={{ width: '100%', padding: '6px 10px', marginBottom: 12, fontSize: 13,
                  background: 'var(--color-surface)', border: '1px solid var(--color-border)',
                  borderRadius: 'var(--radius-sm)', color: 'var(--text-primary)', outline: 'none',
                  fontFamily: 'var(--font-mono)' }}
              />
              <label style={{ fontSize: 11, color: 'var(--text-tertiary)', display: 'block', marginBottom: 4 }}>{t('chat.team')}</label>
              <input
                value={editTeam} onChange={e => setEditTeam(e.target.value)}
                placeholder="fluui"
                style={{ width: '100%', padding: '6px 10px', marginBottom: 16, fontSize: 13,
                  background: 'var(--color-surface)', border: '1px solid var(--color-border)',
                  borderRadius: 'var(--radius-sm)', color: 'var(--text-primary)', outline: 'none',
                  fontFamily: 'var(--font-mono)' }}
              />
              <div style={{ display: 'flex', gap: 8, justifyContent: 'flex-end' }}>
                <button onClick={() => setIdentityOpen(false)} style={{
                  padding: '5px 14px', fontSize: 12, border: '1px solid var(--color-border)',
                  borderRadius: 'var(--radius-sm)', background: 'transparent',
                  color: 'var(--text-secondary)', cursor: 'pointer',
                }}>{t('chat.cancel')}</button>
                <button onClick={async () => {
                  const combined = [editNick, editRole, editTeam].map(s => s.trim()).join('@')
                  try {
                    await App.LanChatSetNick(combined)
                    setSelfNick(editNick.trim()); setSelfRole(editRole.trim()); setSelfTeam(editTeam.trim())
                    setIdentityOpen(false)
                  } catch {}
                }} style={{
                  padding: '5px 14px', fontSize: 12, border: 'none',
                  borderRadius: 'var(--radius-sm)', background: 'var(--color-primary)',
                  color: '#fff', cursor: 'pointer', fontWeight: 500,
                }}>{t('chat.save')}</button>
              </div>
            </div>
          </div>
        )}

        {}
        <div style={{ position: 'relative' }}>
          <button
            onClick={(e) => { e.stopPropagation(); openModelPicker() }}
            title={`Current model: ${statusBar.model}. Click to switch.`}
            style={{
              padding: '2px 8px', borderRadius: 'var(--radius-sm)',
              background: 'var(--color-card)', border: '1px solid var(--color-border)',
              fontFamily: 'var(--font-mono)', fontSize: 10, color: 'var(--text-secondary)',
              cursor: 'pointer', display: 'flex', alignItems: 'center', gap: 4,
            }}
          >
            {shortModel || 'No model'}
            <ChevronDown size={10} />
          </button>
          {modelPickerOpen && (
            <div style={{
              position: 'absolute', right: 0, top: '100%', marginTop: 4,
              background: 'var(--color-card)', border: '1px solid var(--color-border)',
              borderRadius: 'var(--radius-md)', boxShadow: '0 4px 12px rgba(0,0,0,0.3)',
              minWidth: 200, maxHeight: 240, overflow: 'auto', zIndex: 100,
            }}>
              {availableModels.map(m => {
                const short = m.split('/').pop() || m
                const active = m === statusBar.model
                return (
                  <button key={m} onClick={() => selectModel(m)} style={{
                    display: 'block', width: '100%', textAlign: 'left',
                    padding: '6px 12px', border: 'none', background: active ? 'var(--color-primary)' : 'transparent',
                    color: active ? '#fff' : 'var(--text-primary)',
                    fontFamily: 'var(--font-mono)', fontSize: 11, cursor: 'pointer',
                  }}>
                    {short}
                  </button>
                )
              })}
            </div>
          )}
        </div>

        {teamBoard.length > 0 && !teamBoardOpen && (
          <button onClick={openTeamBoard} title={t('chat.title.teamBoard')} style={{
            padding: '2px 8px', borderRadius: 'var(--radius-sm)',
            background: 'var(--color-card)', border: '1px solid var(--color-border)',
            fontFamily: 'var(--font-mono)', fontSize: 10, color: 'var(--text-secondary)',
            cursor: 'pointer', display: 'flex', alignItems: 'center', gap: 4,
          }}>
            Team · {teamBoard.reduce((sum, team) => sum + (team.tasks?.length || 0), 0)}
          </button>
        )}

        {}

        {messages.length > 0 && (
          (() => {
            const toolCount = messages.filter(m => m.role === 'tool').length
            return (
              <span style={{
                fontSize: 10, color: 'var(--text-tertiary)',
                fontFamily: 'var(--font-mono)', opacity: 0.7,
                display: 'flex', gap: 6, alignItems: 'center',
              }}>
                <span>{messages.length} {messages.length === 1 ? 'msg' : 'msgs'}</span>
                {toolCount > 0 && <span>{toolCount} tools</span>}
              </span>
            )
          })()
        )}
        {messages.length > 0 && (
          <>
            <button
              onClick={() => setSearchOpen(prev => !prev)}
              title={t('chat.title.search')}
              style={{
                width: 28, height: 28, borderRadius: 'var(--radius-sm)',
                background: searchOpen ? 'color-mix(in srgb, var(--color-primary) 15%, transparent)' : 'var(--color-surface)',
                border: '1px solid ' + (searchOpen ? 'var(--color-primary)' : 'transparent'),
                color: searchOpen ? 'var(--color-primary)' : 'var(--text-secondary)',
                cursor: 'pointer',
                display: 'flex', alignItems: 'center', justifyContent: 'center',
                transition: 'all 0.15s',
              }}
            >
              <Search size={14} />
            </button>
            <button onClick={handleExportConversation} title={t('chat.title.copyConversation')} style={{
              width: 28, height: 28, borderRadius: 'var(--radius-sm)',
              background: exported ? 'rgba(34,197,94,0.15)' : 'var(--color-surface)',
              border: '1px solid ' + (exported ? 'var(--color-success)' : 'transparent'),
              color: exported ? 'var(--color-success)' : 'var(--text-secondary)',
              cursor: 'pointer',
              display: 'flex', alignItems: 'center', justifyContent: 'center',
              transition: 'all 0.15s',
            }}>
              {exported ? <Check size={14} /> : <ClipboardCopy size={14} />}
            </button>
            <button onClick={handleDownloadConversation} title={t('chat.title.download')} style={{
              width: 28, height: 28, borderRadius: 'var(--radius-sm)',
              background: downloaded ? 'rgba(34,197,94,0.15)' : 'var(--color-surface)',
              border: '1px solid ' + (downloaded ? 'var(--color-success)' : 'transparent'),
              color: downloaded ? 'var(--color-success)' : 'var(--text-secondary)',
              cursor: 'pointer',
              display: 'flex', alignItems: 'center', justifyContent: 'center',
              transition: 'all 0.15s',
            }}>
              {downloaded ? <Check size={14} /> : <Download size={14} />}
            </button>
          </>
        )}
        {onNewSession && (
          <button onClick={onNewSession} title={t('chat.title.newSession')} style={{
            width: 28, height: 28, borderRadius: 'var(--radius-sm)',
            background: 'var(--color-surface)', border: 'none',
            color: 'var(--text-secondary)', cursor: 'pointer',
            display: 'flex', alignItems: 'center', justifyContent: 'center',
            transition: 'all 0.15s',
          }}
          onMouseEnter={e => { e.currentTarget.style.background = 'color-mix(in srgb, var(--color-primary) 15%, transparent)'; e.currentTarget.style.color = 'var(--color-primary)' }}
          onMouseLeave={e => { e.currentTarget.style.background = 'var(--color-surface)'; e.currentTarget.style.color = 'var(--text-secondary)' }}
          >
            <Plus size={15} />
          </button>
        )}
        {onShare && (
          <button onClick={onShare} title={t('chat.title.shareSession')} style={{
            width: 28, height: 28, borderRadius: 'var(--radius-sm)',
            background: 'var(--color-surface)', border: 'none',
            color: 'var(--text-secondary)', cursor: 'pointer',
            display: 'flex', alignItems: 'center', justifyContent: 'center',
          }}>
            <Share2 size={14} />
          </button>
        )}
      </div>

      {}
      {agentPanels.size > 0 && (
        <div style={{
          display: 'flex', borderBottom: '1px solid var(--color-border)',
          background: 'var(--color-surface)', overflowX: 'auto',
        }}>
          <TabButton label="Chat" active={activeTab === 'main'} onClick={() => setActiveTab('main')} />
          {Array.from(agentPanels.values()).map(panel => (
            <TabButton
              key={panel.id}
              label={panel.name}
              active={activeTab === panel.id}
              onClick={() => setActiveTab(panel.id)}
              status={panel.status}
              title={panel.task || panel.status}
              onClose={() => removeAgentPanel(panel.id)}
            />
          ))}
        </div>
      )}

      {}
      {statusBar.usagePercent > 80 && !contextBannerDismissed && (
        <div style={{
          padding: '6px var(--spacing-lg)',
          background: statusBar.usagePercent > 90 ? 'rgba(239, 68, 68, 0.12)' : 'rgba(245, 158, 11, 0.10)',
          borderBottom: '1px solid var(--color-border)',
          display: 'flex', alignItems: 'center', gap: 8,
          fontSize: 12,
        }}>
          <span style={{ fontSize: 14 }}>{statusBar.usagePercent > 90 ? '🔴' : '🟡'}</span>
          <span style={{ color: statusBar.usagePercent > 90 ? 'var(--color-error)' : 'var(--color-warning)', flex: 1 }}>
            {t(
              statusBar.usagePercent > 90 ? 'context.critical' : 'context.warning',
              { pct: Math.round(statusBar.usagePercent) }
            )}
          </span>
          <button onClick={() => setContextBannerDismissed(true)} style={{
            background: 'none', border: 'none',
            color: 'var(--text-secondary)', cursor: 'pointer', fontSize: 13,
            padding: '0 4px',
          }}>✕</button>
        </div>
      )}

      {}
      {searchOpen && (
        <div style={{
          position: 'absolute', top: 8, right: 12, zIndex: 200,
          display: 'flex', alignItems: 'center', gap: 0,
          background: 'var(--color-card)', border: '1px solid var(--color-border)',
          borderRadius: 'var(--radius-md)', boxShadow: '0 4px 16px rgba(0,0,0,0.35)',
          padding: '2px 4px 2px 8px', maxWidth: 340,
        }}>
          <Search size={13} style={{ color: 'var(--text-tertiary)', flexShrink: 0 }} />
          <input
            ref={searchInputRef}
            type="text"
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') { e.preventDefault(); e.shiftKey ? searchPrev() : searchNext() }
              if (e.key === 'Escape') { setSearchOpen(false) }
            }}
            placeholder={t('chat.findPlaceholder')}
            style={{
              background: 'none', border: 'none', outline: 'none',
              color: 'var(--text-primary)', fontSize: 13,
              fontFamily: 'var(--font-mono)',
              padding: '4px 6px', width: 140, minWidth: 0,
            }}
          />
          {searchQuery.trim() && (
            <span style={{
              fontSize: 11, color: 'var(--text-tertiary)',
              fontFamily: 'var(--font-mono)', whiteSpace: 'nowrap',
              padding: '0 4px',
            }}>
              {searchMatches.length > 0
                ? `${Math.min(searchMatchIdx + 1, searchMatches.length)}/${searchMatches.length}`
                : '0/0'}
            </span>
          )}
          <button onClick={searchPrev} disabled={searchMatches.length === 0} title={t('common.searchPrev')} style={{
            background: 'none', border: 'none', cursor: searchMatches.length ? 'pointer' : 'default',
            color: searchMatches.length ? 'var(--text-secondary)' : 'var(--text-tertiary)',
            padding: '3px', display: 'flex', alignItems: 'center', justifyContent: 'center',
            opacity: searchMatches.length ? 1 : 0.4,
          }}>
            <ChevronUp size={15} />
          </button>
          <button onClick={searchNext} disabled={searchMatches.length === 0} title={t('common.searchNext')} style={{
            background: 'none', border: 'none', cursor: searchMatches.length ? 'pointer' : 'default',
            color: searchMatches.length ? 'var(--text-secondary)' : 'var(--text-tertiary)',
            padding: '3px', display: 'flex', alignItems: 'center', justifyContent: 'center',
            opacity: searchMatches.length ? 1 : 0.4,
          }}>
            <ChevronDown size={15} />
          </button>
          <button onClick={() => setSearchOpen(false)} title={t('common.searchClose')} style={{
            background: 'none', border: 'none', cursor: 'pointer',
            color: 'var(--text-secondary)', padding: '3px',
            display: 'flex', alignItems: 'center', justifyContent: 'center',
          }}>
            <X size={14} />
          </button>
        </div>
      )}

      {}
      <div
        ref={scrollContainerRef}
        role="log"
        aria-live="polite"
        aria-atomic="false"
        onScroll={() => {
          if (suppressNextScrollEventRef.current) {
            suppressNextScrollEventRef.current = false
            return
          }
          if (programmaticScrollRef.current) {
            programmaticScrollRef.current = false
            return
          }
          const el = scrollContainerRef.current
          if (!el) return
          const nearBottom = isNearBottom(el)
          if (!nearBottom) {
            autoScrollByTabRef.current[activeTab] = false
            lastManualScrollAtByTabRef.current[activeTab] = Date.now()
          } else {
            autoScrollByTabRef.current[activeTab] = true
          }
          setShowScrollBtn(!nearBottom && messages.length > 3)
          if (!scrollSaveTimerRef.current) {
            scrollSaveTimerRef.current = setTimeout(() => {
              scrollSaveTimerRef.current = null
              if (sessionId && scrollContainerRef.current) {
                try { sessionStorage.setItem(`scroll:${sessionId}`, String(scrollContainerRef.current.scrollTop)) } catch {}
              }
            }, 500)
          }
        }}
        style={{
        flex: 1, overflowY: 'auto',
        padding: 'var(--spacing-lg)',
        paddingBottom: '60px',
        display: 'flex', flexDirection: 'column', gap: 'var(--spacing-md)',
      }}>
        {activeTab === 'main' ? (
          <>
            {historyLoading && <SkeletonMessages count={5} />}
            {messages.length === 0 && !thinking && !historyLoading && (
              <WelcomeScreen workspace={workspace} onPick={(text) => {
                setInput(text)
                inputRef.current?.focus()
              }} />
            )}
            {messages.map((msg, i) => {
              const showSep = i === 0 || (() => {
                const prev = messages[i - 1]
                if (!prev?.timestamp || !msg.timestamp) return false
                const prevDay = new Date(prev.timestamp); prevDay.setHours(0, 0, 0, 0)
                const currDay = new Date(msg.timestamp); currDay.setHours(0, 0, 0, 0)
                return prevDay.getTime() !== currDay.getTime()
              })()
              return (
                <div
                  key={msg.id}
                  className={[
                    searchMatchIds.has(msg.id) ? 'search-match-highlight' : '',
                    activeSearchMatchId === msg.id ? 'search-active-match' : '',
                  ].filter(Boolean).join(' ')}
                >
                  {showSep && msg.timestamp && <DateSeparator label={dateLabel(msg.timestamp)} />}
                  {(() => {
                    const prevMsg = i > 0 ? messages[i - 1] : null
                    const isContinuation = prevMsg &&
                      prevMsg.role === msg.role &&
                      (msg.agentID || '') === (prevMsg.agentID || '') &&
                      msg.timestamp && prevMsg.timestamp &&
                      (msg.timestamp - prevMsg.timestamp) < 120000
                    const showTimestamp = msg.timestamp && !isContinuation
                    return <>
                      <div className={[isContinuation ? 'message-row message-row--continuation' : 'message-row', msg.role === 'user' && msg.deliveryStatus ? 'msg-enter' : ''].filter(Boolean).join(' ')} data-msg-id={msg.id}>
                        {showTimestamp && (
                          <span className="msg-timestamp" title={new Date(msg.timestamp).toLocaleString()}>
                            {new Date(msg.timestamp).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}
                          </span>
                        )}
                        <MessageCard msg={msg} onRetry={handleRetrySend} onEdit={handleEditMessage} />
                      </div>
                    </>
                  })()}
                </div>
              )
            })}
          </>
        ) : (
          (() => {
            const panel = agentPanels.get(activeTab)
            if (!panel) return null
            return <>
              {}
              <div style={{
                padding: '8px 12px', borderRadius: 'var(--radius-md)',
                background: 'var(--color-card)', border: '1px solid var(--color-border)',
                fontSize: 13, color: 'var(--text-secondary)',
              }}>
                <span style={{ fontWeight: 600, color: panel.status === 'running' ? 'var(--color-warning)' : 'var(--color-success)' }}>
                  {panel.name}
                </span>
                <span style={{ marginLeft: 8, fontSize: 11 }}>
                  {panel.status === 'running' ? '(working...)' : panel.status === 'completed' ? '(done)' : panel.status}
                </span>
              </div>
              {panel.messages.map(msg => (
                <MessageCard key={msg.id} msg={msg} />
              ))}
            </>
          })()
        )}

        {}
        {showScrollBtn && (
          <button
            onClick={() => {
              autoScrollByTabRef.current[activeTab] = true
              const container = scrollContainerRef.current
              if (container) {
                suppressNextScrollEventRef.current = true
                container.scrollTo({ top: container.scrollHeight, behavior: 'smooth' })
              }
              setShowScrollBtn(false)
            }}
            style={{
              position: 'absolute',
              bottom: 80,
              right: 20,
              width: 36, height: 36,
              borderRadius: '50%',
              background: 'var(--color-card)',
              border: '1px solid var(--color-border)',
              boxShadow: '0 2px 8px rgba(0,0,0,0.3)',
              color: 'var(--text-secondary)',
              cursor: 'pointer',
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'center',
              zIndex: 50,
              transition: 'opacity 0.2s, transform 0.2s',
            }}
            title={t('chat.title.scrollBottom')}
          >
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
              <polyline points="6 9 12 15 18 9" />
            </svg>
            {unreadCount > 0 && (
              <span style={{
                position: 'absolute', top: -4, right: -4,
                minWidth: 16, height: 16, padding: '0 4px',
                borderRadius: 8,
                background: 'var(--color-primary)',
                color: '#fff',
                fontSize: 10, fontWeight: 600, lineHeight: '16px',
                textAlign: 'center',
                boxShadow: '0 1px 4px rgba(0,0,0,0.3)',
              }}>
                {unreadCount > 99 ? '99+' : unreadCount}
              </span>
            )}
          </button>
        )}

        {}
        {(thinking || (isStreaming && !streamingMsgID.current)) && (
          <div style={{
            display: 'flex', alignItems: 'center', gap: 10,
            padding: '8px 0',
          }}>
            <div style={{
              fontSize: 11, fontWeight: 600,
              color: 'var(--color-warning)',
              display: 'flex', alignItems: 'center', gap: 6,
            }}>
              <span style={{
                display: 'inline-block', width: 6, height: 6, borderRadius: '50%',
                background: 'var(--color-warning)',
                animation: 'pulse 1.5s ease-in-out infinite',
              }} />
              Agent
            </div>
            {}
            <div style={{ display: 'flex', gap: 4, alignItems: 'center' }}>
              {[0, 1, 2].map(i => (
                <span key={i} style={{
                  width: 7, height: 7, borderRadius: '50%',
                  background: 'var(--text-tertiary)',
                  animation: `typBounce 1.2s ease-in-out ${i * 0.15}s infinite`,
                }} />
              ))}
            </div>
            <span style={{ color: 'var(--text-tertiary)', fontStyle: 'italic', fontSize: 13 }}>
              {currentActivity || (thinking ? 'Thinking...' : 'Working...')}
            </span>
            {agentElapsed > 0 && (
              <span style={{
                color: 'var(--text-tertiary)', fontSize: 11,
                fontFamily: 'var(--font-mono)',
                background: 'var(--color-surface)',
                padding: '1px 6px', borderRadius: 4,
                border: '1px solid var(--color-border)',
              }}>
                {agentElapsed < 60 ? `${agentElapsed}s` : `${Math.floor(agentElapsed / 60)}m${agentElapsed % 60}s`}
              </span>
            )}
          </div>
        )}

        <div ref={messagesEndRef} style={{ scrollMarginBottom: '16px', height: 0 }} />
      </div>

      {}
      {pastedImages.length > 0 && (
        <div style={{
          padding: '8px var(--spacing-lg) 0',
          borderTop: '1px solid var(--color-border)',
          display: 'flex', gap: 8, flexWrap: 'wrap', flexShrink: 0,
        }}>
          {pastedImages.map(img => (
            <div key={img.id} style={{ position: 'relative' }}>
              <img src={img.previewUrl} alt={img.name || 'pasted image'} style={{
                width: 72, height: 72, objectFit: 'cover', borderRadius: 'var(--radius-md)',
                border: '1px solid var(--color-border)', background: 'var(--color-card)',
              }} />
              <button type="button" onClick={() => setPastedImages(prev => prev.filter(x => x.id !== img.id))} title={t('chat.title.removeImage')} style={{
                position: 'absolute', top: -6, right: -6, width: 18, height: 18, borderRadius: 9,
                border: '1px solid var(--color-border)', background: 'var(--color-card)',
                color: 'var(--text-primary)', cursor: 'pointer', fontSize: 12, lineHeight: '16px', padding: 0,
              }}>×</button>
            </div>
          ))}
        </div>
      )}
      <div style={{
        position: 'relative',
        padding: 'var(--spacing-md) var(--spacing-lg)',
        borderTop: '1px solid var(--color-border)',
        display: 'flex', gap: 'var(--spacing-sm)', alignItems: 'flex-end',
        flexShrink: 0,
      }}>
        {}
        {slashOpen && slashFiltered.length > 0 && (
          <div ref={slashListRef} style={{
            position: 'absolute', bottom: '100%', left: 'var(--spacing-lg)',
            width: 320, maxHeight: 280, overflowY: 'auto',
            background: 'var(--color-card)',
            border: '1px solid var(--color-border)',
            borderRadius: 'var(--radius-md)',
            boxShadow: '0 -4px 16px rgba(0,0,0,0.15)',
            zIndex: 100, marginBottom: 4,
          }}>
            {slashFiltered.map((c, i) => (
              <div key={c.cmd} onClick={() => {
                setInput(c.cmd + ' ')
                setSlashOpen(false)
                inputRef.current?.focus()
              }} style={{
                padding: '8px 12px', cursor: 'pointer',
                display: 'flex', alignItems: 'center', gap: 8,
                background: i === slashIdx ? 'var(--color-surface)' : 'transparent',
                borderBottom: i < slashFiltered.length - 1 ? '1px solid var(--color-border)' : 'none',
              }}>
                <code style={{ color: 'var(--color-primary)', fontSize: 13, fontWeight: 600 }}>{c.cmd}</code>
                <span style={{ color: 'var(--text-tertiary)', fontSize: 12 }}>{c.desc}</span>
              </div>
            ))}
          </div>
        )}
        {}
        <input
          ref={fileInputRef}
          type="file"
          accept="image/*"
          multiple
          style={{ display: 'none' }}
          onChange={handleFilePick}
        />
        <button type="button" onClick={() => fileInputRef.current?.click()} title={t('chat.title.attachImage')} style={{
          width: 36, height: 36, borderRadius: 'var(--radius-lg)',
          background: 'var(--color-surface)',
          border: '1px solid var(--color-border)', cursor: 'pointer',
          display: 'flex', alignItems: 'center', justifyContent: 'center',
          color: 'var(--text-tertiary)',
          transition: 'background 0.15s',
        }}>
          <ImagePlus size={16} />
        </button>
        <button type="button" onClick={handlePasteButton} title={t('chat.title.paste')} style={{
          width: 36, height: 36, borderRadius: 'var(--radius-lg)',
          background: 'var(--color-surface)',
          border: '1px solid var(--color-border)', cursor: 'pointer',
          display: 'flex', alignItems: 'center', justifyContent: 'center',
          color: 'var(--text-tertiary)',
          transition: 'background 0.15s',
        }}>
          <ClipboardPaste size={16} />
        </button>
        <textarea
          ref={inputRef}
          value={input}
          rows={1}
          onChange={e => {
            setInput(e.target.value)
            const el = e.target
            el.style.height = 'auto'
            el.style.height = Math.min(el.scrollHeight, 200) + 'px'
          }}
          onPaste={handlePaste}
          onKeyDown={handleKeyDown}
          placeholder={isStreaming ? t('chat.agentWorking') : t('chat.placeholder')}
          style={{
            flex: 1, minHeight: 40, maxHeight: 200, padding: '8px var(--spacing-md)',
            borderRadius: 'var(--radius-lg)',
            background: 'var(--color-card)',
            border: '1px solid var(--color-border)',
            color: 'var(--text-primary)', outline: 'none',
            fontSize: 13, lineHeight: 1.5, resize: 'none', overflowY: 'auto',
            fontFamily: 'inherit',
          }}
        />
        {isStreaming ? (
          <button onClick={handleCancel} title={t('chat.title.cancel')} style={{
            width: 36, height: 36, borderRadius: 'var(--radius-lg)',
            background: 'var(--color-error)', border: 'none', cursor: 'pointer',
            display: 'flex', alignItems: 'center', justifyContent: 'center',
            color: '#fff', transition: 'background 0.15s',
          }}>
            <Square size={16} fill="currentColor" />
          </button>
        ) : null}
        <button onClick={handleSend} disabled={!input.trim() && pastedImages.length === 0} title={t('chat.title.send')} style={{
            width: 36, height: 36, borderRadius: 'var(--radius-lg)',
            background: input.trim() || pastedImages.length > 0 ? 'var(--color-primary)' : 'var(--color-surface)',
            border: 'none', cursor: input.trim() || pastedImages.length > 0 ? 'pointer' : 'default',
            display: 'flex', alignItems: 'center', justifyContent: 'center',
            color: input.trim() || pastedImages.length > 0 ? '#fff' : 'var(--text-tertiary)',
            transition: 'background 0.15s',
          }}>
            <ArrowUp size={18} strokeWidth={2.5} />
          </button>
      </div>
      <div style={{
        padding: '0 var(--spacing-lg) var(--spacing-xs)',
        textAlign: 'right', fontSize: 10,
        color: 'var(--text-tertiary)', opacity: 0.6,
        pointerEvents: 'none', userSelect: 'none',
      }}>
        {t('chat.inputHint')}
        {input.length > 0 && (
          <span style={{ marginLeft: 8, color: input.length > 4000 ? 'var(--color-error)' : input.length > 2000 ? 'var(--color-warning)' : 'var(--text-tertiary)' }}>
            {input.length > 1000 ? `~${Math.ceil(input.length / 4)} tok · ` : ''}{input.length} chars · {input.trim().split(/\s+/).filter(Boolean).length} words
          </span>
        )}
      </div>

      {}
      <style>{`
        @keyframes pulse {
          0%, 100% { opacity: 1; }
          50% { opacity: 0.3; }
        }
        @keyframes spin {
          to { transform: rotate(360deg); }
        }
        @keyframes typBounce {
          0%, 60%, 100% { transform: translateY(0); opacity: 0.4; }
          30% { transform: translateY(-6px); opacity: 1; }
        }
        @media (prefers-reduced-motion: reduce) {
          * { animation-duration: 0.01ms !important; animation-iteration-count: 1 !important; }
        }
      `}</style>
      </div>
      {teamBoardOpen && (
        <TeamBoard teams={teamBoard} onClose={closeTeamBoard} onSelectTeammate={selectTeammatePanel} />
      )}
    </div>
  )
}

function dateLabel(ts: number): string {
  const d = new Date(ts)
  const now = new Date()
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate())
  const yesterday = new Date(today.getTime() - 86400000)
  const msgDay = new Date(d.getFullYear(), d.getMonth(), d.getDate())
  if (msgDay.getTime() === today.getTime()) return 'Today'
  if (msgDay.getTime() === yesterday.getTime()) return 'Yesterday'
  return d.toLocaleDateString([], { month: 'short', day: 'numeric', year: msgDay.getFullYear() !== now.getFullYear() ? 'numeric' : undefined })
}

function DateSeparator({ label }: { label: string }) {
  return (
    <div style={{
      display: 'flex', alignItems: 'center', gap: 'var(--spacing-sm)',
      margin: 'var(--spacing-sm) 0', flexShrink: 0,
    }}>
      <div style={{ flex: 1, height: 1, background: 'var(--color-border)' }} />
      <span style={{
        fontSize: 11, color: 'var(--text-tertiary)',
        fontWeight: 500, whiteSpace: 'nowrap' as const,
      }}>{label}</span>
      <div style={{ flex: 1, height: 1, background: 'var(--color-border)' }} />
    </div>
  )
}

function WelcomeScreen({ onPick, workspace }: { onPick: (text: string) => void; workspace?: string }) {
  const { t } = useTranslation()
  // Lucide icons instead of emoji: emoji render differently per platform and
  // clashed with the rest of the icon set.
  const prompts = [
    { icon: <Search size={16} />, text: t('chat.welcome.prompt.explain') },
    { icon: <FileDiff size={16} />, text: t('chat.welcome.prompt.review') },
    { icon: <FlaskConical size={16} />, text: t('chat.welcome.prompt.test') },
    { icon: <Bug size={16} />, text: t('chat.welcome.prompt.debug') },
  ]

  return (
    <div style={{
      flex: 1, display: 'flex', flexDirection: 'column',
      alignItems: 'center', justifyContent: 'center',
      gap: 'var(--spacing-lg)', padding: 'var(--spacing-xl)',
      opacity: 0,
      animation: 'fadeIn 0.3s ease forwards',
    }}>
      <style>{`@keyframes fadeIn { to { opacity: 1; } }`}</style>
      {}
      <div style={{
        width: 64, height: 64, borderRadius: '50%',
        background: 'var(--color-primary)',
        display: 'flex', alignItems: 'center', justifyContent: 'center',
        fontSize: 32, color: '#fff', fontWeight: 700,
        boxShadow: '0 4px 24px rgba(59, 130, 246, 0.25)',
      }}>
        G
      </div>
      <div style={{ textAlign: 'center', maxWidth: 480 }}>
        <h2 style={{
          fontSize: 22, fontWeight: 600,
          color: 'var(--text-primary)',
          margin: 0, marginBottom: 6,
        }}>
          {t('chat.welcome.title')}
        </h2>
        <p style={{
          fontSize: 13, color: 'var(--text-tertiary)',
          margin: 0,
        }}>
          {workspace ? `${workspace} • ` : ''}{t('chat.welcome.subtitle')}
        </p>
      </div>
      {}
      <div style={{
        display: 'grid',
        gridTemplateColumns: '1fr 1fr',
        gap: 'var(--spacing-sm)',
        maxWidth: 520, width: '100%',
      }}>
        {prompts.map((p, i) => (
          <button
            key={i}
            onClick={() => onPick(p.text)}
            style={{
              padding: 'var(--spacing-sm) var(--spacing-md)',
              borderRadius: 'var(--radius-lg)',
              background: 'var(--color-card)',
              border: '1px solid var(--color-border)',
              color: 'var(--text-secondary)',
              cursor: 'pointer',
              fontSize: 13,
              textAlign: 'left',
              display: 'flex', alignItems: 'center', gap: 8,
              transition: 'border-color var(--motion-fast), background-color var(--motion-fast)',
            }}
            onMouseEnter={(e) => {
              e.currentTarget.style.borderColor = 'var(--color-primary)'
              e.currentTarget.style.background = 'var(--color-surface)'
            }}
            onMouseLeave={(e) => {
              e.currentTarget.style.borderColor = 'var(--color-border)'
              e.currentTarget.style.background = 'var(--color-card)'
            }}
          >
            <span style={{ display: 'flex', color: 'var(--text-secondary)' }}>{p.icon}</span>
            {p.text}
          </button>
        ))}
      </div>
    </div>
  )
}

function TabButton({ label, active, onClick, color, status, title, onClose }: {
  label: string; active: boolean; onClick: () => void; color?: string;
  status?: 'running' | 'completed' | 'failed' | 'idle';
  title?: string; onClose?: () => void;
}) {
  const [hovered, setHovered] = useState(false)
  const dotColor = status === 'running' ? 'var(--color-warning)' : status === 'completed' ? 'var(--color-success)' : status === 'failed' ? 'var(--color-error)' : undefined
  return (
    <div
      onClick={onClick}
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      title={title}
      style={{
        display: 'flex', alignItems: 'center', gap: 6,
        padding: '6px 10px', cursor: 'pointer', position: 'relative',
        fontSize: 12, fontWeight: active ? 600 : 400,
        color: active ? (color || 'var(--text-primary)') : 'var(--text-tertiary)',
        background: active ? 'var(--color-card)' : 'transparent',
        borderBottom: active ? '2px solid var(--color-primary)' : '2px solid transparent',
        whiteSpace: 'nowrap' as const,
        transition: 'background 0.15s',
        ...(hovered && !active ? { background: 'var(--color-card)' } : {}),
      }}
    >
      {dotColor && (
        <span
          className={status === 'running' ? 'agent-status-dot' : undefined}
          style={{
            width: 7, height: 7, borderRadius: '50%',
            background: dotColor, flexShrink: 0,
            display: 'inline-block',
          }}
        />
      )}
      <span>{label}</span>
      {onClose && status !== 'running' && hovered && (
        <span
          onClick={(e) => { e.stopPropagation(); onClose() }}
          style={{
            marginLeft: 2, cursor: 'pointer', fontSize: 14, lineHeight: 1,
            color: 'var(--text-tertiary)', display: 'flex', alignItems: 'center',
          }}
        >
          ×
        </span>
      )}
    </div>
  )
}

const MessageCard = React.memo(function MessageCard({ msg, onRetry, onEdit }: {
    msg: ChatMessage;
    onRetry?: (id: string, text: string, images?: PastedImageAttachment[]) => void;
    onEdit?: (text: string) => void;
  }) {
  switch (msg.role) {
    case 'user':
      return <UserMessage msg={msg} onRetry={onRetry} onEdit={onEdit} />
    case 'assistant':
      return <AssistantMessage msg={msg} />
    case 'tool':
      return <ToolMessage msg={msg} />
    case 'reasoning':
      return <ReasoningMessage msg={msg} />
    case 'error':
      return <ErrorMessage msg={msg} />
    case 'system':
      return <SystemMessage msg={msg} />
    default:
      return null
  }
})

function ReasoningBlock({ text, defaultOpen = false, label = 'Reasoning', streaming = false, durationSec }: {
  text: string; defaultOpen?: boolean; label?: string; streaming?: boolean; durationSec?: number
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(defaultOpen)
  const [copied, setCopied] = useState(false)
  const wasStreamingRef = useRef(false)

  useEffect(() => {
    if (wasStreamingRef.current && !streaming) {
      setOpen(false)
    }
    wasStreamingRef.current = streaming
  }, [streaming])

  const displayLabel = streaming
    ? 'Thinking...'
    : (durationSec ? `Thought for ${durationSec}s` : label)

  const handleCopy = useCallback(() => {
    navigator.clipboard.writeText(text).then(() => {
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    }).catch(() => {})
  }, [text])

  return (
    <div style={{
      borderRadius: 'var(--radius-md)',
      border: '1px solid var(--color-border)',
      overflow: 'hidden',
      marginBottom: 4,
    }}>
      <div style={{ display: 'flex', alignItems: 'center' }}>
        <button onClick={() => setOpen(!open)} style={{
          flex: 1, padding: '4px 10px',
          background: 'transparent', border: 'none', cursor: 'pointer',
          display: 'flex', alignItems: 'center', gap: 4,
          color: 'var(--text-tertiary)', fontSize: 11,
        }}>
          {open ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
          {displayLabel}
        </button>
        {!streaming && text && (
          <button onClick={handleCopy} title={t('chat.title.copyReasoning')} style={{
            padding: '2px 8px', background: 'transparent', border: 'none',
            cursor: 'pointer', color: copied ? 'var(--color-success)' : 'var(--text-tertiary)',
            fontSize: 10, display: 'flex', alignItems: 'center', gap: 3,
            transition: 'color 0.15s', marginRight: 6,
          }}>
            {copied ? <Check size={11} /> : <Copy size={11} />}
          </button>
        )}
      </div>
      {open && (
        <div style={{
          padding: '6px 10px',
          background: 'rgba(0,0,0,0.15)',
          color: 'var(--text-secondary)',
          fontSize: 12, lineHeight: 1.5,
          textAlign: 'left',
          maxHeight: 200, overflowY: 'auto',
        }}>
          <div className="markdown-body" style={{ fontSize: 'var(--font-size-small)' }} dangerouslySetInnerHTML={{ __html: safeMarkdown(text) }} />
        </div>
      )}
    </div>
  )
}

function ReasoningMessage({ msg }: { msg: ChatMessage }) {
  return (
    <div style={{ maxWidth: '85%', alignSelf: 'flex-start' }}>
      <ReasoningBlock
        text={msg.content}
        defaultOpen={true}
        streaming={msg.streaming}
        durationSec={msg.reasoningDuration}
      />
    </div>
  )
}

function UserMessage({ msg, onRetry, onEdit }: {
    msg: ChatMessage;
    onRetry?: (id: string, text: string, images?: PastedImageAttachment[]) => void;
    onEdit?: (text: string) => void;
  }) {
  const { t } = useTranslation()
  const failed = msg.deliveryStatus === 'failed'
  const pending = msg.deliveryStatus === 'pending'
  const isLanChat = msg.source === 'lanchat' || (typeof msg.content === 'string' && msg.content.includes('[LAN Chat from '))
  const isMarkdown = true
  const [copied, setCopied] = useState(false)
  const [hovered, setHovered] = useState(false)
  const [ctxMenu, setCtxMenu] = useState<{ x: number; y: number } | null>(null)

  const handleCopy = useCallback(() => {
    navigator.clipboard.writeText(msg.content).then(() => {
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    }).catch(() => {})
  }, [msg.content])

  const ctxItems: ContextMenuItem[] = useMemo(() => [
    { label: t('chat.menuCopy'), icon: <Copy size={14} />, onClick: handleCopy },
    ...(onEdit ? [{ label: t('chat.menuEdit'), icon: <ClipboardPaste size={14} />, onClick: () => onEdit(msg.content) }] : []),
  ], [handleCopy, onEdit, msg.content])

  return (
    <div
      style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-end', maxWidth: '80%', alignSelf: 'flex-end' }}
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      onContextMenu={(e) => { e.preventDefault(); setCtxMenu({ x: e.clientX, y: e.clientY }) }}
    >
      {ctxMenu && (
        <ContextMenu x={ctxMenu.x} y={ctxMenu.y} items={ctxItems} onClose={() => setCtxMenu(null)} />
      )}
      {msg.lanchatFrom && (
        <span style={{ fontSize: 10, color: 'var(--color-text-tertiary)', marginBottom: 2, marginRight: 4 }}>
          LAN Chat from {msg.lanchatFrom}
        </span>
      )}
      {!msg.lanchatFrom && msg.source && (
        <span style={{ fontSize: 10, color: 'var(--color-text-tertiary)', marginBottom: 2, marginRight: 4 }}>
          via {msg.source === 'im' ? 'IM' : msg.source === 'mobile' ? 'Mobile' : msg.source}
        </span>
      )}
      <div style={{
        padding: 'var(--spacing-sm) var(--spacing-md)',
        borderRadius: 'var(--radius-lg)',
        background: failed ? 'rgba(239, 68, 68, 0.16)' : 'var(--color-primary)',
        border: failed ? '1px solid rgba(239, 68, 68, 0.45)' : '1px solid transparent',
        color: failed ? '#fecaca' : '#fff',
        lineHeight: 1.6,
      }}>
        {msg.images && msg.images.length > 0 && (
          <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', marginBottom: msg.content ? 8 : 0 }}>
            {msg.images.map(img => (
              <img key={img.id} src={img.previewUrl} alt={img.name || 'pasted image'} style={{
                maxWidth: 180, maxHeight: 180, objectFit: 'cover', borderRadius: 'var(--radius-md)',
                border: '1px solid rgba(255,255,255,0.25)',
              }} />
            ))}
          </div>
        )}
        {isMarkdown
          ? <div className="markdown-body" style={{ fontSize: 'var(--font-size-base)' }} dangerouslySetInnerHTML={{ __html: safeMarkdown(msg.content) }} />
          : msg.content}
      </div>
      {(pending || failed) && (
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginTop: 4, marginRight: 4, fontSize: 11, color: failed ? 'var(--color-error)' : 'var(--text-tertiary)' }}>
          <span>{pending ? t('chat.sending') : t('chat.failedToSend')}</span>
          {failed && onRetry && (
            <button
              type="button"
              onClick={() => onRetry(msg.id, msg.content, msg.images)}
              style={{
                border: 'none',
                background: 'transparent',
                color: 'var(--color-primary)',
                cursor: 'pointer',
                fontSize: 11,
                fontWeight: 600,
                padding: 0,
              }}
            >
              Retry
            </button>
          )}
        </div>
      )}
      {(msg.timestamp || msg.content) && !pending && !failed && (
        <div style={{ display: 'flex', alignItems: 'center', gap: 4, marginTop: 2, marginRight: 4 }}>
          {msg.timestamp && (
            <span style={{ fontSize: 10, color: 'var(--text-tertiary)' }}>
              {formatTimestamp(msg.timestamp)}
            </span>
          )}
          {msg.content && onEdit && (
            <button
              onClick={() => onEdit(msg.content)}
              title={t('chat.title.editResend')}
              style={{
                padding: '1px 6px', borderRadius: 3,
                background: 'transparent',
                border: '1px solid var(--color-border)',
                color: 'var(--text-tertiary)',
                cursor: 'pointer', fontSize: 10, fontFamily: 'var(--font-mono)',
                opacity: hovered ? 1 : 0,
                transition: 'opacity 0.15s ease',
              }}
            >
              Edit
            </button>
          )}
          {msg.content && (
            <button
              onClick={handleCopy}
              title={t('chat.title.copyMessage')}
              style={{
                padding: '1px 6px', borderRadius: 3,
                background: copied ? 'rgba(34,197,94,0.15)' : 'transparent',
                border: '1px solid var(--color-border)',
                color: copied ? 'var(--color-success)' : 'var(--text-tertiary)',
                cursor: 'pointer', fontSize: 10, fontFamily: 'var(--font-mono)',
                opacity: hovered || copied ? 1 : 0,
                transition: 'opacity 0.15s ease',
              }}
            >
              {copied ? '✓' : 'Copy'}
            </button>
          )}
        </div>
      )}
    </div>
  )
}

function formatTimestamp(ts: number): string {
  if (!ts) return ''
  const d = new Date(ts)
  return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
}

function AssistantMessage({ msg }: { msg: ChatMessage }) {
  const { t } = useTranslation()
  const isSubAgent = !!msg.agentID
  const [copied, setCopied] = useState(false)
  const [hovered, setHovered] = useState(false)
  const [ctxMenu, setCtxMenu] = useState<{ x: number; y: number } | null>(null)

  const handleCopy = useCallback(() => {
    navigator.clipboard.writeText(msg.content).then(() => {
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    }).catch(() => {})
  }, [msg.content])

  const handleRegenerate = useCallback(() => {
    App.SendMessage('/regenerate').catch(() => {})
  }, [])

  const ctxItems: ContextMenuItem[] = useMemo(() => [
    { label: t('chat.menuCopy'), icon: <Copy size={14} />, onClick: handleCopy },
    ...(!msg.streaming ? [{ label: t('chat.menuRegenerate'), icon: <RefreshCw size={14} />, onClick: handleRegenerate }] : []),
  ], [handleCopy, handleRegenerate, msg.streaming])

  return (
    <div
      style={{ maxWidth: '85%', alignSelf: 'flex-start', position: 'relative' }}
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      onContextMenu={msg.streaming ? undefined : (e) => { e.preventDefault(); setCtxMenu({ x: e.clientX, y: e.clientY }) }}
    >
      {ctxMenu && (
        <ContextMenu x={ctxMenu.x} y={ctxMenu.y} items={ctxItems} onClose={() => setCtxMenu(null)} />
      )}
      <div className="msg-role-label" style={{
        fontSize: 11, fontWeight: 600, marginBottom: 4,
        color: isSubAgent ? 'var(--color-info)' : 'var(--color-success)',
        display: 'flex', alignItems: 'center', gap: 6,
      }}>
        {isSubAgent ? `Agent: ${msg.agentID}` : 'Assistant'}
        {msg.streaming && (
          <span style={{ fontFamily: 'var(--font-mono)', fontSize: 10, color: 'var(--color-warning)' }}>
            writing...
          </span>
        )}
        {}
        {!msg.streaming && msg.content && (
          <div style={{ marginLeft: 'auto', display: 'flex', gap: 4, opacity: hovered || copied ? 1 : 0, transition: 'opacity 0.15s ease' }}>
            <button
              onClick={handleRegenerate}
              title={t('chat.regenerate')}
              style={{
                padding: '1px 6px', borderRadius: 3,
                background: 'transparent',
                border: '1px solid var(--color-border)',
                color: 'var(--text-tertiary)',
                cursor: 'pointer', fontSize: 10, fontFamily: 'var(--font-mono)',
              }}
            >
              ⟳ Regenerate
            </button>
            <button
              onClick={handleCopy}
              title={t('chat.title.copyMessage')}
              style={{
                padding: '1px 6px', borderRadius: 3,
                background: copied ? 'rgba(34,197,94,0.15)' : 'transparent',
                border: '1px solid var(--color-border)',
                color: copied ? 'var(--color-success)' : 'var(--text-tertiary)',
                cursor: 'pointer', fontSize: 10, fontFamily: 'var(--font-mono)',
              }}
            >
              {copied ? '✓ Copied' : 'Copy'}
            </button>
          </div>
        )}
      </div>
      <div style={{
        padding: 'var(--spacing-sm) var(--spacing-md)',
        borderRadius: 'var(--radius-lg)',
        background: 'var(--color-card)',
        color: 'var(--text-primary)',
        lineHeight: 1.6,
        fontSize: 'var(--font-size-base)',
        textAlign: 'left',
      }}>
        <MessageContent content={msg.content || '...'} streaming={!!msg.streaming} />
        {msg.timestamp && !msg.streaming && (
          <span style={{ fontSize: 10, color: 'var(--text-tertiary)', marginTop: 2, marginLeft: 2, display: 'flex', alignItems: 'center', gap: 4 }}>
            {formatTimestamp(msg.timestamp)}
            {msg.responseDuration && msg.responseDuration >= 1 && (
              <span style={{ fontFamily: 'var(--font-mono)', opacity: 0.7 }}>
                · {msg.responseDuration}s
              </span>
            )}
          </span>
        )}
      </div>
    </div>
  )
}

function ToolMessage({ msg }: { msg: ChatMessage }) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(!!msg.isError)
  const [copied, setCopied] = useState(false)
  const [elapsedSec, setElapsedSec] = useState(0)

  useEffect(() => {
    if (!msg.streaming || !msg.timestamp) return
    const update = () => setElapsedSec(Math.max(0, Math.round((Date.now() - msg.timestamp) / 1000)))
    update()
    const timer = setInterval(update, 1000)
    return () => clearInterval(timer)
  }, [msg.streaming, msg.timestamp])

  const formatDuration = (sec: number) => {
    if (sec < 60) return `${sec}s`
    const m = Math.floor(sec / 60)
    const s = sec % 60
    return s > 0 ? `${m}m ${s}s` : `${m}m`
  }

  const isCommandTool = ['run_command', 'start_command', 'bash', 'powershell'].includes(msg.toolName || '')
  const MAX_RESULT_LINES = 200
  const resultLines = msg.content ? msg.content.split('\n') : []
  const truncatedResult = resultLines.length > MAX_RESULT_LINES
    ? resultLines.slice(0, MAX_RESULT_LINES).join('\n') + `\n\n... (${resultLines.length - MAX_RESULT_LINES} more lines, click Copy for full output)`
    : msg.content

  const handleCopyResult = useCallback(() => {
    navigator.clipboard.writeText(msg.content || '').then(() => {
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    }).catch(() => {})
  }, [msg.content])

  const prettifiedName = msg.toolName?.replace(/_/g, ' ').replace(/\b\w/g, c => c.toUpperCase()) || 'Tool'
  const displayName = msg.toolDisplayName || ''
  const detail = msg.toolDetail || ''

  const title = isCommandTool
    ? (displayName ? `${displayName}` : prettifiedName)
    : (displayName || prettifiedName)

  const showCommandBlock = isCommandTool && detail && expanded
  const commandContent = detail

  return (
    <div style={{ alignSelf: 'flex-start', maxWidth: '80%', marginTop: 4, marginBottom: 4, width: '100%' }}>
      <div style={{
        display: 'flex', alignItems: 'center', gap: 6,
        padding: '6px 10px',
        borderRadius: 'var(--radius-md)',
        background: msg.isError ? 'rgba(220, 38, 38, 0.12)' : 'rgba(59, 130, 246, 0.08)',
        border: `1px solid ${msg.isError ? 'rgba(220, 38, 38, 0.25)' : 'rgba(59, 130, 246, 0.2)'}`,
        fontSize: 12,
        cursor: (msg.content || commandContent) ? 'pointer' : 'default',
        userSelect: 'none',
      }} onClick={() => (msg.content || commandContent) && setExpanded(!expanded)}>
        {}
        {msg.streaming ? (
          <span style={{
            display: 'inline-block',
            width: 14, height: 14,
            border: '2px solid var(--color-border)',
            borderTopColor: 'var(--color-info)',
            borderRadius: '50%',
            animation: 'spin 0.8s linear infinite',
            flexShrink: 0,
          }} />
        ) : msg.isError ? (
          <span style={{ color: '#ef4444', fontSize: 12 }}>✕</span>
        ) : (
          <span style={{ color: 'var(--color-success)', fontSize: 12 }}>✓</span>
        )}

        {}
        <span style={{
          fontWeight: 600,
          color: msg.isError ? '#f87171' : 'var(--color-info)',
        }}>
          {title}
        </span>

        {}
        {isCommandTool && displayName && (
          <span style={{ color: 'var(--text-tertiary)', fontSize: 10, fontStyle: 'italic' }}>
            ({prettifiedName})
          </span>
        )}

        {}
        {!isCommandTool && detail && (
          <span style={{
            color: 'var(--text-tertiary)',
            fontFamily: 'var(--font-mono)',
            fontSize: 11,
            overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' as const,
            maxWidth: 300,
          }}>
            {detail}
          </span>
        )}

        {}
        {isCommandTool && !expanded && commandContent && (
          <span style={{
            color: 'var(--text-tertiary)',
            fontFamily: 'var(--font-mono)',
            fontSize: 11,
            overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' as const,
            maxWidth: 250,
          }}>
            {commandContent.split('\n')[0]}
          </span>
        )}

        {msg.streaming && (
          <span style={{ fontFamily: 'var(--font-mono)', fontSize: 10, color: 'var(--color-warning)' }}>
            {elapsedSec > 0 ? `running... ${formatDuration(elapsedSec)}` : 'running...'}
          </span>
        )}

        {}
        {!msg.streaming && msg.toolDurationSec && msg.toolDurationSec >= 2 && (
          <span style={{ fontFamily: 'var(--font-mono)', fontSize: 10, color: 'var(--text-tertiary)' }}>
            {formatDuration(msg.toolDurationSec)}
          </span>
        )}

        {}
        {msg.content && !msg.streaming && !expanded && (
          <span style={{ fontFamily: 'var(--font-mono)', fontSize: 10, color: 'var(--text-tertiary)' }}>
            {resultLines.length > 1 ? `${resultLines.length} lines` : `${msg.content.length} chars`}
          </span>
        )}

        {(msg.content || commandContent) && !msg.streaming && (
          <span style={{ color: 'var(--text-tertiary)', fontSize: 10 }}>
            {expanded ? '▲' : '▼'}
          </span>
        )}
      </div>

      {}
      {expanded && (
        <>
          {}
          {showCommandBlock && (
            <div className="tool-cmd-block" style={{
              marginTop: 4,
              borderRadius: 'var(--radius-md)',
              overflow: 'hidden',
            }}>
              <div className="tool-cmd-header" style={{
                padding: '4px 10px',
                fontSize: 10,
                fontFamily: 'var(--font-mono)',
              }}>
                {prettifiedName}
              </div>
              <pre style={{
                margin: 0, padding: '8px 10px',
                fontFamily: 'var(--font-mono)', fontSize: 12,
                whiteSpace: 'pre-wrap', wordBreak: 'break-word', lineHeight: 1.5,
              }}>
                {commandContent}
              </pre>
            </div>
          )}

          {}
          {msg.content && (
            <div style={{ marginTop: 4, position: 'relative' }}>
              <div className={`tool-result-block ${msg.isError ? 'tool-result-error' : ''}`} style={{
                padding: '8px 10px',
                borderRadius: 'var(--radius-md)',
                maxHeight: 300, overflowY: 'auto',
                fontFamily: 'var(--font-mono)', fontSize: 12,
                whiteSpace: 'pre-wrap', wordBreak: 'break-word', lineHeight: 1.5,
                textAlign: 'left',
              }}>
                {truncatedResult || msg.content}
              </div>
              {}
              <button
                onClick={(e) => { e.stopPropagation(); handleCopyResult() }}
                title={t('chat.copyResult')}
                style={{
                  position: 'absolute', top: 4, right: 4,
                  padding: '2px 8px', borderRadius: 3,
                  background: copied ? 'rgba(34,197,94,0.15)' : 'var(--color-hover)',
                  border: '1px solid var(--color-border)',
                  color: copied ? 'var(--color-success)' : 'var(--text-secondary)',
                  cursor: 'pointer', fontSize: 10, fontFamily: 'var(--font-mono)',
                }}
              >
                {copied ? '✓ Copied' : 'Copy'}
              </button>
            </div>
          )}
        </>
      )}
    </div>
  )
}

function ErrorMessage({ msg }: { msg: ChatMessage }) {
  const { t } = useTranslation()
  const [copied, setCopied] = useState(false)
  const handleCopy = useCallback(() => {
    navigator.clipboard.writeText(msg.content).then(() => {
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    }).catch(() => {})
  }, [msg.content])

  return (
    <div style={{
      padding: 'var(--spacing-sm) var(--spacing-md)',
      borderRadius: 'var(--radius-md)',
      background: 'rgba(239, 68, 68, 0.1)',
      border: '1px solid var(--color-error)',
      color: 'var(--color-error)',
      fontSize: 'var(--font-size-base)', lineHeight: 1.6,
      position: 'relative',
    }}>
      {msg.content}
      <button
        onClick={handleCopy}
        title={t('chat.copyError')}
        style={{
          position: 'absolute', top: 4, right: 4,
          padding: '1px 6px', borderRadius: 3,
          background: copied ? 'rgba(34,197,94,0.15)' : 'transparent',
          border: '1px solid var(--color-border)',
          color: copied ? 'var(--color-success)' : 'var(--text-tertiary)',
          cursor: 'pointer', fontSize: 10, fontFamily: 'var(--font-mono)',
        }}
      >
        {copied ? '✓' : 'Copy'}
      </button>
    </div>
  )
}

function SystemMessage({ msg }: { msg: ChatMessage }) {
  if (msg.runSummary) return <RunSummaryCard data={msg.runSummary} />
  return (
    <div style={{
      padding: '4px 12px',
      color: 'var(--text-tertiary)',
      fontSize: 'var(--font-size-small)', fontStyle: 'italic',
      textAlign: 'center',
    }}>
      {msg.content}
    </div>
  )
}

function RunSummaryCard({ data }: { data: RunSummaryData }) {
  const { t } = useTranslation()
  const items: { label: string; value: string; variant?: 'error' }[] = []
  const dur = data.durationSec >= 60
    ? `${Math.floor(data.durationSec / 60)}m ${data.durationSec % 60}s`
    : `${data.durationSec}s`
  items.push({ label: t('chat.runStatDuration'), value: dur })
  if (data.toolCalls > 0) items.push({ label: t('chat.runStatTools'), value: String(data.toolCalls) })
  if (data.filesEdited && data.filesEdited > 0) items.push({ label: t('chat.runStatFiles'), value: String(data.filesEdited) })
  if (data.errors > 0) items.push({ label: t('chat.runStatErrors'), value: String(data.errors), variant: 'error' })
  const totalTokens = (data.inputTokens ?? 0) + (data.outputTokens ?? 0)
  if (totalTokens > 0) {
    items.push({ label: t('chat.runStatTokens'), value: totalTokens >= 1000 ? `${(totalTokens / 1000).toFixed(1)}k` : String(totalTokens) })
  }
  return (
    <div style={{
      display: 'flex', alignItems: 'center', gap: '2px', flexWrap: 'wrap',
      padding: '5px 12px', margin: '2px 0 6px',
    }}>
      {items.map((item, i) => (
        <span key={item.label} style={{ display: 'inline-flex', alignItems: 'center' }}>
          {i > 0 && <span style={{ color: 'var(--color-border)', margin: '0 7px' }}>·</span>}
          <span style={{ fontSize: 'var(--font-size-small)', color: 'var(--text-tertiary)' }}>{item.label}</span>
          <span style={{
            fontSize: 'var(--font-size-small)', fontWeight: 600, marginLeft: '3px',
            color: item.variant === 'error' ? 'var(--color-error)' : 'var(--text-secondary)',
          }}>{item.value}</span>
        </span>
      ))}
    </div>
  )
}
