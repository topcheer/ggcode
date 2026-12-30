/// The spawn sheet: a new main agent - `role` (lowercase, doubles as the
/// name) and `charter` are required; the model, the workspace (`.` is the
/// host workspace - the same directory as home; empty is a fresh worktree)
/// and a persisted session to resume (the picker searches every workspace
/// with `session_search`) are optional. The answer (`fleet_ack` or
/// `error{spawn_failed}`) is shown by the shell.
library;

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:uuid/uuid.dart';

import '../../core/l10n/app_localizations.dart';
import '../../core/models/fleet.dart';
import '../../core/providers/fleet_provider.dart';
import '../../core/theme/app_theme.dart';

final _roleRe = RegExp(r'^[a-z0-9][a-z0-9-]{0,31}$');

Future<void> openSpawnSheet(BuildContext context) {
  return showModalBottomSheet<void>(
    context: context,
    isScrollControlled: true,
    showDragHandle: true,
    builder: (_) => const SpawnSheet(),
  );
}

class SpawnSheet extends ConsumerStatefulWidget {
  const SpawnSheet({super.key});

  @override
  ConsumerState<SpawnSheet> createState() => _SpawnSheetState();
}

class _SpawnSheetState extends ConsumerState<SpawnSheet> {
  final _form = GlobalKey<FormState>();
  final _role = TextEditingController();
  final _charter = TextEditingController();
  final _model = TextEditingController();
  final _workspace = TextEditingController();
  final _search = TextEditingController();
  SessionHit? _session;
  String _requestId = '';
  bool _searching = false;
  late final FleetNotifier _fleet;

  @override
  void initState() {
    super.initState();
    // Riverpod forbids ref in dispose: the notifier is kept from here.
    _fleet = ref.read(fleetProvider.notifier);
  }

  @override
  void dispose() {
    final id = _requestId;
    if (id.isNotEmpty) {
      Future.microtask(() => _fleet.clearSearch(id));
    }
    _role.dispose();
    _charter.dispose();
    _model.dispose();
    _workspace.dispose();
    _search.dispose();
    super.dispose();
  }

  void _runSearch() {
    final id = const Uuid().v4();
    setState(() {
      _requestId = id;
      _searching = true;
    });
    ref.read(fleetProvider.notifier).searchSessions(_search.text, requestId: id);
  }

  void _pick(SessionHit? hit) {
    setState(() {
      _session = hit;
      if (hit != null) _workspace.text = hit.workspace;
    });
  }

  void _submit() {
    if (!_form.currentState!.validate()) return;
    ref.read(fleetProvider.notifier).spawn(
          role: _role.text,
          charter: _charter.text,
          workspace: _workspace.text,
          model: _model.text,
          sessionId: _session?.sessionId ?? '',
        );
    Navigator.of(context).pop();
  }

