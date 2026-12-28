/// The Room tab of the phone app: the Room stream (human, agent and system
/// rows), the roster rail with status and badges, the open approval cards,
/// the board digest and the composer that posts as the human. Tapping an
/// agent opens [AgentPanelScreen]; the app bar's action opens the spawn
/// sheet. The frame contract is docs/guide/mobile.md, "Room and agents".
library;

import 'package:flutter/material.dart';
import 'package:flutter_markdown_plus/flutter_markdown_plus.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/l10n/app_localizations.dart';
import '../../core/models/fleet.dart';
import '../../core/providers/connection_provider.dart';
import '../../core/providers/fleet_provider.dart';
import '../../core/theme/app_theme.dart';
import 'agent_panel.dart';
import 'spawn_sheet.dart';

class RoomScreen extends ConsumerStatefulWidget {
  const RoomScreen({super.key});

  @override
  ConsumerState<RoomScreen> createState() => _RoomScreenState();
}

class _RoomScreenState extends ConsumerState<RoomScreen> {
  final _text = TextEditingController();
  final _scroll = ScrollController();
  String _to = '';
  bool _atBottom = true;

  @override
  void initState() {
    super.initState();
    _scroll.addListener(() {
      if (!_scroll.hasClients) return;
      final pos = _scroll.position;
      _atBottom = pos.pixels >= pos.maxScrollExtent - 80;
    });
    // Whether this tab is the one shown (and its posts therefore "seen") is
    // the shell's call (ConnectedShell._syncSeen): the screen stays alive
    // offstage in the IndexedStack and must not claim to be seen.
  }

  @override
  void dispose() {
    _text.dispose();
    _scroll.dispose();
    super.dispose();
  }

