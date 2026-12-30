import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:ggcode_mobile/core/models/fleet.dart';
import 'package:ggcode_mobile/core/providers/fleet_provider.dart';
import 'package:shared_preferences/shared_preferences.dart';

void main() {
  group('frame decoding', () {
    test('a room_post carries its cursor inside data; 0 is a cursor', () {
      final p = RoomPost.fromFrame('alice', {
        'cursor': 0,
        'at': '2026-12-28T01:00:00Z',
        'from': 'alice',
        'kind': 'text',
        'text': 'on it',
        'mentions': ['human'],
        'in_reply_to': 7,
        'urgent': true,
      });
      expect(p.cursor, 0);
      expect(p.from, 'alice');
      expect(p.mentionsHuman, isTrue);
      expect(p.inReplyTo, 7);
      expect(p.urgent, isTrue);
      // A frame without "from" names the stream.
      expect(
        RoomPost.fromFrame('bob', {'text': 'hi', 'kind': 'text'}).from,
        'bob',
      );
    });

    test('agent_spawn is the identity, agent_status the live state', () {
      final a = FleetAgent.fromSpawn('home', {
        'name': 'home',
        'role': 'main',
        'workspace': '/ws',
        'model': 'glm-5.4',
        'home': true,
        'status': 'idle',
      });
      expect(a.home, isTrue);
      expect(a.isRoom, isFalse);
      final live = a.withStatus({
        'status': 'working',
        'inflight': 'go test',
        'unread': 3,
        'approvals': 1,
      });
      expect(live.working, isTrue);
      expect(live.inflight, 'go test');
      expect(live.unread, 3);
      expect(live.approvals, 1);
      expect(
        live.model,
        'glm-5.4',
        reason: 'an empty status field keeps the identity',
      );
      expect(live.statusWord, 'working');
      expect(
        FleetAgent.fromSpawn('room', {'name': 'room', 'role': 'room'}).isRoom,
        isTrue,
      );
    });

    test('agent_text items keep kind, tool and cursor', () {
      final call = AgentTextItem.fromFrame({
        'cursor': 12,
        'kind': 'tool_call',
        'tool': 'read_file',
        'tool_id': 'c1',
        'text': '{"path":"a"}',
      });
      expect(call.isToolCall, isTrue);
      expect(call.tool, 'read_file');
      final res = AgentTextItem.fromFrame({
        'cursor': 13,
        'kind': 'tool_result',
        'tool': 'read_file',
        'tool_id': 'c1',
        'text': 'x',
        'is_error': true,
      });
      expect(res.isToolResult, isTrue);
      expect(res.isError, isTrue);
      expect(
        AgentTextItem.fromFrame({'kind': 'prompt', 'text': 'wake'}).isPrompt,
        isTrue,
      );
    });

    test('approval, ack, notification, error and search rows', () {
      final c = AgentApprovalCard.fromFrame('alice', {
        'agent': 'alice',
        'id': 'p1',
        'tool_name': 'bash',
        'input': 'rm -rf build',
      });
      expect(c.agent, 'alice');
      expect(c.resolved, isFalse);
      final ack = FleetAck.fromFrame('', {
        'action': 'agent_close',
        'agent': 'bob',
        'pending': true,
        'note': 'working',
      });
      expect(ack.pending, isTrue);
      expect(ack.agent, 'bob');
      final n = FleetNotification.fromFrame('alice', {
        'kind': 'mention',
        'text': '@human ...',
        'cursor': 42,
      });
      expect(n.agent, 'alice');
      expect(n.cursor, 42);
      final e = FleetError.fromFrame('', {
        'code': 'spawn_failed',
        'message': 'duplicate name',
      });
      expect(e.code, 'spawn_failed');
      final hit = SessionHit.fromJson({
        'session_id': 's1',
        'title': 'login',
        'workspace': '/w',
        'updated': '2026-12-28T00:00:00Z',
        'snippet': 'x',
      });
      expect(hit.sessionId, 's1');
      expect(
        BoardPlan.fromJson({
          'id': 'p',
          'subject': 'ship',
          'tasks': {'todo': 2, 'done': 1},
        }).total,
        3,
      );
      expect(fleetFrameTypes, containsAll(['room_post', 'fleet_replay_done']));
      expect(fleetErrorCodes, contains('fleet_unavailable'));
    });
  });

  group('FleetNotifier', () {
    late List<Map<String, dynamic>> sent;
    late ProviderContainer container;
    late FleetNotifier n;
    FleetState s() => container.read(fleetProvider);

    setUp(() {
      SharedPreferences.setMockInitialValues({});
      sent = [];
      container = ProviderContainer(
        overrides: [
          fleetTransportProvider.overrideWithValue((data) => sent.add(data)),
        ],
      );
      addTearDown(container.dispose);
      n = container.read(fleetProvider.notifier);
    });

    test(
      'resume opts in with the stored cursor and ends at replay_done',
      () async {
        SharedPreferences.setMockInitialValues({
          fleetCursorPrefKey: 'room=12;alice=40',
        });
        final c2 = ProviderContainer(
          overrides: [
            fleetTransportProvider.overrideWithValue((data) => sent.add(data)),
          ],
        );
        addTearDown(c2.dispose);
        // The relay's connected notice may come before the preferences resolve:
        // the resume waits for the stored cursor.
        c2.read(fleetProvider.notifier).resume();
        await c2.read(fleetProvider.notifier).ready();
        await Future<void>.delayed(Duration.zero);
        expect(sent, [
          {
            'type': 'fleet_resume',
            'data': {'cursor': 'room=12;alice=40'},
          },
        ]);
        expect(c2.read(fleetProvider).resuming, isTrue);
        c2
            .read(fleetProvider.notifier)
            .apply(
              fleetFrame('fleet_replay_done', {'cursor': 'room=15;alice=44'}),
            );
        final prefs = await SharedPreferences.getInstance();
        expect(prefs.getString(fleetCursorPrefKey), 'room=15;alice=44');
        expect(c2.read(fleetProvider).resuming, isFalse);
        expect(c2.read(fleetProvider).cursor, 'room=15;alice=44');
      },
    );

    test(
      'a replay replaces the roster: an agent it does not re-announce is gone',
      () {
        // The first replay announced both agents.
        n.apply(
          fleetFrame('agent_spawn', {
            'name': 'home',
            'role': 'main',
            'workspace': '/ws',
            'home': true,
          }, streamId: 'home'),
        );
        n.apply(
          fleetFrame('agent_spawn', {
            'name': 'ghost',
            'role': 'main',
            'workspace': '/w',
          }, streamId: 'ghost'),
        );
        n.apply(
          fleetFrame('agent_text', {
            'cursor': 1,
            'kind': 'text',
            'text': 'old',
          }, streamId: 'ghost'),
        );
        n.apply(
          fleetFrame('fleet_replay_done', {'cursor': 'room=1;home=0;ghost=1'}),
        );
        expect(s().agents.length, 2);
        // The next one - after a reconnect - re-announces only home.
        n.resume();
        n.apply(
          fleetFrame('agent_spawn', {
            'name': 'home',
            'role': 'main',
            'workspace': '/ws',
            'home': true,
          }, streamId: 'home'),
        );
        n.apply(fleetFrame('fleet_replay_done', {'cursor': 'room=1;home=0'}));
        expect(s().agents.map((a) => a.name), ['home']);
        expect(
          s().transcripts.containsKey('ghost'),
          isTrue,
          reason: 'the ring page is independent of the roster',
        );
        expect(s().available, isTrue);
      },
    );

    test('posts are deduped by cursor and ordered; agent posts count toward the badge while unseen', () {
      n.setRoomSeen(false);
      n.apply(
        fleetFrame('room_post', {
          'cursor': 2,
          'at': '',
          'from': 'alice',
          'kind': 'text',
          'text': 'second',
        }, streamId: 'alice'),
      );
      n.apply(
        fleetFrame('room_post', {
          'cursor': 1,
          'at': '',
          'from': 'human',
          'kind': 'text',
          'text': 'first',
        }),
      );
      n.apply(
        fleetFrame('room_post', {
          'cursor': 2,
          'at': '',
          'from': 'alice',
          'kind': 'text',
          'text': 'second',
        }, streamId: 'alice'),
      );
      expect(s().posts.map((p) => p.cursor), [1, 2]);
      expect(
        s().roomUnseen,
        1,
        reason: 'only the agent post counts, the duplicate does not',
      );
      n.setRoomSeen(true);
      expect(s().roomUnseen, 0);
      expect(s().badge, 0);
    });

    test(
      'agent_text is deduped by cursor per agent; a new status keeps identity',
      () {
        n.apply(
          fleetFrame('agent_text', {
            'cursor': 5,
            'kind': 'text',
            'text': 'a',
          }, streamId: 'bob'),
        );
        n.apply(
          fleetFrame('agent_text', {
            'cursor': 5,
            'kind': 'text',
            'text': 'a',
          }, streamId: 'bob'),
        );
        n.apply(
          fleetFrame('agent_status', {
            'status': 'working',
            'unread': 2,
            'model': 'glm-5.2',
          }, streamId: 'bob'),
        );
        expect(s().transcripts['bob']!.length, 1);
        expect(s().agent('bob')!.working, isTrue);
        expect(s().agent('bob')!.model, 'glm-5.2');
        expect(s().unread, 2);
      },
    );

    test('a closed agent leaves with its approvals and transcript', () {
      n.apply(
        fleetFrame('agent_spawn', {
          'name': 'bob',
          'role': 'main',
          'workspace': '/w',
        }, streamId: 'bob'),
      );
      n.apply(
        fleetFrame('agent_approval', {
          'agent': 'bob',
          'id': 'p1',
          'tool_name': 'bash',
          'input': 'ls',
        }, streamId: 'bob'),
      );
      expect(s().approvals.length, 1);
      n.apply(
        fleetFrame('agent_status', {'status': 'closed'}, streamId: 'bob'),
      );
      expect(s().agent('bob'), isNull);
      expect(s().approvals, isEmpty);
    });

    test('a resolved approval card is dismissed', () {
      n.apply(
        fleetFrame('agent_approval', {
          'agent': 'bob',
          'id': 'p1',
          'tool_name': 'bash',
        }, streamId: 'bob'),
      );
      n.apply(
        fleetFrame('agent_approval', {
          'agent': 'bob',
          'id': 'p1',
          'resolved': true,
          'decision': 'allow',
        }, streamId: 'bob'),
      );
      expect(s().approvals, isEmpty);
    });

    test('fleet_unavailable hides the Room; another error does not', () {
      n.apply(
        fleetFrame('error', {
          'code': 'fleet_unavailable',
          'message': 'no Room',
        }),
      );
      expect(s().available, isFalse);
      n.apply(
        fleetFrame('error', {
          'code': 'unknown_agent',
          'message': 'unknown agent "x"',
          'agent': 'x',
        }),
      );
      expect(s().available, isFalse);
      expect(s().error!.code, 'unknown_agent');
      n.clearError();
      expect(s().error, isNull);
    });

    test(
      'focus, board, search results and notifications land in the state',
      () {
        n.apply(
          fleetFrame('fleet_focus', {'agent': 'room'}, streamId: 'focus'),
        );
        expect(s().focus, '');
        n.apply(
          fleetFrame('fleet_focus', {'agent': 'alice'}, streamId: 'focus'),
        );
        expect(s().focus, 'alice');
        n.apply(
          fleetFrame('board_update', {
            'reason': 'replay',
            'plans': [
              {
                'id': 'p',
                'subject': 'ship',
                'tasks': {'todo': 1},
              },
            ],
          }, streamId: 'board'),
        );
        expect(s().board.single.total, 1);
        n.apply(
          fleetFrame('session_search_result', {
            'request_id': 'r1',
            'count': 1,
            'sessions': [
              {'session_id': 's1', 'title': 't', 'workspace': '/w'},
            ],
          }),
        );
        expect(s().searchResults['r1']!.single.sessionId, 's1');
        n.apply(
          fleetFrame('notification', {
            'kind': 'mention',
            'agent': 'alice',
            'text': '@human ?',
          }, streamId: 'alice'),
        );
        final seq = s().notice!.seq;
        n.apply(
          fleetFrame('notification', {
            'kind': 'mention',
            'agent': 'alice',
            'text': '@human ?',
          }, streamId: 'alice'),
        );
        expect(
          s().notice!.seq,
          seq + 1,
          reason: 'two identical banners are two',
        );
        n.clearNotice();
        expect(s().notice, isNull);
      },
    );

    test('actions', () {
      n.post('  hi ', agent: 'alice');
      n.post('   ', agent: 'alice');
      n.setFocus('alice');
      n.setFocus('');
      n.reply('alice', ' do it ');
      n.decide('alice', 'p1', approve: true);
      n.decide('alice', 'p1', approve: false);
      n.close('alice');
      n.close('alice', force: true);
      n.spawn(
        role: 'dev',
        charter: 'build it',
        workspace: '.',
        model: '',
        sessionId: '',
      );
      n.searchSessions('login', requestId: 'r1');
      expect(sent, [
        {
          'type': 'room_post',
          'data': {'text': 'hi', 'agent': 'alice'},
        },
        {
          'type': 'fleet_focus',
          'data': {'agent': 'alice'},
        },
        {
          'type': 'fleet_focus',
          'data': {'agent': ''},
        },
        isA<Map<String, dynamic>>()
            .having((m) => m['type'], 'type', 'prompt')
            .having((m) => m['data']['agent'], 'agent', 'alice')
            .having((m) => m['data']['text'], 'text', 'do it')
            .having(
              (m) => (m['data']['message_id'] as String).startsWith('user-'),
              'message_id',
              isTrue,
            ),
        {
          'type': 'approve',
          'data': {'agent': 'alice', 'id': 'p1'},
        },
        {
          'type': 'reject',
          'data': {'agent': 'alice', 'id': 'p1'},
        },
        {
          'type': 'agent_close',
          'data': {'agent': 'alice', 'force': false},
        },
        {
          'type': 'agent_close',
          'data': {'agent': 'alice', 'force': true},
        },
        {
          'type': 'agent_spawn',
          'data': {'role': 'dev', 'charter': 'build it', 'workspace': '.'},
        },
        {
          'type': 'session_search',
          'data': {'query': 'login', 'limit': 20, 'request_id': 'r1'},
        },
      ]);
    });

    test('room_meta lands the name and the mode; the reset drops the old stream up to its floor, a moved generation from a replay wipes it', () {
      n.apply(fleetFrame('room_meta', {'gen': 0}));
      expect(s().roomName, '');
      expect(s().roomOn, isFalse);
      n.apply(fleetFrame('room_meta', {'gen': 0, 'name': 'nova', 'on': true}));
      expect((s().roomName, s().roomOn), ('nova', true));
      n.apply(
        fleetFrame('room_post', {
          'cursor': 1,
          'from': 'human',
          'kind': 'text',
          'text': 'before',
        }, streamId: 'human'),
      );
      // The closing notice reached the phone before the reset frame.
      n.apply(
        fleetFrame('room_post', {
          'cursor': 3,
          'from': 'system',
          'kind': 'system',
          'text': 'Room closed',
        }, streamId: 'system'),
      );
      n.apply(fleetFrame('room_meta', {'gen': 1, 'reset': true, 'floor': 2}));
      expect(s().posts.map((p) => p.cursor), [3]);
      expect((s().roomName, s().roomOn, s().roomGen), ('', false, 1));
      // A replay after the Room was closed while the phone was offline.
      n.apply(fleetFrame('room_meta', {'gen': 2}));
      expect(s().posts, isEmpty);
      expect(s().roomGen, 2);
      n.renameRoom('  orbit ');
      n.renameRoom('   ');
      n.roomMode(on: true);
      expect(sent, [
        {
          'type': 'room_mode',
          'data': {'name': 'orbit'},
        },
        {
          'type': 'room_mode',
          'data': {'on': true},
        },
      ]);
    });

    test('an ack with pending is the close confirmation step', () {
      n.apply(
        fleetFrame('fleet_ack', {
          'action': 'agent_close',
          'agent': 'bob',
          'pending': true,
          'note': 'working - resend with force:true',
        }, streamId: 'bob'),
      );
      expect(s().ack!.pending, isTrue);
      expect(s().ack!.note, contains('force'));
      n.clearAck();
      expect(s().ack, isNull);
    });
  });
}
