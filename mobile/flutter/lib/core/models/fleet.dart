/// The Room and its agents on the phone (peer agents): the fleet frames of the
/// share (`room_post`, `agent_spawn`, `agent_status`, `agent_text`,
/// `agent_approval`, `board_update`, `fleet_focus`, `notification`,
/// `fleet_replay_done`, `session_search_result`, `fleet_ack`) decoded from
/// their `data` maps. The wire contract is docs/guide/mobile.md, "Room and
/// agents": the cursor and time of the cursor-bearing kinds sit inside `data`
/// (`cursor`, `at`); a ring sequence starts at 0, so a cursor of 0 is a
/// cursor, not "missing".
library;

int _asInt(dynamic v) {
  if (v is int) return v;
  if (v is num) return v.toInt();
  return int.tryParse('${v ?? ''}') ?? 0;
}

String _asStr(dynamic v) => v == null ? '' : v.toString();

bool _asBool(dynamic v) => v == true || v == 'true';

List<String> _asStrList(dynamic v) {
  if (v is List) {
    return v.map(_asStr).where((s) => s.isNotEmpty).toList(growable: false);
  }
  return const [];
}

/// One agent of the roster. Identity comes from its `agent_spawn` frame, the
/// live state from `agent_status` frames (`unread` and `approvals` are the
/// host's own counts, so every surface shows the same badges).
class FleetAgent {
  final String name;
  final String role;
  final String status;
  final String model;
  final String workspace;
  final String sessionId;
  final String charter;
  final String spawnedBy;
  final bool home;
  final String inflight;
  final String reason;
  final int unread;
  final int approvals;

  const FleetAgent({
    required this.name,
    this.role = 'main',
    this.status = 'idle',
    this.model = '',
    this.workspace = '',
    this.sessionId = '',
    this.charter = '',
    this.spawnedBy = '',
    this.home = false,
    this.inflight = '',
    this.reason = '',
    this.unread = 0,
    this.approvals = 0,
  });

  /// The roster replay sends `agent_spawn` with the status it had; a live
  /// spawn sends it before the first `agent_status`.
  factory FleetAgent.fromSpawn(String streamId, Map<String, dynamic> d) {
    final name = _asStr(d['name']).isNotEmpty ? _asStr(d['name']) : streamId;
    return FleetAgent(
      name: name,
      role: _asStr(d['role']).isNotEmpty ? _asStr(d['role']) : 'main',
      status: _asStr(d['status']),
      model: _asStr(d['model']),
      workspace: _asStr(d['workspace']),
      sessionId: _asStr(d['session_id']),
      charter: _asStr(d['charter']),
      spawnedBy: _asStr(d['spawned_by']),
      home: _asBool(d['home']),
    );
  }

  /// A status frame may carry the identity fields too (an agent the client
  /// has not seen the spawn of); empty ones keep what is known.
  FleetAgent withStatus(Map<String, dynamic> d) {
    return FleetAgent(
      name: name,
      role: _asStr(d['role']).isNotEmpty ? _asStr(d['role']) : role,
      status: _asStr(d['status']),
      model: _asStr(d['model']).isNotEmpty ? _asStr(d['model']) : model,
      workspace: _asStr(d['workspace']).isNotEmpty
          ? _asStr(d['workspace'])
          : workspace,
      sessionId: sessionId,
      charter: charter,
      spawnedBy: spawnedBy,
      home: home,
      inflight: _asStr(d['inflight']),
      reason: _asStr(d['reason']),
      unread: _asInt(d['unread']),
      approvals: _asInt(d['approvals']),
    );
  }

  bool get working => status == 'working';
  bool get closed => status == 'closed';
  bool get failed => status == 'failed';
  bool get unavailable => status == 'unavailable';
  bool get isRoom => role == 'room';

  /// The word a status chip shows.
  String get statusWord {
    switch (status) {
      case 'working':
        return 'working';
      case 'failed':
        return 'failed';
      case 'unavailable':
        return 'unavailable';
      case 'closed':
        return 'left';
      default:
        return 'idle';
    }
  }
}

/// A row of the Room stream: a human, agent or system message.
class RoomPost {
  final int cursor;
  final String at;
  final String from;
  final String kind;
  final String text;
  final List<String> mentions;
  final int? inReplyTo;
  final String task;
  final bool urgent;

