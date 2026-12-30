/// The Room on the phone: one [FleetState] built from the share's fleet
/// frames and the actions a paired phone sends. The host relays no fleet
/// frame until the client opted in (its first fleet action), so the
/// connection provider sends `fleet_resume{cursor}` right after the relay's
/// `connected` notice; the host answers with the roster, the Room messages
/// after the cursor, each agent's ring items after its cursor, the board,
/// the focus and `fleet_replay_done{cursor}` - the cursor to store for the
/// next resume. Delivery is at-least-once: frames are deduped by cursor.
library;

import 'dart:convert';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../models/protocol.dart' as proto;
import '../models/fleet.dart';
import 'connection_provider.dart';

/// SharedPreferences key of the fleet cursor the last replay closed with.
const fleetCursorPrefKey = 'fleet_cursor';

/// Where the fleet actions go: the live connection's encrypted channel.
/// Tests override it with a recorder.
final fleetTransportProvider =
    Provider<void Function(Map<String, dynamic> data)>((ref) {
      return (data) => ref.read(connectionProvider.notifier).send(data);
    });

/// A notification plus the sequence number that makes each one distinct to
/// a listener (two identical banners in a row must both show).
class FleetNotice {
  final int seq;
  final FleetNotification notification;

  const FleetNotice(this.seq, this.notification);
}

/// Everything the Room screens show at one moment.
class FleetState {
  /// null until the host answered: true once a fleet frame arrived, false
  /// after `error{code: fleet_unavailable}` (the share has no Room).
  final bool? available;

  /// A `fleet_resume` is in flight (until `fleet_replay_done`).
  final bool resuming;

  /// The cursor the last replay closed with (opaque to the app).
  final String cursor;

  /// The roster in the order the host announced it (home first).
  final List<FleetAgent> agents;

  /// The Room stream, oldest first.
  final List<RoomPost> posts;

  /// The Room's name ("" = the default, the LAN nick) and whether Room mode
  /// is on (room_meta); `roomGen` is the reset generation - the stream is
  /// dropped when it moves.
  final String roomName;
  final bool roomOn;
  final int roomGen;

  /// Each agent's ring items, oldest first, deduped by cursor.
  final Map<String, List<AgentTextItem>> transcripts;

  /// The open approval cards.
  final List<AgentApprovalCard> approvals;

  /// Which agent the human looks at ("" = the Room view); mirrored between
  /// every surface by the host.
  final String focus;

  /// The board digest.
  final List<BoardPlan> board;

  /// The answers of the session picker by request id.
  final Map<String, List<SessionHit>> searchResults;

  /// Room posts by agents since the Room tab was last seen (the tab badge).
  final int roomUnseen;

  /// The last notification (with a sequence number) to show as a banner.
  final FleetNotice? notice;

  /// The last refusal of an action (with a sequence number).
  final FleetError? error;
  final int errorSeq;

  /// The last acknowledgement of an action (with a sequence number).
  final FleetAck? ack;
  final int ackSeq;

  const FleetState({
    this.available,
    this.resuming = false,
    this.cursor = '',
    this.agents = const [],
    this.posts = const [],
    this.roomName = '',
    this.roomOn = false,
    this.roomGen = 0,
    this.transcripts = const {},
    this.approvals = const [],
    this.focus = '',
    this.board = const [],
    this.searchResults = const {},
    this.roomUnseen = 0,
    this.notice,
    this.error,
    this.errorSeq = 0,
    this.ack,
    this.ackSeq = 0,
  });

  static const _unset = Object();

