import 'package:flutter_test/flutter_test.dart';
import 'package:ggcode_mobile/core/models/fleet.dart';
import 'package:ggcode_mobile/features/room/transcript_blocks.dart';

AgentTextItem _i(int cursor, String kind, String text, {String tool = '', bool err = false}) =>
    AgentTextItem(cursor: cursor, at: '', kind: kind, text: text, tool: tool, isError: err);

void main() {
  test('consecutive text deltas join into one block; reasoning joins separately', () {
    final blocks = foldTranscript([
      _i(1, 'text', 'on '),
      _i(2, 'text', 'it'),
      _i(3, 'reasoning', 'think'),
      _i(4, 'reasoning', ' more'),
      _i(5, 'text', 'done'),
    ]);
    expect(blocks, [
      isA<TextBlock>().having((b) => b.text, 'text', 'on it'),
      isA<TextBlock>().having((b) => b.text, 'text', 'think more').having((b) => b.reasoning, 'reasoning', isTrue),
      isA<TextBlock>().having((b) => b.text, 'text', 'done'),
    ]);
  });

  test('a tool call opens a block and its result closes it', () {
    final blocks = foldTranscript([
      _i(1, 'text', 'looking'),
      _i(2, 'tool_call', '{"path":"a"}', tool: 'read_file'),
      _i(3, 'tool_result', 'contents', tool: 'read_file'),
      _i(4, 'tool_call', 'go test', tool: 'bash'),
      _i(5, 'tool_result', 'FAIL', tool: 'bash', err: true),
    ]);
    expect(blocks.length, 3);
    final call = blocks[1] as ToolBlock;
    expect(call.name, 'read_file');
    expect(call.args, '{"path":"a"}');
    expect(call.result, 'contents');
    expect(call.done, isTrue);
    expect(call.isError, isFalse);
    final failed = blocks[2] as ToolBlock;
    expect(failed.result, 'FAIL');
    expect(failed.isError, isTrue);
  });

  test('a result without a call is its own finished block', () {
    final blocks = foldTranscript([_i(1, 'tool_result', 'x', tool: 'ls')]);
    expect((blocks.single as ToolBlock).done, isTrue);
  });

  test('a prompt is the human words: the kind or the mirrored wake prefix', () {
    final blocks = foldTranscript([
      _i(1, 'prompt', '@alice please check'),
      _i(2, 'text', '[wake] @bob build it'),
      _i(3, 'text', 'ok'),
    ]);
    expect(blocks[0], isA<PromptBlock>().having((b) => b.text, 'text', '@alice please check'));
    expect(blocks[1], isA<PromptBlock>().having((b) => b.text, 'text', '@bob build it'));
    expect(blocks[2], isA<TextBlock>());
  });

  test('empty text items are dropped', () {
    expect(foldTranscript([_i(1, 'text', '')]), isEmpty);
  });
}