  const RoomPost({
    required this.cursor,
    required this.at,
    required this.from,
    required this.kind,
    required this.text,
    this.mentions = const [],
    this.inReplyTo,
    this.task = '',
    this.urgent = false,
  });

  factory RoomPost.fromFrame(String streamId, Map<String, dynamic> d) {
    final reply = _asInt(d['in_reply_to']);
    return RoomPost(
      cursor: _asInt(d['cursor']),
      at: _asStr(d['at']),
      from: _asStr(d['from']).isNotEmpty ? _asStr(d['from']) : streamId,
      kind: _asStr(d['kind']),
      text: _asStr(d['text']),
      mentions: _asStrList(d['mentions']),
      inReplyTo: reply > 0 ? reply : null,
      task: _asStr(d['task']),
      urgent: _asBool(d['urgent']),
    );
  }

  bool get fromHuman => from == 'human';
  bool get fromSystem => from == 'system';
  bool get mentionsHuman => mentions.contains('human');
}

/// One transcript item of an agent's panel (`agent_text`): text, a tool call,
/// a tool result, reasoning, or the prompt a turn started with.
class AgentTextItem {
  final int cursor;
  final String at;
  final String kind;
  final String text;
  final String tool;
  final String toolId;
  final bool isError;

  const AgentTextItem({
    required this.cursor,
    required this.at,
    required this.kind,
    required this.text,
    this.tool = '',
    this.toolId = '',
    this.isError = false,
  });

  factory AgentTextItem.fromFrame(Map<String, dynamic> d) {
    return AgentTextItem(
      cursor: _asInt(d['cursor']),
      at: _asStr(d['at']),
      kind: _asStr(d['kind']),
      text: _asStr(d['text']),
      tool: _asStr(d['tool']),
      toolId: _asStr(d['tool_id']),
      isError: _asBool(d['is_error']),
    );
  }

  bool get isToolCall => kind == 'tool_call';
  bool get isToolResult => kind == 'tool_result';
  bool get isReasoning => kind == 'reasoning';
  bool get isPrompt => kind == 'prompt';
}

/// A per-agent approval card. A resolved card is dismissed; the host
/// announces the outcome with `agent_approval{resolved: true, decision}`.
class AgentApprovalCard {
  final String agent;
  final String id;
  final String toolName;
  final String input;
  final bool resolved;
  final String decision;

  const AgentApprovalCard({
    required this.agent,
    required this.id,
    this.toolName = '',
    this.input = '',
    this.resolved = false,
    this.decision = '',
  });

  factory AgentApprovalCard.fromFrame(String streamId, Map<String, dynamic> d) {
    return AgentApprovalCard(
      agent: _asStr(d['agent']).isNotEmpty ? _asStr(d['agent']) : streamId,
      id: _asStr(d['id']),
      toolName: _asStr(d['tool_name']),
      input: _asStr(d['input']),
      resolved: _asBool(d['resolved']),
      decision: _asStr(d['decision']),
    );
  }
}

/// One plan of the board digest.
class BoardPlan {
  final String id;
  final String subject;
  final String state;
  final int rev;
  final String coordinator;
  final String acceptance;
  final Map<String, int> tasks;

  const BoardPlan({
    required this.id,
    required this.subject,
    this.state = '',
    this.rev = 0,
    this.coordinator = '',
    this.acceptance = '',
    this.tasks = const {},
  });

  factory BoardPlan.fromJson(Map<String, dynamic> d) {
    final raw = d['tasks'];
    final tasks = <String, int>{};
    if (raw is Map) {
      raw.forEach((k, v) => tasks[_asStr(k)] = _asInt(v));
    }
    return BoardPlan(
      id: _asStr(d['id']),
      subject: _asStr(d['subject']),
      state: _asStr(d['state']),
      rev: _asInt(d['rev']),
      coordinator: _asStr(d['coordinator']),
      acceptance: _asStr(d['acceptance']),
      tasks: Map.unmodifiable(tasks),
    );
  }

  int get total => tasks.values.fold(0, (a, b) => a + b);
  int get done => tasks['completed'] ?? tasks['done'] ?? 0;
}