  FleetState copyWith({
    bool? available,
    bool? resuming,
    String? cursor,
    List<FleetAgent>? agents,
    List<RoomPost>? posts,
    String? roomName,
    bool? roomOn,
    int? roomGen,
    Map<String, List<AgentTextItem>>? transcripts,
    List<AgentApprovalCard>? approvals,
    String? focus,
    List<BoardPlan>? board,
    Map<String, List<SessionHit>>? searchResults,
    int? roomUnseen,
    Object? notice,
    Object? error,
    int? errorSeq,
    Object? ack,
    int? ackSeq,
  }) {
    return FleetState(
      available: available ?? this.available,
      resuming: resuming ?? this.resuming,
      cursor: cursor ?? this.cursor,
      agents: agents ?? this.agents,
      posts: posts ?? this.posts,
      roomName: roomName ?? this.roomName,
      roomOn: roomOn ?? this.roomOn,
      roomGen: roomGen ?? this.roomGen,
      transcripts: transcripts ?? this.transcripts,
      approvals: approvals ?? this.approvals,
      focus: focus ?? this.focus,
      board: board ?? this.board,
      searchResults: searchResults ?? this.searchResults,
      roomUnseen: roomUnseen ?? this.roomUnseen,
      notice: identical(notice, _unset) ? this.notice : notice as FleetNotice?,
      error: identical(error, _unset) ? this.error : error as FleetError?,
      errorSeq: errorSeq ?? this.errorSeq,
      ack: identical(ack, _unset) ? this.ack : ack as FleetAck?,
      ackSeq: ackSeq ?? this.ackSeq,
    );
  }

  FleetAgent? agent(String name) {
    for (final a in agents) {
      if (a.name == name) return a;
    }
    return null;
  }

  List<AgentApprovalCard> approvalsOf(String name) =>
      approvals.where((c) => c.agent == name).toList(growable: false);

  int get working => agents.where((a) => a.working).length;

  /// The host's unread count over the roster (the Room host's own output is
  /// never unread).
  int get unread =>
      agents.where((a) => !a.isRoom).fold(0, (n, a) => n + a.unread);

  /// The tab badge: approvals are always worth a look, plus the posts that
  /// arrived while the Room tab was not the one shown.
  int get badge => approvals.length + roomUnseen;
}

class FleetNotifier extends Notifier<FleetState> {
  /// The agents a running replay re-announced: the roster is replaced with
  /// them at `fleet_replay_done`, so an agent that left while the phone was
  /// offline does not linger as a ghost.
  Set<String> _replaySeen = {};
  int _seq = 0;
  bool _roomSeen = true;

  @override
  FleetState build() {
    _replaySeen = {};
    _cursorLoad = _loadCursor();
    return const FleetState();
  }

  late Future<void> _cursorLoad;

  /// Resolves once the stored cursor is in the state (tests await it; the
  /// resume does too).
  Future<void> ready() => _cursorLoad;