  void _scheduleScrollToBottom() {
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted || !_scroll.hasClients) return;
      _scroll.animateTo(
        _scroll.position.maxScrollExtent,
        duration: AppMotion.base,
        curve: AppMotion.standard,
      );
    });
  }

  void _send() {
    final text = _text.text;
    if (text.trim().isEmpty) return;
    ref.read(fleetProvider.notifier).post(text, agent: _to);
    _text.clear();
    setState(() => _to = '');
  }

  void _openAgent(FleetAgent agent) {
    Navigator.of(context).push(
      MaterialPageRoute(
        builder: (_) => AgentPanelScreen(agentName: agent.name),
      ),
    );
  }

  /// Room mode on (/room) at once; off (/room close) only after a confirm -
  /// the Room, its board and roster are deleted.
  Future<void> _toggleRoomMode() async {
    final fleet = ref.read(fleetProvider);
    if (!fleet.roomOn) {
      ref.read(fleetProvider.notifier).roomMode(on: true);
      return;
    }
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(t('room.mode.off')),
        content: Text(t('room.mode.off_confirm')),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: Text(t('common.cancel')),
          ),
          FilledButton(
            key: const ValueKey('room-mode-confirm'),
            onPressed: () => Navigator.pop(ctx, true),
            child: Text(t('room.mode.off')),
          ),
        ],
      ),
    );
    if (ok == true) ref.read(fleetProvider.notifier).roomMode(on: false);
  }

  /// Names the Room (/room setname): the name box opens prefilled with the
  /// current name; an empty answer changes nothing.
  Future<void> _renameRoom() async {
    final controller = TextEditingController(
      text: ref.read(fleetProvider).roomName,
    );
    final name = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(t('room.rename')),
        content: TextField(
          key: const ValueKey('room-name-field'),
          controller: controller,
          autofocus: true,
          maxLength: 64,
          decoration: InputDecoration(labelText: t('room.name_label')),
          onSubmitted: (v) => Navigator.pop(ctx, v),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx),
            child: Text(t('common.cancel')),
          ),
          FilledButton(
            key: const ValueKey('room-name-save'),
            onPressed: () => Navigator.pop(ctx, controller.text),
            child: Text(t('room.rename_save')),
          ),
        ],
      ),
    );
    if (name != null && name.trim().isNotEmpty) {
      ref.read(fleetProvider.notifier).renameRoom(name);
    }
  }

  @override
  Widget build(BuildContext context) {
    final fleet = ref.watch(fleetProvider);
    final conn = ref.watch(connectionProvider);
    final online = conn.status == ConnectionStatus.connected;
    ref.listen<FleetState>(fleetProvider, (prev, next) {
      if (prev?.posts.length != next.posts.length && _atBottom) {
        _scheduleScrollToBottom();
      }
    });

    final subtitle = StringBuffer();
    subtitle.write(t('room.agents', args: {'n': '${fleet.agents.length}'}));
    if (fleet.working > 0) {
      subtitle.write(
        ' · ${t('room.working', args: {'n': '${fleet.working}'})}',
      );
    }
    if (fleet.unread > 0) {
      subtitle.write(' · ${t('room.unread', args: {'n': '${fleet.unread}'})}');
    }
    if (fleet.approvals.isNotEmpty) {
      subtitle.write(
        ' · ${t('room.approvals', args: {'n': '${fleet.approvals.length}'})}',
      );
    }

    return Scaffold(
      appBar: AppBar(
        title: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(
              fleet.roomName.isEmpty
                  ? t('room.title')
                  : '${t('room.title')} · ${fleet.roomName}',
              key: const ValueKey('room-title'),
            ),
            Text(
              subtitle.toString(),
              style: TextStyle(fontSize: 12, color: AppColors.textMuted),
              overflow: TextOverflow.ellipsis,
            ),
          ],
        ),
        actions: [
          IconButton(
            key: const ValueKey('room-mode'),
            tooltip: fleet.roomOn ? t('room.mode.off') : t('room.mode.on'),
            icon: Icon(
              fleet.roomOn ? Icons.meeting_room : Icons.meeting_room_outlined,
            ),
            onPressed: online ? _toggleRoomMode : null,
          ),
          IconButton(
            key: const ValueKey('room-rename'),
            tooltip: t('room.rename'),
            icon: const Icon(Icons.edit_outlined),
            onPressed: online ? _renameRoom : null,
          ),
          IconButton(
            key: const ValueKey('room-spawn'),
            tooltip: t('room.spawn'),
            icon: const Icon(Icons.person_add_alt),
            onPressed: online ? () => openSpawnSheet(context) : null,
          ),
        ],
      ),
      body: Column(
        children: [
          if (!online) const _OfflineStrip(),
          AgentsRail(agents: fleet.agents, onTap: _openAgent),
          if (fleet.approvals.isNotEmpty)
            ApprovalCards(approvals: fleet.approvals, agents: fleet.agents),
          if (fleet.board.isNotEmpty) BoardCard(plans: fleet.board),
          Expanded(child: _buildStream(fleet)),
          SafeArea(
            top: false,
            child: RoomComposer(
              controller: _text,
              to: _to,
              agents: fleet.agents,
              enabled: online && fleet.available != false,
              onToChanged: (v) => setState(() => _to = v),
              onSend: _send,
            ),
          ),
        ],
      ),
    );
  }

  Widget _buildStream(FleetState fleet) {
    if (fleet.available == false) {
      return _Centered(text: t('room.no_room'));
    }
    if (fleet.posts.isEmpty) {
      return _Centered(
        text: fleet.resuming ? t('room.loading') : t('room.empty'),
      );
    }
    return ListView.builder(
      controller: _scroll,
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
      itemCount: fleet.posts.length,
      itemBuilder: (context, i) =>
          RoomPostTile(post: fleet.posts[i], agents: fleet.agents),
    );
  }
}

class _Centered extends StatelessWidget {
  const _Centered({required this.text});
  final String text;