/// A persisted session the spawn sheet's picker lists.
class SessionHit {
  final String sessionId;
  final String title;
  final String workspace;
  final String updated;
  final String snippet;

  const SessionHit({
    required this.sessionId,
    this.title = '',
    this.workspace = '',
    this.updated = '',
    this.snippet = '',
  });

  factory SessionHit.fromJson(Map<String, dynamic> d) {
    return SessionHit(
      sessionId: _asStr(d['session_id']),
      title: _asStr(d['title']),
      workspace: _asStr(d['workspace']),
      updated: _asStr(d['updated']),
      snippet: _asStr(d['snippet']),
    );
  }
}

/// The acknowledgement of a fleet action (`pending` is the close
/// confirmation step of a working agent, with the host's `note`).
class FleetAck {
  final String action;
  final String agent;
  final String id;
  final int cursor;
  final String workspace;
  final bool pending;
  final String note;

  const FleetAck({
    required this.action,
    this.agent = '',
    this.id = '',
    this.cursor = 0,
    this.workspace = '',
    this.pending = false,
    this.note = '',
  });

  factory FleetAck.fromFrame(String streamId, Map<String, dynamic> d) {
    return FleetAck(
      action: _asStr(d['action']),
      agent: _asStr(d['agent']).isNotEmpty ? _asStr(d['agent']) : streamId,
      id: _asStr(d['id']),
      cursor: _asInt(d['cursor']),
      workspace: _asStr(d['workspace']),
      pending: _asBool(d['pending']),
      note: _asStr(d['note']),
    );
  }
}

/// A notification frame: only a mention, an urgent post, an approval, a
/// finished run or an agent leaving - the banner a phone shows.
class FleetNotification {
  final String kind;
  final String agent;
  final String text;
  final String id;
  final int cursor;

  const FleetNotification({
    required this.kind,
    this.agent = '',
    this.text = '',
    this.id = '',
    this.cursor = 0,
  });

  factory FleetNotification.fromFrame(String streamId, Map<String, dynamic> d) {
    return FleetNotification(
      kind: _asStr(d['kind']),
      agent: _asStr(d['agent']).isNotEmpty ? _asStr(d['agent']) : streamId,
      text: _asStr(d['text']),
      id: _asStr(d['id']),
      cursor: _asInt(d['cursor']),
    );
  }
}

/// The refusal of an action (`code`: fleet_unavailable, unknown_agent,
/// invalid_action, not_pending, spawn_failed, feature_unavailable).
class FleetError {
  final String code;
  final String message;
  final String agent;

  const FleetError({
    required this.code,
    required this.message,
    this.agent = '',
  });

  factory FleetError.fromFrame(String streamId, Map<String, dynamic> d) {
    return FleetError(
      code: _asStr(d['code']),
      message: _asStr(d['message']),
      agent: _asStr(d['agent']).isNotEmpty ? _asStr(d['agent']) : streamId,
    );
  }
}

/// A `room_meta` frame: the Room's name ("" = the default, the LAN nick),
/// whether Room mode is on (/room), the reset generation (one more per
/// /room close) and - on the live reset itself - `reset` with `floor`, the
/// id the old log stopped at.
class RoomMeta {
  final String name;
  final bool on;
  final int gen;
  final bool reset;
  final int floor;

  const RoomMeta({
    this.name = '',
    this.on = false,
    this.gen = 0,
    this.reset = false,
    this.floor = 0,
  });

  factory RoomMeta.fromFrame(Map<String, dynamic> d) => RoomMeta(
    name: _asStr(d['name']),
    on: d['on'] == true,
    gen: _asInt(d['gen']),
    reset: d['reset'] == true,
    floor: _asInt(d['floor']),
  );
}

/// The frame types the Room renders; everything else on the socket is the
/// chat's.
const fleetFrameTypes = {
  'room_post',
  'room_meta',
  'agent_spawn',
  'agent_status',
  'agent_text',
  'board_update',
  'fleet_focus',
  'agent_approval',
  'notification',
  'fleet_replay_done',
  'session_search_result',
  'fleet_ack',
};

/// The error codes the broker answers a fleet action with.
const fleetErrorCodes = {
  'fleet_unavailable',
  'unknown_agent',
  'invalid_action',
  'not_pending',
  'spawn_failed',
  'feature_unavailable',
};