  Future<void> _loadCursor() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      final saved = prefs.getString(fleetCursorPrefKey) ?? '';
      if (saved.isNotEmpty && state.cursor.isEmpty) {
        state = state.copyWith(cursor: saved);
      }
    } catch (_) {
      // No preferences (a test without mock values): the cursor stays empty.
    }
  }

  Future<void> _saveCursor(String cursor) async {
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setString(fleetCursorPrefKey, cursor);
    } catch (_) {}
  }

  void _send(String type, Map<String, dynamic> data) {
    final transport = ref.read(fleetTransportProvider);
    transport({'type': type, 'data': data});
  }

  /// The agent the host's focus is on ("" = the Room view); readable
  /// outside the notifier without touching its protected state.
  String get focusedAgent => state.focus;

  // ── Actions ────────────────────────────────────────────────────────────

  /// Opts into the Room and asks for everything after the stored cursor.
  /// Sent right after the relay's `connected` notice; idempotent.
  void resume() {
    _replaySeen = {};
    state = state.copyWith(resuming: true);
    // The relay's connected notice can arrive before the preferences
    // resolved; the stored cursor is what makes the page incremental.
    _cursorLoad.then((_) {
      _send('fleet_resume', {'cursor': state.cursor});
    });
  }

  /// Posts to the Room as the human; with [agent] the host turns the text
  /// into an `@agent` mention (the Room's routing wakes that agent).
  void post(String text, {String agent = ''}) {
    final t = text.trim();
    if (t.isEmpty) return;
    _send('room_post', {'text': t, if (agent.isNotEmpty) 'agent': agent});
  }

  /// Turns Room mode on (/room) or off (/room close: the Room's persisted
  /// state goes); the host answers with a fleet_ack and a room_meta frame.
  void roomMode({required bool on}) => _send('room_mode', {'on': on});

  /// Names the Room (/room setname); the room_meta frame that follows
  /// reaches every surface.
  void renameRoom(String name) {
    final n = name.trim();
    if (n.isEmpty) return;
    _send('room_mode', {'name': n});
  }

  /// Opens an agent's panel ("" = back to the Room view). The host pages the
  /// agent's newest transcript right after the focus event.
  void setFocus(String agent) {
    state = state.copyWith(focus: agent);
    _send('fleet_focus', {'agent': agent});
  }

  /// The panel's Reply box: the text reaches that agent directly.
  void reply(String agent, String text) {
    final t = text.trim();
    if (t.isEmpty || agent.isEmpty) return;
    _send('prompt', {
      'agent': agent,
      'text': t,
      'message_id': 'user-${DateTime.now().millisecondsSinceEpoch}-${_seq++}',
    });
  }

  /// Answers one agent's approval card.
  void decide(String agent, String id, {required bool approve}) {
    if (agent.isEmpty || id.isEmpty) return;
    _send(approve ? 'approve' : 'reject', {'agent': agent, 'id': id});
  }

  /// Closes an agent; a working one needs [force] (its run is cancelled).
  void close(String agent, {bool force = false}) {
    if (agent.isEmpty) return;
    _send('agent_close', {'agent': agent, 'force': force});
  }

  /// The spawn sheet: `role` (lowercase, doubles as the name) and `charter`
  /// are required; `sessionId` picks the session the newcomer loads (with
  /// that session's `workspace`), neither means a fresh worktree.
  void spawn({
    required String role,
    required String charter,
    String workspace = '',
    String model = '',
    String sessionId = '',
    String name = '',
  }) {
    _send('agent_spawn', {
      'role': role.trim(),
      'charter': charter.trim(),
      if (workspace.trim().isNotEmpty) 'workspace': workspace.trim(),
      if (model.trim().isNotEmpty) 'model': model.trim(),
      if (sessionId.trim().isNotEmpty) 'session_id': sessionId.trim(),
      if (name.trim().isNotEmpty) 'name': name.trim(),
    });
  }

  /// The session picker's search over the persisted sessions of every
  /// workspace; the answer lands in [FleetState.searchResults] under
  /// [requestId].
  void searchSessions(
    String query, {
    String workspace = '',
    required String requestId,
  }) {
    _send('session_search', {
      'query': query.trim(),
      if (workspace.trim().isNotEmpty) 'workspace': workspace.trim(),
      'limit': 20,
      'request_id': requestId,
    });
  }

  /// The Room tab is (not) the one shown: posts that arrive meanwhile count
  /// toward the tab badge.
  void setRoomSeen(bool seen) {
    _roomSeen = seen;
    if (seen) state = state.copyWith(roomUnseen: 0);
  }

  /// The banner was shown.
  void clearNotice() {
    if (state.notice != null) state = state.copyWith(notice: null);
  }

  /// The refusal was shown.
  void clearError() {
    if (state.error != null) state = state.copyWith(error: null);
  }

  /// The acknowledgement was shown.
  void clearAck() {
    if (state.ack != null) state = state.copyWith(ack: null);
  }

  /// The host's answer to a pending search is no longer wanted.
  void clearSearch(String requestId) {
    if (!state.searchResults.containsKey(requestId)) return;
    final next = Map<String, List<SessionHit>>.from(state.searchResults)
      ..remove(requestId);
    state = state.copyWith(searchResults: next);
  }

  /// A new connection: the roster is rebuilt by the replay that follows.
  void disconnected() {
    _replaySeen = {};
    state = state.copyWith(resuming: false);
  }

  // ── Frames ─────────────────────────────────────────────────────────────

  /// Applies one fleet frame (the connection provider routes every
  /// [fleetFrameTypes] frame and every fleet `error` here before advancing
  /// its own applied cursor).
  void apply(proto.WsMessage msg) {
    final d = msg.data ?? const <String, dynamic>{};
    switch (msg.type) {
      case 'room_post':
        _applyRoomPost(RoomPost.fromFrame(msg.streamId ?? '', d));
      case 'room_meta':
        _applyRoomMeta(RoomMeta.fromFrame(d));
      case 'agent_spawn':
        _applySpawn(FleetAgent.fromSpawn(msg.streamId ?? '', d));
      case 'agent_status':
        _applyStatus(msg.streamId ?? '', d);
      case 'agent_text':
        _applyAgentText(msg.streamId ?? '', AgentTextItem.fromFrame(d));
      case 'board_update':
        final plans = d['plans'];
        state = state.copyWith(
          board: plans is List
              ? plans
                    .whereType<Map>()
                    .map(
                      (p) => BoardPlan.fromJson(Map<String, dynamic>.from(p)),
                    )
                    .toList(growable: false)
              : const [],
        );
      case 'fleet_focus':
        state = state.copyWith(
          focus: d['agent'] == 'room' ? '' : _str(d['agent']),
        );
      case 'agent_approval':
        _applyApproval(AgentApprovalCard.fromFrame(msg.streamId ?? '', d));
      case 'notification':
        state = state.copyWith(
          notice: FleetNotice(
            ++_seq,
            FleetNotification.fromFrame(msg.streamId ?? '', d),
          ),
        );
      case 'fleet_replay_done':
        _applyReplayDone(_str(d['cursor']));
      case 'session_search_result':
        _applySearchResult(d);
      case 'fleet_ack':
        state = state.copyWith(
          ack: FleetAck.fromFrame(msg.streamId ?? '', d),
          ackSeq: ++_seq,
        );
      case 'error':
        state = state.copyWith(
          available: d['code'] == 'fleet_unavailable' ? false : state.available,
          resuming: false,
          error: FleetError.fromFrame(msg.streamId ?? '', d),
          errorSeq: ++_seq,
        );
    }
  }

  static String _str(dynamic v) => v == null ? '' : v.toString();

  void _applyRoomMeta(RoomMeta meta) {
    // The old stream goes on the reset itself (up to its floor: the closing
    // notice may have reached the phone first) and on a generation learnt
    // from a replay (the Room was closed while the phone was offline).
    final genMoved = meta.gen != state.roomGen;
    final posts = meta.reset
        ? state.posts
              .where((p) => p.cursor > meta.floor)
              .toList(growable: false)
        : genMoved
        ? const <RoomPost>[]
        : state.posts;
    state = state.copyWith(
      roomName: meta.name,
      roomOn: meta.on,
      roomGen: meta.gen,
      posts: posts,
    );
  }

  void _applyRoomPost(RoomPost post) {
    final posts = state.posts;
    // Dedupe by cursor (replayed and live frames overlap at-least-once);
    // append when the cursor is new, keep the stream ordered otherwise.
    if (post.cursor > 0) {
      final idx = posts.indexWhere((p) => p.cursor == post.cursor);
      if (idx >= 0) {
        state = state.copyWith(posts: [...posts]..[idx] = post);
        return;
      }
    } else if (posts.isNotEmpty &&
        posts.last.from == post.from &&
        posts.last.text == post.text &&
        posts.last.at == post.at) {
      return;
    }
    final next = [...posts, post];
    if (post.cursor > 0 &&
        posts.isNotEmpty &&
        posts.last.cursor > post.cursor) {
      next.sort((a, b) => a.cursor.compareTo(b.cursor));
    }
    if (next.length > 400) next.removeRange(0, next.length - 400);
    state = state.copyWith(
      posts: next,
      roomUnseen: (!post.fromHuman && !_roomSeen)
          ? state.roomUnseen + 1
          : state.roomUnseen,
    );
  }

  void _applySpawn(FleetAgent agent) {
    if (agent.name.isEmpty) return;
    _replaySeen.add(agent.name);
    final agents = [...state.agents];
    final idx = agents.indexWhere((a) => a.name == agent.name);
    if (idx < 0) {
      agents.add(agent);
    } else {
      // Identity from the spawn; the live state (unread, inflight) stays.
      final known = agents[idx];
      agents[idx] = FleetAgent(
        name: agent.name,
        role: agent.role,
        status: known.status == 'idle' && agent.status.isNotEmpty
            ? agent.status
            : known.status,
        model: agent.model.isNotEmpty ? agent.model : known.model,
        workspace: agent.workspace.isNotEmpty
            ? agent.workspace
            : known.workspace,
        sessionId: agent.sessionId.isNotEmpty
            ? agent.sessionId
            : known.sessionId,
        charter: agent.charter.isNotEmpty ? agent.charter : known.charter,
        spawnedBy: agent.spawnedBy,
        home: agent.home || known.home,
        inflight: known.inflight,
        reason: known.reason,
        unread: known.unread,
        approvals: known.approvals,
      );
    }
    state = state.copyWith(agents: agents, available: true);
  }

  void _applyStatus(String streamId, Map<String, dynamic> d) {
    final name = _str(d['agent']).isNotEmpty ? _str(d['agent']) : streamId;
    if (name.isEmpty) return;
    final agents = [...state.agents];
    final idx = agents.indexWhere((a) => a.name == name);
    if (_str(d['status']) == 'closed') {
      if (idx < 0) return;
      agents.removeAt(idx);
      final transcripts = Map<String, List<AgentTextItem>>.from(
        state.transcripts,
      )..remove(name);
      state = state.copyWith(
        agents: agents,
        transcripts: transcripts,
        approvals: state.approvals.where((c) => c.agent != name).toList(),
        focus: state.focus == name ? '' : state.focus,
      );
      return;
    }
    if (idx < 0) {
      agents.add(FleetAgent(name: name).withStatus(d));
    } else {
      agents[idx] = agents[idx].withStatus(d);
    }
    state = state.copyWith(agents: agents, available: true);
  }

  void _applyAgentText(String agent, AgentTextItem item) {
    if (agent.isEmpty) return;
    final list = state.transcripts[agent] ?? const [];
    if (item.cursor > 0 &&
        list.any((i) => i.cursor == item.cursor && i.kind == item.kind)) {
      return;
    }
    var next = [...list, item];
    if (item.cursor > 0 && list.isNotEmpty && list.last.cursor > item.cursor) {
      next.sort((a, b) => a.cursor.compareTo(b.cursor));
    }
    if (next.length > 400) next = next.sublist(next.length - 400);
    state = state.copyWith(transcripts: {...state.transcripts, agent: next});
  }

  void _applyApproval(AgentApprovalCard card) {
    if (card.id.isEmpty) return;
    final approvals = [...state.approvals];
    final idx = approvals.indexWhere((c) => c.id == card.id);
    if (card.resolved) {
      if (idx >= 0) approvals.removeAt(idx);
      state = state.copyWith(approvals: approvals);
      return;
    }
    if (idx < 0) {
      approvals.add(card);
    } else {
      approvals[idx] = card;
    }
    state = state.copyWith(approvals: approvals, available: true);
  }

  void _applyReplayDone(String cursor) {
    final agents = _replaySeen.isEmpty
        ? state.agents
        : state.agents.where((a) => _replaySeen.contains(a.name)).toList();
    _replaySeen = {};
    state = state.copyWith(resuming: false, cursor: cursor, agents: agents);
    if (cursor.isNotEmpty) _saveCursor(cursor);
  }

  void _applySearchResult(Map<String, dynamic> d) {
    final requestId = _str(d['request_id']);
    final rows = d['sessions'];
    final hits = rows is List
        ? rows
              .whereType<Map>()
              .map((r) => SessionHit.fromJson(Map<String, dynamic>.from(r)))
              .toList(growable: false)
        : const <SessionHit>[];
    state = state.copyWith(
      searchResults: {...state.searchResults, requestId: hits},
    );
  }
}

final fleetProvider = NotifierProvider<FleetNotifier, FleetState>(
  FleetNotifier.new,
);

/// Decodes a frame the way [FleetNotifier.apply] does, for tests and for a
/// host that sends a fleet frame as plain JSON.
proto.WsMessage fleetFrame(
  String type,
  Map<String, dynamic> data, {
  String streamId = '',
}) {
  return proto.WsMessage(type: type, streamId: streamId, data: data);
}

/// Convenience for logs: the frame as the wire shows it.
String describeFleetFrame(proto.WsMessage msg) =>
    '${msg.type} ${msg.streamId ?? ''} ${jsonEncode(msg.data ?? const {})}';
