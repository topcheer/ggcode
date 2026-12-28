import 'package:flutter/material.dart';
import 'package:flutter_markdown_plus/flutter_markdown_plus.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:ggcode_mobile/core/l10n/app_localizations.dart';
import 'package:ggcode_mobile/core/providers/connection_provider.dart';
import 'package:ggcode_mobile/core/providers/fleet_provider.dart';
import 'package:ggcode_mobile/features/room/agent_panel.dart';
import 'package:ggcode_mobile/features/room/room_screen.dart';
import 'package:shared_preferences/shared_preferences.dart';

class _FakeConnection extends ConnectionNotifier {
  @override
  TunnelConnectionState build() =>
      TunnelConnectionState(status: ConnectionStatus.connected);

  @override
  Future<void> connect(
    String url, {
    bool clearState = true,
    bool force = false,
  }) async {}

  @override
  Future<void> reconnect() async {}
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  // The strings are read once for the file: rootBundle.loadString does not
  // complete when a later test body asks for the same asset again.
  setUpAll(() => loadTranslations('en'));

  late List<Map<String, dynamic>> sent;
  late ProviderContainer container;

  Future<void> pumpRoom(WidgetTester tester, {ConnectionNotifier? conn}) async {
    SharedPreferences.setMockInitialValues({});
    sent = [];
    container = ProviderContainer(
      overrides: [
        fleetTransportProvider.overrideWithValue((data) => sent.add(data)),
        connectionProvider.overrideWith(() => conn ?? _FakeConnection()),
      ],
    );
    addTearDown(container.dispose);
    await tester.pumpWidget(
      UncontrolledProviderScope(
        container: container,
        child: const MaterialApp(home: RoomScreen()),
      ),
    );
    await tester.pump();
  }

