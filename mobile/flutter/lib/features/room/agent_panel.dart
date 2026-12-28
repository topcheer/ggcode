/// One agent's panel: its live transcript (the ring items folded into
/// blocks), its approval cards, a Reply box that reaches the agent directly
/// and a close action (a working agent asks for confirmation - closing
/// cancels its run). Opening the panel focuses the agent on the host (the
/// badges stop counting), the back button returns the focus to the Room.
library;

import 'package:flutter/material.dart';
import 'package:flutter_markdown_plus/flutter_markdown_plus.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/l10n/app_localizations.dart';
import '../../core/models/fleet.dart';
import '../../core/providers/connection_provider.dart';
import '../../core/providers/fleet_provider.dart';
import '../../core/theme/app_theme.dart';
import 'room_screen.dart' show AgentStatusDot, ApprovalCards, agentStatusWord;
import 'transcript_blocks.dart';

class AgentPanelScreen extends ConsumerStatefulWidget {
  const AgentPanelScreen({super.key, required this.agentName});
  final String agentName;

  @override
  ConsumerState<AgentPanelScreen> createState() => _AgentPanelScreenState();
}

class _AgentPanelScreenState extends ConsumerState<AgentPanelScreen> {
  final _reply = TextEditingController();
  final _scroll = ScrollController();
  late final FleetNotifier _fleet;
  bool _atBottom = true;