  @override
  Widget build(BuildContext context) {
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: Text(
          text,
          textAlign: TextAlign.center,
          style: TextStyle(color: AppColors.textMuted, fontSize: 13),
        ),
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

/// The status dot and word of an agent, shared by the rail, the cards and
/// the panel.
class AgentStatusDot extends StatelessWidget {
  const AgentStatusDot({super.key, required this.status, this.size = 8});
  final String status;
  final double size;

  @override
  Widget build(BuildContext context) {
    final color = switch (status) {
      'working' => AppColors.accent,
      'failed' || 'unavailable' => AppColors.danger,
      _ => AppColors.textMuted,
    };
    return Container(
      width: size,
      height: size,
      decoration: BoxDecoration(
        color: color,
        shape: status == 'working' ? BoxShape.circle : BoxShape.circle,
      ),
    );
  }
}

String agentStatusWord(FleetAgent a) => t('room.status.${a.statusWord}');

/// The roster as a horizontal rail: one chip per agent (status dot, name,
/// unread and approval badges); the Room host first, home next.
class AgentsRail extends StatelessWidget {
  const AgentsRail({super.key, required this.agents, required this.onTap});
  final List<FleetAgent> agents;
  final void Function(FleetAgent) onTap;

  @override
  Widget build(BuildContext context) {
    if (agents.isEmpty) return const SizedBox.shrink();
    final ordered = [...agents]
      ..sort((a, b) {
        final ra = a.isRoom ? 0 : (a.home ? 1 : 2);
        final rb = b.isRoom ? 0 : (b.home ? 1 : 2);
        return ra != rb ? ra.compareTo(rb) : a.name.compareTo(b.name);
      });
    return SizedBox(
      height: 44,
      child: ListView.separated(
        scrollDirection: Axis.horizontal,
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
        itemCount: ordered.length,
        separatorBuilder: (_, __) => const SizedBox(width: 8),
        itemBuilder: (context, i) {
          final a = ordered[i];
          return _AgentChip(agent: a, onTap: () => onTap(a));
        },
      ),
    );
  }
}

class _AgentChip extends StatelessWidget {
  const _AgentChip({required this.agent, required this.onTap});
  final FleetAgent agent;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final label = agent.isRoom ? t('room.host') : agent.name;
    final badges = StringBuffer();
    if (agent.unread > 0) badges.write(' ①${agent.unread}');
    if (agent.approvals > 0) badges.write(' ⚠${agent.approvals}');
    return Material(
      color: AppColors.surface,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(16),
        side: BorderSide(color: AppColors.border),
      ),
      child: InkWell(
        key: ValueKey('room-agent-${agent.name}'),
        borderRadius: BorderRadius.circular(16),
        onTap: onTap,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              AgentStatusDot(status: agent.status),
              const SizedBox(width: 6),
              Text(
                label,
                style: TextStyle(
                  fontSize: 13,
                  color: agent.working
                      ? AppColors.textPrimary
                      : AppColors.textSecondary,
                  fontWeight: agent.working ? FontWeight.w600 : FontWeight.w500,
                ),
              ),
              if (badges.isNotEmpty)
                Text(
                  badges.toString(),
                  style: TextStyle(
                    fontSize: 12,
                    color: AppColors.warning,
                    fontWeight: FontWeight.w700,
                  ),
                ),
            ],
          ),
        ),
      ),
    );
  }
}

