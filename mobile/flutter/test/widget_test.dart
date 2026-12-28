// This is a basic Flutter widget test.
//
// To perform an interaction with a widget in your test, use the WidgetTester
// utility in the flutter_test package. For example, you can send tap and scroll
// gestures. You can also use WidgetTester to find child widgets in the widget
// tree, read text, and verify that the values of widget properties are correct.

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'dart:io';

import 'package:ggcode_mobile/core/secure_storage.dart';
import 'package:ggcode_mobile/core/models/protocol.dart' as proto;
import 'package:ggcode_mobile/core/l10n/app_localizations.dart';
import 'package:ggcode_mobile/core/providers/fleet_provider.dart';
import 'package:ggcode_mobile/core/providers/session_provider.dart';
import 'package:ggcode_mobile/features/room/room_screen.dart';
import 'package:ggcode_mobile/core/theme/app_theme.dart';
import 'package:ggcode_mobile/features/chat/approval_sheet.dart';
import 'package:ggcode_mobile/features/chat/ask_user_screen.dart';
import 'package:ggcode_mobile/features/chat/chat_screen.dart';
import 'package:ggcode_mobile/features/chat/input_bar.dart';
import 'package:ggcode_mobile/features/connect/connect_screen.dart';
import 'package:ggcode_mobile/main.dart';

class _FakeConnectionNotifier extends ConnectionNotifier {
  int restoreCalls = 0;

  @override
  TunnelConnectionState build() =>
      TunnelConnectionState(status: ConnectionStatus.disconnected);

  @override
  Future<void> connect(
    String url, {
    bool clearState = true,
    bool force = false,
  }) async {}

  @override
  Future<void> restoreSelectedWorkspace() async {
    restoreCalls += 1;
  }

  @override
  Future<void> reconnect() async {}

  void emit(TunnelConnectionState next) {
    state = next.status == ConnectionStatus.connected && next.relaySync == null
        ? next.copyWith(sessionReady: true)
        : next;
  }
}

/// Records every frame the app hands to the tunnel so a test can assert that
/// a gesture sent nothing (the ask_user sheet: a barrier tap is a no-op).
class _RecordingConnectionNotifier extends _FakeConnectionNotifier {
  final List<Map<String, dynamic>> sent = [];

  @override
  void send(Map<String, dynamic> data) => sent.add(data);
}

class _ConnectedConnectionNotifier extends _FakeConnectionNotifier {
  @override
  TunnelConnectionState build() => TunnelConnectionState(
    status: ConnectionStatus.connected,
    url: 'wss://example.test/ws?token=abc',
    sessionReady: true,
  );
}

class _PreloadedWorkspaceCacheNotifier extends WorkspaceCacheNotifier {
  @override
  WorkspaceCacheState build() => WorkspaceCacheState(
    initialized: true,
    workspaces: {
      'workspace-1': WorkspaceRecord(
        key: 'workspace-1',
        displayName: 'example.test',
        lastSessionId: '',
        lastOpenedAt: DateTime.fromMillisecondsSinceEpoch(0),
      ),
    },
    sessions: const {},
    snapshots: const {},
    selectedWorkspaceKey: 'workspace-1',
  );

  @override
  Future<void> initialize() async {}
}

class _SelectedSessionWorkspaceCacheNotifier extends WorkspaceCacheNotifier {
  @override
  WorkspaceCacheState build() => WorkspaceCacheState(
    initialized: true,
    workspaces: {
      'workspace-1': WorkspaceRecord(
        key: 'workspace-1',
        displayName: 'example.test',
        lastSessionId: 'sess-1',
        lastOpenedAt: DateTime.fromMillisecondsSinceEpoch(0),
      ),
    },
    sessions: const {},
    snapshots: const {},
    selectedWorkspaceKey: 'workspace-1',
    selectedSessionId: 'sess-1',
  );

  @override
  Future<void> initialize() async {}
}

/// Empty workspace cache — initialized but no sessions/workspaces.
/// Used by tests that need AppShell to show ConnectScreen without
/// triggering real SharedPreferences/SQLite initialization.
class _EmptyWorkspaceCacheNotifier extends WorkspaceCacheNotifier {
  @override
  WorkspaceCacheState build() => const WorkspaceCacheState(
    initialized: true,
    workspaces: {},
    sessions: {},
    snapshots: {},
  );

  @override
  Future<void> initialize() async {}
}