  @override
  Widget build(BuildContext context) {
    final fleet = ref.watch(fleetProvider);
    final results = _requestId.isEmpty ? null : fleet.searchResults[_requestId];
    final viewInsets = MediaQuery.viewInsetsOf(context);
    return Padding(
      padding: EdgeInsets.only(bottom: viewInsets.bottom),
      child: SingleChildScrollView(
        padding: const EdgeInsets.fromLTRB(16, 0, 16, 24),
        child: Form(
          key: _form,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                t('room.spawn'),
                style: TextStyle(
                    fontSize: 16,
                    fontWeight: FontWeight.w700,
                    color: AppColors.textPrimary),
              ),
              const SizedBox(height: 12),
              TextFormField(
                key: const ValueKey('spawn-role'),
                controller: _role,
                autocorrect: false,
                decoration: InputDecoration(
                  labelText: t('room.role'),
                  hintText: 'reviewer',
                  helperText: t('room.role_hint'),
                  helperMaxLines: 2,
                ),
                validator: (v) {
                  final s = (v ?? '').trim();
                  if (s.isEmpty) return t('room.role_required');
                  if (!_roleRe.hasMatch(s)) return t('room.role_hint');
                  if (fleet.agent(s) != null) return t('room.role_taken', args: {'role': s});
                  return null;
                },
              ),
              const SizedBox(height: 8),
              TextFormField(
                key: const ValueKey('spawn-charter'),
                controller: _charter,
                minLines: 2,
                maxLines: 5,
                decoration: InputDecoration(
                  labelText: t('room.charter'),
                  hintText: t('room.charter_hint'),
                ),
                validator: (v) =>
                    (v ?? '').trim().isEmpty ? t('room.charter_required') : null,
              ),
              const SizedBox(height: 8),
              TextFormField(
                key: const ValueKey('spawn-model'),
                controller: _model,
                autocorrect: false,
                decoration: InputDecoration(labelText: t('room.model')),
              ),
              const SizedBox(height: 8),
              TextFormField(
                key: const ValueKey('spawn-workspace'),
                controller: _workspace,
                autocorrect: false,
                decoration: InputDecoration(
                  labelText: t('room.workspace'),
                  helperText: t('room.workspace_hint'),
                  helperMaxLines: 2,
                ),
              ),
              const SizedBox(height: 12),
              Text(
                t('room.session'),
                style: TextStyle(
                    fontSize: 12,
                    fontWeight: FontWeight.w600,
                    color: AppColors.textSecondary),
              ),
              Row(
                children: [
                  Expanded(
                    child: Text(
                      _session == null
                          ? t('room.session_none')
                          : (_session!.title.isNotEmpty
                              ? _session!.title
                              : _session!.sessionId),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 13, color: AppColors.textPrimary),
                    ),
                  ),
                  if (_session != null)
                    IconButton(
                      key: const ValueKey('spawn-session-clear'),
                      tooltip: t('room.session_none'),
                      icon: const Icon(Icons.close, size: 18),
                      onPressed: () => _pick(null),
                    ),
                ],
              ),
              TextField(
                key: const ValueKey('spawn-session-search'),
                controller: _search,
                autocorrect: false,
                onSubmitted: (_) => _runSearch(),
                decoration: InputDecoration(
                  isDense: true,
                  prefixIcon: const Icon(Icons.search, size: 18),
                  hintText: t('room.session_search'),
                  suffixIcon: IconButton(
                    key: const ValueKey('spawn-session-go'),
                    icon: const Icon(Icons.arrow_forward, size: 18),
                    onPressed: _runSearch,
                  ),
                ),
              ),
              if (_searching && results == null)
                const Padding(
                  padding: EdgeInsets.only(top: 8),
                  child: LinearProgressIndicator(minHeight: 2),
                ),
              if (results != null) ...[
                const SizedBox(height: 6),
                ConstrainedBox(
                  constraints: const BoxConstraints(maxHeight: 180),
                  child: ListView.builder(
                    shrinkWrap: true,
                    itemCount: results.isEmpty ? 1 : results.length,
                    itemBuilder: (context, i) {
                      if (results.isEmpty) {
                        return Padding(
                          padding: const EdgeInsets.symmetric(vertical: 8),
                          child: Text(
                            t('room.session_none_found'),
                            style: TextStyle(
                                fontSize: 12, color: AppColors.textMuted),
                          ),
                        );
                      }
                      final h = results[i];
                      final chosen = _session?.sessionId == h.sessionId;
                      return ListTile(
                        key: ValueKey('spawn-session-${h.sessionId}'),
                        dense: true,
                        selected: chosen,
                        leading: Icon(
                          chosen ? Icons.radio_button_checked : Icons.radio_button_off,
                          size: 18,
                        ),
                        title: Text(
                          h.title.isNotEmpty ? h.title : h.sessionId,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 13),
                        ),
                        subtitle: Text(
                          h.workspace,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 11, color: AppColors.textMuted),
                        ),
                        onTap: () => _pick(h),
                      );
                    },
                  ),
                ),
              ],
              const SizedBox(height: 16),
              SizedBox(
                width: double.infinity,
                child: FilledButton.icon(
                  key: const ValueKey('spawn-submit'),
                  onPressed: _submit,
                  icon: const Icon(Icons.person_add_alt),
                  label: Text(t('room.spawn_button')),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