  @override
  void initState() {
    super.initState();
    // Riverpod forbids ref in dispose: the notifier is kept from here.
    _fleet = ref.read(fleetProvider.notifier);
    _scroll.addListener(() {
      if (!_scroll.hasClients) return;
      final pos = _scroll.position;
      _atBottom = pos.pixels >= pos.maxScrollExtent - 80;
    });
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) _fleet.setFocus(widget.agentName);
    });
  }

  @override
  void dispose() {
    // Back to the Room view: the host's focus follows, the next resume pages
    // this agent from where the panel stopped. The send runs after the frame.
    final fleet = _fleet;
    if (fleet.focusedAgent == widget.agentName) {
      Future.microtask(() {
        if (fleet.focusedAgent == widget.agentName) fleet.setFocus('');
      });
    }
    _reply.dispose();
    _scroll.dispose();
    super.dispose();
  }

  void _send() {
    final text = _reply.text;
    if (text.trim().isEmpty) return;
    ref.read(fleetProvider.notifier).reply(widget.agentName, text);
    _reply.clear();
  }

  Future<void> _close(FleetAgent agent) async {
    final notifier = ref.read(fleetProvider.notifier);
    if (agent.working) {
      final confirmed = await showDialog<bool>(
        context: context,
        builder: (ctx) => AlertDialog(
          title: Text(t('room.close_confirm_title', args: {'agent': agent.name})),
          content: Text(t('room.close_confirm_body')),
          actions: [
            TextButton(
              onPressed: () => Navigator.of(ctx).pop(false),
              child: Text(t('chat.cancel')),
            ),
            FilledButton(
              onPressed: () => Navigator.of(ctx).pop(true),
              child: Text(t('room.force')),
            ),
          ],
        ),
      );
      if (confirmed != true) return;
      notifier.close(agent.name, force: true);
    } else {
      notifier.close(agent.name);
    }
    if (mounted) Navigator.of(context).maybePop();
  }

  @override
  Widget build(BuildContext context) {
    final fleet = ref.watch(fleetProvider);
    final conn = ref.watch(connectionProvider);
    final online = conn.status == ConnectionStatus.connected;
    final agent = fleet.agent(widget.agentName);
    final items = fleet.transcripts[widget.agentName] ?? const [];
    ref.listen<FleetState>(fleetProvider, (prev, next) {
      final before = prev?.transcripts[widget.agentName]?.length ?? 0;
      if (next.transcripts[widget.agentName]?.length != before && _atBottom) {
        WidgetsBinding.instance.addPostFrameCallback((_) {
          if (!mounted || !_scroll.hasClients) return;
          _scroll.animateTo(_scroll.position.maxScrollExtent,
              duration: AppMotion.base, curve: AppMotion.standard);
        });
      }
    });

    final title = agent?.isRoom == true ? t('room.host') : widget.agentName;
    final sub = StringBuffer();
    if (agent != null) {
      sub.write(agentStatusWord(agent));
      if (agent.inflight.isNotEmpty) sub.write(' · ${agent.inflight}');
      if (agent.reason.isNotEmpty) sub.write(' · ${agent.reason}');
      if (agent.model.isNotEmpty) sub.write(' · ${agent.model}');
    }
    final blocks = foldTranscript(items);

    return Scaffold(
      appBar: AppBar(
        leading: IconButton(
          key: const ValueKey('room-back'),
          tooltip: t('room.back_to_room'),
          icon: const Icon(Icons.arrow_back),
          onPressed: () => Navigator.of(context).maybePop(),
        ),
        title: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: [
            Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                if (agent != null) AgentStatusDot(status: agent.status),
                const SizedBox(width: 6),
                Flexible(
                  child: Text(
                    title,
                    overflow: TextOverflow.ellipsis,
                    style: const TextStyle(fontSize: 16),
                  ),
                ),
              ],
            ),
            Text(
              sub.toString(),
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 11, color: AppColors.textMuted),
            ),
          ],
        ),
        actions: [
          if (agent != null && !agent.home)
            IconButton(
              key: const ValueKey('room-close'),
              tooltip: t('room.close'),
              icon: const Icon(Icons.person_remove_outlined),
              onPressed: online ? () => _close(agent) : null,
            ),
        ],
      ),
      body: Column(
        children: [
          if (!online) const _OfflineStrip(),
          Expanded(
            child: blocks.isEmpty
                ? Center(
                    child: Text(
                      t('room.panel_empty'),
                      style: TextStyle(color: AppColors.textMuted, fontSize: 13),
                    ),
                  )
                : ListView.builder(
                    controller: _scroll,
                    padding: const EdgeInsets.symmetric(
                        horizontal: 12, vertical: 8),
                    itemCount: blocks.length,
                    itemBuilder: (context, i) =>
                        TranscriptBlockView(block: blocks[i]),
                  ),
          ),
          ApprovalCards(
            approvals: fleet.approvals,
            agents: fleet.agents,
            onlyAgent: widget.agentName,
          ),
          SafeArea(
            top: false,
            child: Container(
              padding: const EdgeInsets.fromLTRB(12, 6, 8, 6),
              decoration: BoxDecoration(
                color: AppColors.surface,
                border: Border(top: BorderSide(color: AppColors.border)),
              ),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.end,
                children: [
                  Expanded(
                    child: TextField(
                      key: const ValueKey('room-reply'),
                      controller: _reply,
                      enabled: online,
                      minLines: 1,
                      maxLines: 5,
                      style: TextStyle(fontSize: 14, color: AppColors.textPrimary),
                      decoration: InputDecoration(
                        isDense: true,
                        border: InputBorder.none,
                        hintText: t('room.reply_hint', args: {'agent': title}),
                        hintStyle:
                            TextStyle(color: AppColors.textMuted, fontSize: 13),
                      ),
                    ),
                  ),
                  IconButton(
                    key: const ValueKey('room-reply-send'),
                    tooltip: t('room.send'),
                    onPressed: online ? _send : null,
                    icon: const Icon(Icons.send),
                  ),
                ],
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class _OfflineStrip extends StatelessWidget {
  const _OfflineStrip();

  @override
  Widget build(BuildContext context) {
    return Container(
      width: double.infinity,
      color: AppColors.warning.withValues(alpha: 0.15),
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
      child: Text(
        t('room.offline'),
        style: TextStyle(color: AppColors.warning, fontSize: 12),
      ),
    );
  }
}

/// One folded block of the transcript: the human's prompt aside, text as
/// markdown, reasoning dim, a tool call as a card with its arguments and -
/// once it returned - its result.
class TranscriptBlockView extends StatelessWidget {
  const TranscriptBlockView({super.key, required this.block});
  final TranscriptBlock block;

  @override
  Widget build(BuildContext context) {
    switch (block) {
      case PromptBlock(:final text):
        return Align(
          alignment: Alignment.centerRight,
          child: Container(
            constraints: const BoxConstraints(maxWidth: 320),
            margin: const EdgeInsets.symmetric(vertical: 6),
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
            decoration: BoxDecoration(
              color: AppColors.accentSoft,
              borderRadius: BorderRadius.circular(14),
            ),
            child: Text(
              text,
              style: TextStyle(fontSize: 13.5, color: AppColors.textPrimary, height: 1.35),
            ),
          ),
        );
      case TextBlock(:final text, :final reasoning):
        return Padding(
          padding: const EdgeInsets.symmetric(vertical: 6),
          child: MarkdownBody(
            data: text,
            selectable: true,
            shrinkWrap: true,
            styleSheet: MarkdownStyleSheet(
              p: TextStyle(
                fontSize: 14,
                height: 1.4,
                color: reasoning ? AppColors.textMuted : AppColors.textPrimary,
                fontStyle: reasoning ? FontStyle.italic : FontStyle.normal,
              ),
              code: TextStyle(
                  fontFamily: AppFonts.mono,
                  fontSize: 12,
                  backgroundColor: AppColors.surfaceMuted),
              a: TextStyle(color: AppColors.accent),
            ),
          ),
        );
      case ToolBlock(:final name, :final args, :final result, :final isError, :final done):
        return Container(
          margin: const EdgeInsets.symmetric(vertical: 4),
          padding: const EdgeInsets.all(10),
          decoration: BoxDecoration(
            color: AppColors.surface,
            border: Border.all(
                color: isError
                    ? AppColors.danger.withValues(alpha: 0.6)
                    : AppColors.border),
            borderRadius: BorderRadius.circular(10),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Icon(
                    done
                        ? (isError ? Icons.error_outline : Icons.check_circle_outline)
                        : Icons.sync,
                    size: 14,
                    color: done
                        ? (isError ? AppColors.danger : AppColors.success)
                        : AppColors.accent,
                  ),
                  const SizedBox(width: 6),
                  Expanded(
                    child: Text(
                      name,
                      style: TextStyle(
                        fontFamily: AppFonts.mono,
                        fontSize: 12.5,
                        fontWeight: FontWeight.w600,
                        color: AppColors.textPrimary,
                      ),
                    ),
                  ),
                ],
              ),
              if (args.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.only(top: 4),
                  child: Text(
                    args,
                    maxLines: 6,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                        fontFamily: AppFonts.mono,
                        fontSize: 11.5,
                        color: AppColors.textSecondary),
                  ),
                ),
              if (result.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.only(top: 4),
                  child: Text(
                    result,
                    maxLines: 8,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                        fontFamily: AppFonts.mono,
                        fontSize: 11.5,
                        color: isError ? AppColors.danger : AppColors.textMuted),
                  ),
                ),
            ],
          ),
        );
    }
  }
}