void main() {
  late Directory cacheDir;
  setUp(() {
    SharedPreferences.setMockInitialValues({});
    SecureTokenStorage.disableForTesting();
    cacheDir = Directory.systemTemp.createTempSync(
      'ggcode_mobile_widget_cache_',
    );
    debugWorkspaceCacheDatabasePathOverride =
        '${cacheDir.path}/workspace_cache.sqlite';
  });

  tearDown(() {
    debugWorkspaceCacheDatabasePathOverride = null;
    if (cacheDir.existsSync()) {
      cacheDir.deleteSync(recursive: true);
    }
  });

  testWidgets('App shell renders', (WidgetTester tester) async {
    await tester.pumpWidget(const ProviderScope(child: GGCodeApp()));

    expect(find.byType(MaterialApp), findsOneWidget);
  });

  testWidgets('AskUserScreen adds keyboard inset padding', (
    WidgetTester tester,
  ) async {
    await tester.pumpWidget(
      ProviderScope(
        child: MediaQuery(
          data: const MediaQueryData(viewInsets: EdgeInsets.only(bottom: 240)),
          child: const MaterialApp(home: Material(child: AskUserScreen())),
        ),
      ),
    );

    final context = tester.element(find.byType(AskUserScreen));
    final container = ProviderScope.containerOf(context, listen: false);
    container
        .read(askUserProvider.notifier)
        .set(
          AskUserInfo(
            id: 'ask-1',
            title: 'Need input',
            msgId: 'msg-1',
            questions: [
              proto.AskUserQuestion(id: 'q1', prompt: 'Why?', kind: 'text'),
            ],
          ),
        );
    await tester.pumpAndSettle();

    final padding = tester.widget<AnimatedPadding>(
      find.byKey(const Key('askUserKeyboardPadding')),
    );
    expect(padding.padding, const EdgeInsets.only(bottom: 240));
  });

  testWidgets(
    'AppShell returns to ConnectScreen after leaving a disconnected session',
    (WidgetTester tester) async {
      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            connectionProvider.overrideWith(_FakeConnectionNotifier.new),
            workspaceCacheProvider.overrideWith(
              _EmptyWorkspaceCacheNotifier.new,
            ),
          ],
          child: const GGCodeApp(),
        ),
      );
      await tester.pump();
      // AppShell cross-fades Connect <-> Chat (AnimatedSwitcher, 300ms): let the
      // outgoing screen leave before asserting a single instance.
      await tester.pump(const Duration(milliseconds: 350));
      await tester.pump();

      expect(find.byType(ConnectScreen), findsOneWidget);

      final context = tester.element(find.byType(GGCodeApp));
      final container = ProviderScope.containerOf(context, listen: false);
      final notifier = container.read(
        connectionProvider.notifier,
      ) as _FakeConnectionNotifier;

      notifier.emit(
        TunnelConnectionState(
          status: ConnectionStatus.connected,
          url: 'wss://example.test/ws?token=abc',
        ),
      );
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 350));
      await tester.pump();
      expect(find.byType(ChatScreen), findsOneWidget);
      expect(find.byType(ConnectScreen), findsNothing);

      notifier.emit(
        TunnelConnectionState(status: ConnectionStatus.disconnected),
      );
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 350));
      await tester.pump();
      expect(find.byType(ConnectScreen), findsOneWidget);
      expect(find.byType(ChatScreen), findsNothing);
    },
  );

  testWidgets(
    'the connected shell shows the Room tab, badges it and switches to it',
    (WidgetTester tester) async {
      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            connectionProvider.overrideWith(_ConnectedConnectionNotifier.new),
            workspaceCacheProvider.overrideWith(
              _EmptyWorkspaceCacheNotifier.new,
            ),
            fleetTransportProvider.overrideWithValue((_) {}),
          ],
          child: const GGCodeApp(),
        ),
      );
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 350));
      await tester.pump();
      expect(find.byType(ConnectedShell), findsOneWidget);
      expect(find.byType(ChatScreen), findsOneWidget);
      expect(
        find.byType(RoomScreen, skipOffstage: false),
        findsOneWidget,
        reason: 'both tabs stay alive in the IndexedStack',
      );

      final container = ProviderScope.containerOf(
        tester.element(find.byType(GGCodeApp)),
        listen: false,
      );
      final fleet = container.read(fleetProvider.notifier);
      fleet.apply(
        fleetFrame('agent_spawn', {
          'name': 'home',
          'role': 'main',
          'workspace': '/ws',
          'home': true,
        }, streamId: 'home'),
      );
      fleet.apply(
        fleetFrame('agent_approval', {
          'agent': 'home',
          'id': 'p1',
          'tool_name': 'bash',
          'input': 'ls',
        }, streamId: 'home'),
      );
      fleet.apply(
        fleetFrame('room_post', {
          'cursor': 1,
          'at': '',
          'from': 'home',
          'kind': 'text',
          'text': 'done',
        }, streamId: 'home'),
      );
      await tester.pump();
      // On the Chat tab an agent post and an approval both count toward the badge.
      expect(container.read(fleetProvider).badge, 2);
      expect(find.text('2'), findsOneWidget);

      await tester.tap(find.byIcon(Icons.groups_outlined));
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 350));
      // The Room tab is the one shown: its posts are seen, the badge drops to
      // the approval that is still open.
      expect(container.read(fleetProvider).badge, 1);
      expect(find.text('1'), findsOneWidget);
    },
  );

  testWidgets(
    'AppShell keeps ConnectScreen during first connect when no cached session exists',
    (WidgetTester tester) async {
      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            connectionProvider.overrideWith(_FakeConnectionNotifier.new),
            workspaceCacheProvider.overrideWith(
              _EmptyWorkspaceCacheNotifier.new,
            ),
          ],
          child: const GGCodeApp(),
        ),
      );
      await tester.pump();
      // AppShell cross-fades Connect <-> Chat (AnimatedSwitcher, 300ms): let the
      // outgoing screen leave before asserting a single instance.
      await tester.pump(const Duration(milliseconds: 350));
      await tester.pump();

      expect(find.byType(ConnectScreen), findsOneWidget);

      final context = tester.element(find.byType(GGCodeApp));
      final container = ProviderScope.containerOf(context, listen: false);
      final notifier = container.read(
        connectionProvider.notifier,
      ) as _FakeConnectionNotifier;
      final cache = container.read(workspaceCacheProvider.notifier);

      cache.setPendingUrl('wss://example.test/ws?token=abc');
      notifier.emit(
        TunnelConnectionState(
          status: ConnectionStatus.connecting,
          url: 'wss://example.test/ws?token=abc',
        ),
      );
      await tester.pump();
      // AppShell cross-fades Connect <-> Chat (AnimatedSwitcher, 300ms): let the
      // outgoing screen leave before asserting a single instance.
      await tester.pump(const Duration(milliseconds: 350));
      await tester.pump();

      expect(find.byType(ConnectScreen), findsOneWidget);
      expect(find.byType(ChatScreen), findsNothing);
    },
  );

  testWidgets('connecting view offers Cancel and returns to the URL form', (
    WidgetTester tester,
  ) async {
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          connectionProvider.overrideWith(_FakeConnectionNotifier.new),
          workspaceCacheProvider.overrideWith(_EmptyWorkspaceCacheNotifier.new),
        ],
        child: const GGCodeApp(),
      ),
    );
    await tester.pump();
    // AppShell cross-fades Connect <-> Chat (AnimatedSwitcher, 300ms): let the
    // outgoing screen leave before asserting a single instance.
    await tester.pump(const Duration(milliseconds: 350));
    await tester.pump();

    final context = tester.element(find.byType(GGCodeApp));
    final container = ProviderScope.containerOf(context, listen: false);
    final notifier =
        container.read(connectionProvider.notifier) as _FakeConnectionNotifier;

    // The immersive progress view (a hung handshake, or a connected socket
    // whose host never sends session data).
    notifier.emit(
      TunnelConnectionState(
        status: ConnectionStatus.connecting,
        url: 'wss://example.test/ws?token=abc',
      ),
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 350));
    await tester.pump();

    expect(find.byType(ConnectScreen), findsOneWidget);
    expect(find.text(t('connect.button_connect')), findsNothing);
    expect(find.text(t('common.cancel')), findsOneWidget);

    await tester.tap(find.text(t('common.cancel')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 350));
    await tester.pump();

    expect(
      container.read(connectionProvider).status,
      ConnectionStatus.disconnected,
    );
    // Back on the URL form: the primary action is reachable again.
    expect(find.text(t('connect.button_connect')), findsOneWidget);
  });

  testWidgets(
    'AppShell does not auto-restore when workspace selection changes after startup',
    (WidgetTester tester) async {
      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            connectionProvider.overrideWith(_FakeConnectionNotifier.new),
            workspaceCacheProvider.overrideWith(
              _EmptyWorkspaceCacheNotifier.new,
            ),
          ],
          child: const GGCodeApp(),
        ),
      );
      await tester.pump();
      await tester.pump();

      final context = tester.element(find.byType(GGCodeApp));
      final container = ProviderScope.containerOf(context, listen: false);
      final notifier = container.read(
        connectionProvider.notifier,
      ) as _FakeConnectionNotifier;
      final cache = container.read(workspaceCacheProvider.notifier);

      expect(notifier.restoreCalls, 0);

      cache.setPendingUrl('wss://example.test/ws?token=abc');
      await tester.pump();
      // AppShell cross-fades Connect <-> Chat (AnimatedSwitcher, 300ms): let the
      // outgoing screen leave before asserting a single instance.
      await tester.pump(const Duration(milliseconds: 350));
      await tester.pump();

      expect(notifier.restoreCalls, 0);
    },
  );

  testWidgets('AppShell bootstraps auto-restore once for preloaded workspace', (
    WidgetTester tester,
  ) async {
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          connectionProvider.overrideWith(_FakeConnectionNotifier.new),
          workspaceCacheProvider.overrideWith(
            _PreloadedWorkspaceCacheNotifier.new,
          ),
        ],
        child: const GGCodeApp(),
      ),
    );
    await tester.pump();
    await tester.pump();

    final context = tester.element(find.byType(GGCodeApp));
    final container = ProviderScope.containerOf(context, listen: false);
    final notifier =
        container.read(connectionProvider.notifier) as _FakeConnectionNotifier;

    expect(notifier.restoreCalls, 1);

    await tester.pump();
    // AppShell cross-fades Connect <-> Chat (AnimatedSwitcher, 300ms): let the
    // outgoing screen leave before asserting a single instance.
    await tester.pump(const Duration(milliseconds: 350));
    await tester.pump();

    expect(notifier.restoreCalls, 1);
  });

  testWidgets('ChatScreen shows relay sync banner while catch-up is pending', (
    WidgetTester tester,
  ) async {
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          connectionProvider.overrideWith(_FakeConnectionNotifier.new),
          workspaceCacheProvider.overrideWith(
            _SelectedSessionWorkspaceCacheNotifier.new,
          ),
        ],
        child: const GGCodeApp(),
      ),
    );
    await tester.pumpAndSettle();

    final context = tester.element(find.byType(GGCodeApp));
    final container = ProviderScope.containerOf(context, listen: false);
    final notifier =
        container.read(connectionProvider.notifier) as _FakeConnectionNotifier;

    notifier.emit(
      TunnelConnectionState(
        status: ConnectionStatus.connected,
        url: 'wss://example.test/ws?token=abc',
        relaySync: const RelaySyncState(
          phase: RelaySyncPhase.replaying,
          remainingReplayCount: 12,
          resumeMode: 'full_history',
        ),
      ),
    );
    await tester.pump();
    // AppShell cross-fades Connect <-> Chat (AnimatedSwitcher, 300ms): let the
    // outgoing screen leave before asserting a single instance.
    await tester.pump(const Duration(milliseconds: 350));
    await tester.pump();

    expect(find.byType(ChatScreen), findsOneWidget);
    expect(find.byKey(const Key('relay-sync-banner')), findsOneWidget);
  });

  testWidgets('AppShell ask_user modal dismisses composer focus', (
    WidgetTester tester,
  ) async {
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          connectionProvider.overrideWith(_FakeConnectionNotifier.new),
          workspaceCacheProvider.overrideWith(_EmptyWorkspaceCacheNotifier.new),
        ],
        child: const GGCodeApp(),
      ),
    );
    await tester.pump();
    await tester.pump();

    final context = tester.element(find.byType(GGCodeApp));
    final container = ProviderScope.containerOf(context, listen: false);
    final notifier =
        container.read(connectionProvider.notifier) as _FakeConnectionNotifier;
    notifier.emit(
      TunnelConnectionState(
        status: ConnectionStatus.connected,
        url: 'wss://example.test/ws?token=abc',
      ),
    );
    await tester.pump();
    // AppShell cross-fades Connect <-> Chat (AnimatedSwitcher, 300ms): let the
    // outgoing screen leave before asserting a single instance.
    await tester.pump(const Duration(milliseconds: 350));
    await tester.pump();

    expect(find.byType(ChatScreen), findsOneWidget);

    await tester.showKeyboard(find.byType(EditableText));
    await tester.pump();
    expect(tester.testTextInput.isVisible, isTrue);

    container
        .read(askUserProvider.notifier)
        .set(
          AskUserInfo(
            id: 'ask-focus',
            title: 'Choose one',
            msgId: 'msg-focus',
            questions: [
              proto.AskUserQuestion(
                id: 'q1',
                prompt: 'Pick one',
                kind: 'single',
                choices: [proto.AskUserChoice(id: 'a', label: 'A')],
              ),
            ],
          ),
        );
    await tester.pumpAndSettle();
    expect(find.byType(AskUserScreen), findsOneWidget);
    expect(tester.testTextInput.isVisible, isFalse);
  });

  testWidgets(
    'AppShell ask_user sheet: a barrier tap and a drag are no-ops, the ✕ cancels',
    (WidgetTester tester) async {
      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            connectionProvider.overrideWith(_RecordingConnectionNotifier.new),
            workspaceCacheProvider.overrideWith(
              _EmptyWorkspaceCacheNotifier.new,
            ),
          ],
          child: const GGCodeApp(),
        ),
      );
      await tester.pump();
      await tester.pump();

      final context = tester.element(find.byType(GGCodeApp));
      final container = ProviderScope.containerOf(context, listen: false);
      final notifier = container.read(
        connectionProvider.notifier,
      ) as _RecordingConnectionNotifier;
      notifier.emit(
        TunnelConnectionState(
          status: ConnectionStatus.connected,
          url: 'wss://example.test/ws?token=abc',
        ),
      );
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 350));
      await tester.pump();

      container
          .read(askUserProvider.notifier)
          .set(
            AskUserInfo(
              id: 'ask-barrier',
              title: 'Choose one',
              msgId: 'msg-barrier',
              questions: [
                proto.AskUserQuestion(
                  id: 'q1',
                  prompt: 'Pick one',
                  kind: 'single',
                  choices: [proto.AskUserChoice(id: 'a', label: 'A')],
                ),
              ],
            ),
          );
      await tester.pumpAndSettle();
      expect(find.byType(AskUserScreen), findsOneWidget);

      // The barrier above the sheet: nothing happens - no frame, the sheet
      // stays, the question stays pending.
      final barrier = tester.getTopLeft(find.byType(AskUserScreen));
      await tester.tapAt(Offset(barrier.dx + 10, 10));
      await tester.pumpAndSettle();
      expect(find.byType(AskUserScreen), findsOneWidget);
      expect(container.read(askUserProvider), isNotNull);
      expect(notifier.sent, isEmpty);

      // Dragging the sheet down does not dismiss it either.
      await tester.drag(find.byType(AskUserScreen), const Offset(0, 400));
      await tester.pumpAndSettle();
      expect(find.byType(AskUserScreen), findsOneWidget);
      expect(notifier.sent, isEmpty);

      // The system back cannot pop it either (the binding routes the pop to
      // the navigator, which honours PopScope).
      await tester.binding.handlePopRoute();
      await tester.pumpAndSettle();
      expect(find.byType(AskUserScreen), findsOneWidget);
      expect(notifier.sent, isEmpty);

      // Cancel is explicit: the header's ✕ sends cancelled and closes.
      await tester.tap(find.byIcon(Icons.close));
      await tester.pumpAndSettle();
      expect(find.byType(AskUserScreen), findsNothing);
      expect(container.read(askUserProvider), isNull);
      final cancelled = notifier.sent
          .where((f) => f['type'] == 'ask_user_response')
          .toList();
      expect(cancelled, hasLength(1));
      expect(cancelled.single['data']['status'], 'cancelled');
      expect(cancelled.single['data']['id'], 'ask-barrier');
    },
  );

  testWidgets('Approval sheet dismisses composer focus when shown', (
    WidgetTester tester,
  ) async {
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          connectionProvider.overrideWith(_ConnectedConnectionNotifier.new),
        ],
        child: const MaterialApp(home: ChatScreen()),
      ),
    );
    await tester.pumpAndSettle();

    await tester.showKeyboard(find.byType(EditableText));
    await tester.pump();
    expect(tester.testTextInput.isVisible, isTrue);

    final context = tester.element(find.byType(ChatScreen));
    final container = ProviderScope.containerOf(context, listen: false);
    container
        .read(approvalProvider.notifier)
        .set(
          ApprovalInfo(
            id: 'approval-1',
            toolName: 'run_command',
            input: 'go test ./...',
          ),
        );
    await tester.pumpAndSettle();
    expect(find.byType(ApprovalSheet), findsOneWidget);
    expect(tester.testTextInput.isVisible, isFalse);
  });

  testWidgets('ChatScreen tap in message area dismisses composer focus', (
    WidgetTester tester,
  ) async {
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          connectionProvider.overrideWith(_ConnectedConnectionNotifier.new),
        ],
        child: const MaterialApp(home: ChatScreen()),
      ),
    );
    await tester.pumpAndSettle();

    await tester.showKeyboard(find.byType(EditableText));
    await tester.pump();
    expect(tester.testTextInput.isVisible, isTrue);

    // #4585: the default 800x600 test viewport is expanded width, so the
    // session rail adds a second ListView. The message list is the last
    // one (chat body renders after the rail in the Row).
    await tester.tapAt(tester.getCenter(find.byType(ListView).last));
    await tester.pump();

    expect(tester.testTextInput.isVisible, isFalse);
  });

  testWidgets('ChatScreen uses tool display name as card title', (
    WidgetTester tester,
  ) async {
    await tester.pumpWidget(
      const ProviderScope(child: MaterialApp(home: ChatScreen())),
    );

    final context = tester.element(find.byType(ChatScreen));
    final container = ProviderScope.containerOf(context, listen: false);
    final notifier = container.read(chatProvider.notifier);

    notifier.handleToolCall(
      proto.ToolCallData(
        toolId: 'tool-1',
        toolName: 'run_command',
        displayName: 'Build Android APK',
        args: '{"command":"flutter build apk"}',
        detail: 'flutter build apk',
      ),
      messageId: 'ev-0001',
    );

    await tester.pump();

    expect(find.textContaining('Build Android APK'), findsOneWidget);
    expect(find.textContaining('flutter build apk'), findsOneWidget);
    expect(find.text('(Run Command)'), findsNothing);
  });

  testWidgets('Tool cards show a working badge until the result arrives', (
    WidgetTester tester,
  ) async {
    await tester.pumpWidget(
      const ProviderScope(child: MaterialApp(home: ChatScreen())),
    );

    final context = tester.element(find.byType(ChatScreen));
    final container = ProviderScope.containerOf(context, listen: false);
    final notifier = container.read(chatProvider.notifier);

    notifier.handleToolCall(
      proto.ToolCallData(
        toolId: 'tool-2',
        toolName: 'run_command',
        displayName: 'Run command',
        args: '{"command":"go test ./..."}',
        detail: 'go test ./...',
      ),
      messageId: 'ev-tool-2',
    );
    await tester.pump();

    expect(
      find.byKey(const Key('toolStatusWorking-ev-tool-2')),
      findsOneWidget,
    );
    expect(find.byKey(const Key('toolStatusDone-ev-tool-2')), findsNothing);

    notifier.handleToolResult(
      proto.ToolResultData(
        toolId: 'tool-2',
        toolName: 'run_command',
        result: 'ok',
        isError: false,
      ),
    );
    await tester.pump();

    expect(find.byKey(const Key('toolStatusWorking-ev-tool-2')), findsNothing);
    expect(find.byKey(const Key('toolStatusDone-ev-tool-2')), findsOneWidget);
  });

  testWidgets('Task tool cards show summary collapsed and payload expanded', (
    WidgetTester tester,
  ) async {
    await tester.pumpWidget(
      const ProviderScope(child: MaterialApp(home: ChatScreen())),
    );

    final context = tester.element(find.byType(ChatScreen));
    final container = ProviderScope.containerOf(context, listen: false);
    final notifier = container.read(chatProvider.notifier);

    notifier.handleToolCall(
      proto.ToolCallData(
        toolId: 'tool-task',
        toolName: 'task_get',
        displayName: 'Task',
        args: '{"taskId":"task-1"}',
        detail: 'task-1',
      ),
      messageId: 'ev-tool-task',
    );
    notifier.handleToolResult(
      proto.ToolResultData(
        toolId: 'tool-task',
        toolName: 'task_get',
        result: '{"id":"task-1","subject":"Fix tunnel parity","status":"in_progress"}',
        summary: 'Fix tunnel parity [in progress] — task-1',
        payload:
            'Task ID: task-1\nStatus: in progress\nSubject: Fix tunnel parity',
        payloadMode: 'task_fields',
        isError: false,
      ),
    );

    await tester.pump();

    expect(
      find.text('Fix tunnel parity [in progress] — task-1'),
      findsOneWidget,
    );
    expect(find.text('Task ID: task-1'), findsNothing);

    await tester.tap(find.text('Fix tunnel parity [in progress] — task-1'));
    await tester.pumpAndSettle();

    expect(find.textContaining('Task ID: task-1'), findsOneWidget);
  });

  testWidgets('Thinking cards render expanded and can collapse', (
    WidgetTester tester,
  ) async {
    await tester.pumpWidget(
      const ProviderScope(child: MaterialApp(home: ChatScreen())),
    );

    final context = tester.element(find.byType(ChatScreen));
    final container = ProviderScope.containerOf(context, listen: false);
    final notifier = container.read(chatProvider.notifier);

    notifier.handleReasoningChunk(
      proto.TextData(id: 'reason-1', chunk: 'step 1', done: false),
    );
    await tester.pump();

    expect(find.byKey(const Key('reasoningBubble-reason-1')), findsOneWidget);
    expect(find.byKey(const Key('reasoningBody-reason-1')), findsOneWidget);

    await tester.tap(find.byKey(const Key('reasoningToggle-reason-1')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('reasoningBody-reason-1')), findsNothing);
    expect(find.textContaining('step 1'), findsOneWidget);
  });

  testWidgets(
    'ChatScreen renders shell commands and terminal output distinctly',
    (WidgetTester tester) async {
      await tester.pumpWidget(
        const ProviderScope(child: MaterialApp(home: ChatScreen())),
      );

      final context = tester.element(find.byType(ChatScreen));
      final container = ProviderScope.containerOf(context, listen: false);
      final notifier = container.read(chatProvider.notifier);

      notifier.addRemoteUserMessage(
        'git status',
        messageId: 'shell-cmd',
        kind: 'shell_command',
      );
      notifier.handleTextChunk(
        proto.TextData(
          id: 'shell-out',
          chunk: '\u001b[32mok\u001b[0m\n',
          done: false,
          kind: 'shell_output',
        ),
      );

      await tester.pump();

      expect(
        find.byKey(const Key('shellCommandBubble-shell-cmd')),
        findsOneWidget,
      );
      expect(
        find.byKey(const Key('shellOutputBubble-shell-out')),
        findsOneWidget,
      );
      expect(find.text('git status'), findsOneWidget);
      expect(find.text('Terminal'), findsOneWidget);
    },
  );

  testWidgets(
    'ChatScreen shows an agent tab when activity arrives before spawn',
    (WidgetTester tester) async {
      await tester.pumpWidget(
        const ProviderScope(child: MaterialApp(home: ChatScreen())),
      );

      final context = tester.element(find.byType(ChatScreen));
      final container = ProviderScope.containerOf(context, listen: false);
      final notifier = container.read(connectionProvider.notifier);

      notifier.handleIncomingForTest(
        proto.WsMessage(
          sessionId: 'sess-1',
          eventId: 'ev-000000001',
          type: 'subagent_tool_call',
          data: {
            'agent_id': 'sa-1',
            'tool_id': 'tool-1',
            'tool_name': 'read_file',
            'display_name': 'Read',
            'args': '{"path":"a.txt"}',
            'detail': 'a.txt',
          },
        ),
      );
      await tester.pump();

      expect(find.byType(TabBar), findsOneWidget);
      expect(
        find.descendant(of: find.byType(TabBar), matching: find.text('sa-1')),
        findsOneWidget,
      );
      expect(
        find.descendant(of: find.byType(TabBar), matching: find.byType(Tab)),
        findsNWidgets(2),
      );
    },
  );

  testWidgets(
    'ChatScreen shows an agent tab for live session activity after active_session',
    (WidgetTester tester) async {
      await tester.pumpWidget(
        const ProviderScope(child: MaterialApp(home: ChatScreen())),
      );

      final context = tester.element(find.byType(ChatScreen));
      final container = ProviderScope.containerOf(context, listen: false);
      final notifier = container.read(connectionProvider.notifier);

      notifier.handleIncomingForTest(
        proto.WsMessage(
          sessionId: 'sess-live',
          type: 'active_session',
          data: {'session_id': 'sess-live'},
        ),
      );
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 10));

      notifier.handleIncomingForTest(
        proto.WsMessage(
          sessionId: 'sess-live',
          eventId: 'ev-000000010',
          type: 'subagent_tool_call',
          data: {
            'agent_id': 'sa-live',
            'tool_id': 'tool-1',
            'tool_name': 'read_file',
            'display_name': 'Read',
            'args': '{"path":"a.txt"}',
            'detail': 'a.txt',
          },
        ),
      );
      await tester.pump();

      expect(find.byType(TabBar), findsOneWidget);
      expect(
        find.descendant(
          of: find.byType(TabBar),
          matching: find.text('sa-live'),
        ),
        findsOneWidget,
      );
      expect(
        find.descendant(of: find.byType(TabBar), matching: find.byType(Tab)),
        findsNWidgets(2),
      );
    },
  );

  testWidgets('ChatScreen uses readable tab text colors in light theme', (
    WidgetTester tester,
  ) async {
    await tester.pumpWidget(
      const ProviderScope(child: MaterialApp(home: ChatScreen())),
    );

    final context = tester.element(find.byType(ChatScreen));
    final container = ProviderScope.containerOf(context, listen: false);
    container.read(themeProvider.notifier).setTheme('light');
    final notifier = container.read(connectionProvider.notifier);

    notifier.handleIncomingForTest(
      proto.WsMessage(
        sessionId: 'sess-light',
        eventId: 'ev-000000011',
        type: 'subagent_tool_call',
        data: {
          'agent_id': 'sa-light',
          'tool_id': 'tool-1',
          'tool_name': 'read_file',
          'display_name': 'Read File',
          'args': '{"path":"a.txt"}',
          'detail': 'a.txt',
        },
      ),
    );
    await tester.pump();

    final label = tester.widget<Text>(find.text('sa-light'));
    expect(label.style?.color, AppColors.textPrimary);
  });

  testWidgets('InputBar stays enabled while agent is busy', (
    WidgetTester tester,
  ) async {
    final controller = TextEditingController();
    addTearDown(controller.dispose);

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          connectionProvider.overrideWith(_FakeConnectionNotifier.new),
        ],
        child: MaterialApp(
          home: Scaffold(body: InputBar(controller: controller)),
        ),
      ),
    );

    final context = tester.element(find.byType(InputBar));
    final container = ProviderScope.containerOf(context, listen: false);
    final notifier =
        container.read(connectionProvider.notifier) as _FakeConnectionNotifier;
    notifier.emit(
      TunnelConnectionState(
        status: ConnectionStatus.connected,
        url: 'wss://example.test/ws?token=abc',
      ),
    );
    container.read(agentStatusProvider.notifier).set('busy');
    container.read(agentStatusMessageProvider.notifier).set('read_file');
    await tester.pump();

    final textField = tester.widget<TextField>(find.byType(TextField));
    expect(textField.enabled, isTrue);
    // When agent is busy and can send, the stop button is shown (not send).
    expect(find.byIcon(Icons.stop_circle), findsOneWidget);
  });

  testWidgets('InputBar offers Send next to Stop while busy once drafted', (
    WidgetTester tester,
  ) async {
    final controller = TextEditingController();
    addTearDown(controller.dispose);

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          connectionProvider.overrideWith(_FakeConnectionNotifier.new),
        ],
        child: MaterialApp(
          home: Scaffold(body: InputBar(controller: controller)),
        ),
      ),
    );

    final context = tester.element(find.byType(InputBar));
    final container = ProviderScope.containerOf(context, listen: false);
    final notifier =
        container.read(connectionProvider.notifier) as _FakeConnectionNotifier;
    notifier.emit(
      TunnelConnectionState(
        status: ConnectionStatus.connected,
        url: 'wss://example.test/ws?token=abc',
      ),
    );
    container.read(agentStatusProvider.notifier).set('busy');
    await tester.pump();
    expect(find.byIcon(Icons.stop_circle), findsOneWidget);
    expect(find.byIcon(Icons.send), findsNothing);

    // Drafting while the agent works: the placeholder says you can still
    // send, so Send must appear - without taking Stop away.
    await tester.enterText(find.byType(TextField), 'queued while running');
    await tester.pump();
    // AnimatedSwitcher (micro duration): let the Row fade in.
    await tester.pump(const Duration(milliseconds: 400));
    await tester.pump();
    expect(find.byIcon(Icons.stop_circle), findsOneWidget);
    expect(find.byIcon(Icons.send), findsOneWidget);

    final messagesBefore = container.read(chatProvider).length;
    await tester.tap(find.byIcon(Icons.send));
    await tester.pump();

    expect(container.read(chatProvider).length, messagesBefore + 1);
    expect(controller.text, isEmpty);
    // addUserMessage schedules a 5s delivery watchdog; let it fire so the
    // test leaves no pending timer behind.
    await tester.pump(const Duration(seconds: 6));
  });

  testWidgets('workspace scanner allows manual URL entry', (
    WidgetTester tester,
  ) async {
    await tester.pumpWidget(
      const ProviderScope(child: MaterialApp(home: ChatScreen())),
    );

    await tester.tap(find.byIcon(Icons.qr_code_scanner));
    await tester.pumpAndSettle();

    expect(
      find.byKey(const Key('workspaceScannerManualUrlField')),
      findsOneWidget,
    );
    expect(
      find.byKey(const Key('workspaceScannerManualConnectButton')),
      findsOneWidget,
    );
  });

  testWidgets(
    '#2816 drag-dismissing the ask_user sheet clears the provider and lets the next questionnaire open',
    (WidgetTester tester) async {
      await tester.pumpWidget(
        const ProviderScope(child: MaterialApp(home: _AskUserSheetHarness())),
      );

      AskUserInfo questionnaire(int n) => AskUserInfo(
        id: 'ask-$n',
        title: 'Need input $n',
        msgId: '',
        questions: [
          proto.AskUserQuestion(id: 'q1', prompt: 'Why?', kind: 'text'),
        ],
      );

      final container = ProviderScope.containerOf(
        tester.element(find.byType(SizedBox)),
      );
      // Questionnaire A arrives -> sheet opens.
      container.read(askUserProvider.notifier).set(questionnaire(1));
      await tester.pumpAndSettle();
      expect(find.byType(AskUserScreen), findsOneWidget);

      // User drags the sheet away via the handle bar (gesture dismiss —
      // no cancel button involved).
      final sheetTopLeft = tester.getTopLeft(find.byType(AskUserScreen));
      await tester.dragFrom(
        sheetTopLeft + const Offset(20, 10),
        const Offset(0, 400),
      );
      await tester.pumpAndSettle();

      // #2816: the dismiss must be treated as cancel — provider cleared, so
      // the sheet's open edge (prev==null) can fire for the next one.
      expect(container.read(askUserProvider), isNull);

      // Questionnaire B arrives -> sheet opens again (pre-fix: never shown).
      container.read(askUserProvider.notifier).set(questionnaire(2));
      await tester.pumpAndSettle();
      expect(find.byType(AskUserScreen), findsOneWidget);
    },
  );
}

// Mirrors main.dart's sheet-open listener, including the #2816
// gesture-dismiss recovery in whenComplete.
class _AskUserSheetHarness extends ConsumerWidget {
  const _AskUserSheetHarness();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    ref.listen<AskUserInfo?>(askUserProvider, (prev, next) {
      if (next != null && prev == null) {
        showModalBottomSheet(
          context: context,
          isScrollControlled: true,
          backgroundColor: Colors.transparent,
          builder: (_) => const AskUserScreen(),
        ).whenComplete(() {
          final pending = ref.read(askUserProvider);
          if (pending != null) {
            cancelPendingAskUser(ref, pending.id);
          }
        });
      }
    });
    return const Scaffold(body: SizedBox.shrink());
  }
}