/// The open approval cards of every agent, each with Allow / Deny: the
/// decision reaches that agent's pending approval only.
class ApprovalCards extends ConsumerWidget {
  const ApprovalCards({
    super.key,
    required this.approvals,
    required this.agents,
    this.onlyAgent,
  });
  final List<AgentApprovalCard> approvals;
  final List<FleetAgent> agents;
  final String? onlyAgent;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final cards = onlyAgent == null
        ? approvals
        : approvals.where((c) => c.agent == onlyAgent).toList();
    if (cards.isEmpty) return const SizedBox.shrink();
    return Column(
      children: [
        for (final c in cards)
          Container(
            key: ValueKey('room-approval-${c.id}'),
            width: double.infinity,
            margin: const EdgeInsets.fromLTRB(12, 8, 12, 0),
            padding: const EdgeInsets.all(12),
            decoration: BoxDecoration(
              color: AppColors.surface,
              border: Border.all(
                color: AppColors.warning.withValues(alpha: 0.6),
              ),
              borderRadius: BorderRadius.circular(12),
            ),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    Icon(
                      Icons.shield_outlined,
                      size: 16,
                      color: AppColors.warning,
                    ),
                    const SizedBox(width: 6),
                    Expanded(
                      child: Text(
                        t('room.approval_title', args: {'agent': c.agent}),
                        style: TextStyle(
                          fontSize: 13,
                          fontWeight: FontWeight.w600,
                          color: AppColors.textPrimary,
                        ),
                      ),
                    ),
                  ],
                ),
                const SizedBox(height: 4),
                Text(
                  c.toolName,
                  style: TextStyle(
                    fontSize: 13,
                    fontFamily: AppFonts.mono,
                    color: AppColors.textPrimary,
                  ),
                ),
                if (c.input.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.only(top: 2),
                    child: Text(
                      c.input,
                      maxLines: 4,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 12,
                        fontFamily: AppFonts.mono,
                        color: AppColors.textSecondary,
                      ),
                    ),
                  ),
                const SizedBox(height: 8),
                Row(
                  mainAxisAlignment: MainAxisAlignment.end,
                  children: [
                    TextButton(
                      key: ValueKey('room-reject-${c.id}'),
                      onPressed: () => ref
                          .read(fleetProvider.notifier)
                          .decide(c.agent, c.id, approve: false),
                      child: Text(t('room.reject')),
                    ),
                    const SizedBox(width: 8),
                    FilledButton(
                      key: ValueKey('room-approve-${c.id}'),
                      onPressed: () => ref
                          .read(fleetProvider.notifier)
                          .decide(c.agent, c.id, approve: true),
                      child: Text(t('room.approve')),
                    ),
                  ],
                ),
              ],
            ),
          ),
      ],
    );
  }
}

/// The board digest: one line per plan with its task counts by state.
class BoardCard extends StatelessWidget {
  const BoardCard({super.key, required this.plans});
  final List<BoardPlan> plans;

  @override
  Widget build(BuildContext context) {
    return Container(
      width: double.infinity,
      margin: const EdgeInsets.fromLTRB(12, 8, 12, 0),
      padding: const EdgeInsets.all(10),
      decoration: BoxDecoration(
        color: AppColors.surface,
        border: Border.all(color: AppColors.border),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            t('room.board'),
            style: TextStyle(
              fontSize: 11,
              fontWeight: FontWeight.w700,
              letterSpacing: 0.8,
              color: AppColors.textMuted,
            ),
          ),
          for (final p in plans)
            Padding(
              padding: const EdgeInsets.only(top: 4),
              child: Row(
                children: [
                  Expanded(
                    child: Text(
                      p.subject.isEmpty ? p.id : p.subject,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 13,
                        color: AppColors.textPrimary,
                      ),
                    ),
                  ),
                  const SizedBox(width: 8),
                  Text(
                    '${p.done}/${p.total}${p.state.isNotEmpty ? ' · ${p.state}' : ''}',
                    style: TextStyle(fontSize: 12, color: AppColors.textMuted),
                  ),
                ],
              ),
            ),
        ],
      ),
    );
  }
}

/// One row of the Room stream: "name  text" for a human or an agent (the
/// Room host reads as "room · host"), a dim italic line for system rows.
class RoomPostTile extends StatelessWidget {
  const RoomPostTile({super.key, required this.post, this.agents = const []});
  final RoomPost post;
  final List<FleetAgent> agents;