  void seed() {
    final n = container.read(fleetProvider.notifier);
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
        'name': 'room',
        'role': 'room',
        'workspace': '/ws',
      }, streamId: 'room'),
    );
    n.apply(
      fleetFrame('agent_spawn', {
        'name': 'alice',
        'role': 'main',
        'workspace': '/ws/.ggcode/worktrees/alice',
        'model': 'glm-5.2',
      }, streamId: 'alice'),
    );
    n.apply(
      fleetFrame('agent_status', {
        'status': 'working',
        'inflight': 'go test',
        'unread': 2,
        'approvals': 1,
      }, streamId: 'alice'),
    );
    n.apply(
      fleetFrame('room_post', {
        'cursor': 1,
        'at': '2026-12-28T01:00:00Z',
        'from': 'human',
        'kind': 'text',
        'text': '@alice please check the build',
      }, streamId: 'human'),
    );
    n.apply(
      fleetFrame('room_post', {
        'cursor': 2,
        'at': '2026-12-28T01:00:05Z',
        'from': 'alice',
        'kind': 'text',
        'text': 'on it, running **go test** now',
      }, streamId: 'alice'),
    );
    n.apply(
      fleetFrame('room_post', {
        'cursor': 3,
        'at': '2026-12-28T01:00:06Z',
        'from': 'system',
        'kind': 'system',
        'text': 'Room ready',
      }, streamId: 'system'),
    );
    n.apply(
      fleetFrame('agent_approval', {
        'agent': 'alice',
        'id': 'p1',
        'tool_name': 'bash',
        'input': 'go test ./...',
      }, streamId: 'alice'),
    );
    n.apply(
      fleetFrame('agent_text', {
        'cursor': 7,
        'kind': 'text',
        'text': 'running tests',
      }, streamId: 'alice'),
    );
    n.apply(
      fleetFrame('agent_text', {
        'cursor': 8,
        'kind': 'tool_call',
        'tool': 'bash',
        'tool_id': 'c1',
        'text': 'go test ./...',
      }, streamId: 'alice'),
    );
  }

  testWidgets(
    'the Room shows the roster, the stream and the approval card; the actions reach the host',
    (tester) async {
      await pumpRoom(tester);
      seed();
      await tester.pump();

      expect(find.text('Room'), findsWidgets);
      expect(
        find.text('3 agents · 1 working · 2 unread · 1 approvals'),
        findsOneWidget,
      );
      // The rail: the host first, then home and alice with her badges.
      expect(find.byKey(const ValueKey('room-agent-room')), findsOneWidget);
      expect(find.byKey(const ValueKey('room-agent-alice')), findsOneWidget);
      expect(find.textContaining('①2'), findsOneWidget);
      // The stream: human, agent (markdown) and system rows.
      expect(find.textContaining('@alice please check'), findsOneWidget);
      expect(find.byType(MarkdownBody), findsNWidgets(2));
      expect(find.text('Room ready'), findsOneWidget);
      // The approval card.
      expect(find.byKey(const ValueKey('room-approval-p1')), findsOneWidget);
      expect(find.text('go test ./...'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey('room-approve-p1')));
      await tester.pump();
      expect(sent, [
        {
          'type': 'approve',
          'data': {'agent': 'alice', 'id': 'p1'},
        },
      ]);

      // The composer posts as the human; the addressee becomes the action's agent.
      await tester.enterText(
        find.byKey(const ValueKey('room-input')),
        '  ship it  ',
      );
      await tester.tap(find.byKey(const ValueKey('room-send')));
      await tester.pump();
      expect(sent.last, {
        'type': 'room_post',
        'data': {'text': 'ship it'},
      });
    },
  );

  testWidgets(
    'the title shows the Room name from room_meta; Room mode off asks first and on goes at once; the rename box sends the name',
    (tester) async {
      await pumpRoom(tester);
      seed();
      container
          .read(fleetProvider.notifier)
          .apply(
            fleetFrame('room_meta', {'gen': 0, 'name': 'nova', 'on': true}),
          );
      await tester.pump();
      expect(find.text('Room · nova'), findsOneWidget);

      // Off asks first: Cancel sends nothing, the confirm sends room_mode off.
      await tester.tap(find.byKey(const ValueKey('room-mode')));
      await tester.pumpAndSettle();
      expect(find.textContaining('Turn off Room mode?'), findsOneWidget);
      await tester.tap(find.text('Cancel'));
      await tester.pumpAndSettle();
      expect(sent, isEmpty);
      await tester.tap(find.byKey(const ValueKey('room-mode')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('room-mode-confirm')));
      await tester.pumpAndSettle();
      expect(sent, [
        {
          'type': 'room_mode',
          'data': {'on': false},
        },
      ]);

      // The reset frame turns the switch off and drops the name; one tap turns
      // the mode on again.
      container
          .read(fleetProvider.notifier)
          .apply(
            fleetFrame('room_meta', {'gen': 1, 'reset': true, 'floor': 3}),
          );
      await tester.pump();
      expect(
        tester.widget<Text>(find.byKey(const ValueKey('room-title'))).data,
        'Room',
      );
      await tester.tap(find.byKey(const ValueKey('room-mode')));
      await tester.pumpAndSettle();
      expect(sent.last, {
        'type': 'room_mode',
        'data': {'on': true},
      });

      // Rename: the box opens, Save sends the trimmed name.
      await tester.tap(find.byKey(const ValueKey('room-rename')));
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const ValueKey('room-name-field')),
        '  orbit  ',
      );
      await tester.tap(find.byKey(const ValueKey('room-name-save')));
      await tester.pumpAndSettle();
      expect(sent.last, {
        'type': 'room_mode',
        'data': {'name': 'orbit'},
      });
    },
  );

  testWidgets(
    'tapping an agent opens its panel: focus, transcript, reply; back returns the focus to the Room',
    (tester) async {
      await pumpRoom(tester);
      seed();
      await tester.pump();

      await tester.tap(find.byKey(const ValueKey('room-agent-alice')));
      // Fixed pumps, not pumpAndSettle: a focused text field's cursor blinks
      // forever.
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 500));
      expect(find.byType(AgentPanelScreen), findsOneWidget);
      expect(sent.last, {
        'type': 'fleet_focus',
        'data': {'agent': 'alice'},
      });
      expect(find.text('alice'), findsWidgets);
      expect(find.text('working · go test · glm-5.2'), findsOneWidget);
      // The folded transcript: the text block and the tool card (open, no result yet).
      expect(find.textContaining('running tests'), findsOneWidget);
      // The tool name and its arguments appear twice: the tool card and the
      // approval card of that call.
      expect(find.text('bash'), findsNWidgets(2));
      expect(find.text('go test ./...'), findsNWidgets(2));
      // The approval card of this agent is shown in its panel too.
      expect(find.byKey(const ValueKey('room-reject-p1')), findsOneWidget);

      await tester.enterText(
        find.byKey(const ValueKey('room-reply')),
        'also run vet',
      );
      await tester.tap(find.byKey(const ValueKey('room-reply-send')));
      await tester.pump();
      expect(sent.last['type'], 'prompt');
      expect(sent.last['data']['agent'], 'alice');
      expect(sent.last['data']['text'], 'also run vet');

      await tester.tap(find.byKey(const ValueKey('room-back')));
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 500));
      expect(find.byType(AgentPanelScreen), findsNothing);
      expect(sent.last, {
        'type': 'fleet_focus',
        'data': {'agent': ''},
      });
    },
  );

  testWidgets('a share without a Room says so and disables the composer', (
    tester,
  ) async {
    await pumpRoom(tester);
    container
        .read(fleetProvider.notifier)
        .apply(
          fleetFrame('error', {
            'code': 'fleet_unavailable',
            'message': 'no Room',
          }),
        );
    await tester.pump();
    expect(
      find.text('This share has no Room (no agent fleet on the host).'),
      findsOneWidget,
    );
    expect(
      tester
          .widget<TextField>(find.byKey(const ValueKey('room-input')))
          .enabled,
      isFalse,
    );
  });
}