  @override
  Widget build(BuildContext context) {
    if (post.fromSystem) {
      return Padding(
        padding: const EdgeInsets.symmetric(vertical: 4),
        child: Text(
          post.text,
          style: TextStyle(
            fontSize: 12,
            fontStyle: FontStyle.italic,
            color: AppColors.textMuted,
          ),
        ),
      );
    }
    final isHuman = post.fromHuman;
    final isHost = agents.any((a) => a.name == post.from && a.isRoom);
    final name = isHuman
        ? t('room.you')
        : (isHost ? t('room.host') : post.from);
    final nameColor = isHuman
        ? AppColors.accent
        : (post.mentionsHuman ? AppColors.warning : AppColors.textSecondary);
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 6),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Text(
                '${post.urgent ? '⚠ ' : ''}$name${post.urgent ? ' · ${t('room.urgent')}' : ''}',
                style: TextStyle(
                  fontSize: 12,
                  fontWeight: FontWeight.w700,
                  color: post.urgent ? AppColors.warning : nameColor,
                ),
              ),
              if (post.inReplyTo != null) ...[
                const SizedBox(width: 6),
                Text(
                  t('room.reply_to', args: {'id': '${post.inReplyTo}'}),
                  style: TextStyle(fontSize: 11, color: AppColors.textMuted),
                ),
              ],
              const Spacer(),
              if (post.at.isNotEmpty) _TimeText(at: post.at),
            ],
          ),
          const SizedBox(height: 2),
          MarkdownBody(
            data: post.text,
            selectable: true,
            shrinkWrap: true,
            styleSheet: MarkdownStyleSheet(
              p: TextStyle(
                fontSize: 14,
                color: AppColors.textPrimary,
                height: 1.4,
              ),
              code: TextStyle(
                fontFamily: AppFonts.mono,
                fontSize: 12,
                backgroundColor: AppColors.surfaceMuted,
              ),
              a: TextStyle(color: AppColors.accent),
            ),
          ),
        ],
      ),
    );
  }
}

class _TimeText extends StatelessWidget {
  const _TimeText({required this.at});
  final String at;

  @override
  Widget build(BuildContext context) {
    final parsed = DateTime.tryParse(at);
    final local = parsed?.toLocal();
    final text = local == null
        ? ''
        : '${local.hour.toString().padLeft(2, '0')}:${local.minute.toString().padLeft(2, '0')}';
    return Text(
      text,
      style: TextStyle(fontSize: 11, color: AppColors.textMuted),
    );
  }
}

/// The Room composer: the text, an optional addressee (the `@agent` the host
/// turns the post into) and Send.
class RoomComposer extends StatelessWidget {
  const RoomComposer({
    super.key,
    required this.controller,
    required this.to,
    required this.agents,
    required this.enabled,
    required this.onToChanged,
    required this.onSend,
  });
  final TextEditingController controller;
  final String to;
  final List<FleetAgent> agents;
  final bool enabled;
  final ValueChanged<String> onToChanged;
  final VoidCallback onSend;

  @override
  Widget build(BuildContext context) {
    final targets = agents.where((a) => !a.isRoom && !a.home).toList();
    return Container(
      padding: const EdgeInsets.fromLTRB(12, 6, 8, 6),
      decoration: BoxDecoration(
        color: AppColors.surface,
        border: Border(top: BorderSide(color: AppColors.border)),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.end,
        children: [
          if (targets.isNotEmpty)
            PopupMenuButton<String>(
              key: const ValueKey('room-to'),
              tooltip: t('room.to'),
              onSelected: onToChanged,
              itemBuilder: (_) => [
                PopupMenuItem(value: '', child: Text(t('room.everyone'))),
                for (final a in targets)
                  PopupMenuItem(value: a.name, child: Text('@${a.name}')),
              ],
              child: Padding(
                padding: const EdgeInsets.all(8),
                child: Text(
                  to.isEmpty ? '@' : '@$to',
                  style: TextStyle(
                    fontSize: 13,
                    fontWeight: FontWeight.w600,
                    color: to.isEmpty ? AppColors.textMuted : AppColors.accent,
                  ),
                ),
              ),
            ),
          Expanded(
            child: TextField(
              key: const ValueKey('room-input'),
              controller: controller,
              enabled: enabled,
              minLines: 1,
              maxLines: 5,
              textInputAction: TextInputAction.newline,
              onSubmitted: (_) => onSend(),
              style: TextStyle(fontSize: 14, color: AppColors.textPrimary),
              decoration: InputDecoration(
                isDense: true,
                border: InputBorder.none,
                hintText: t('room.composer'),
                hintStyle: TextStyle(color: AppColors.textMuted, fontSize: 13),
              ),
            ),
          ),
          IconButton(
            key: const ValueKey('room-send'),
            tooltip: t('room.send'),
            onPressed: enabled ? onSend : null,
            icon: const Icon(Icons.send),
          ),
        ],
      ),
    );
  }
}
