/// Folds an agent's ring items (`agent_text` frames: deltas of one
/// transcript) into the blocks a panel renders - the WebUI's rule: consecutive
/// text / reasoning items join, a tool_call opens a tool block carrying its
/// arguments, a tool_result closes the matching open tool block (by tool id,
/// else the newest open one), a prompt is the human's words shown aside.
library;

import '../../core/models/fleet.dart';

sealed class TranscriptBlock {
  const TranscriptBlock({required this.key});
  final String key;
}

class PromptBlock extends TranscriptBlock {
  const PromptBlock({required super.key, required this.text});
  final String text;
}

class TextBlock extends TranscriptBlock {
  const TextBlock({required super.key, required this.text, this.reasoning = false});
  final String text;
  final bool reasoning;
}

class ToolBlock extends TranscriptBlock {
  const ToolBlock({
    required super.key,
    required this.name,
    required this.args,
    this.result = '',
    this.isError = false,
    this.done = false,
  });
  final String name;
  final String args;
  final String result;
  final bool isError;
  final bool done;

  ToolBlock closeWith(String text, {bool error = false}) => ToolBlock(
        key: key,
        name: name,
        args: args,
        result: text,
        isError: error,
        done: true,
      );
}

/// A wake mirrored by an older host as a text item instead of the kind
/// "prompt".
const wakePrefix = '[wake] ';

List<TranscriptBlock> foldTranscript(List<AgentTextItem> items) {
  final blocks = <TranscriptBlock>[];
  for (var i = 0; i < items.length; i++) {
    final it = items[i];
    final key = '${it.cursor > 0 ? it.cursor : i}:${it.kind}';
    if (it.isPrompt) {
      blocks.add(PromptBlock(key: key, text: it.text));
      continue;
    }
    if (it.kind == 'text' || it.isReasoning) {
      var text = it.text;
      final reasoning = it.isReasoning;
      if (!reasoning && text.startsWith(wakePrefix)) {
        blocks.add(PromptBlock(key: key, text: text.substring(wakePrefix.length)));
        continue;
      }
      if (text.isEmpty) continue;
      final last = blocks.isNotEmpty ? blocks.last : null;
      if (last is TextBlock && last.reasoning == reasoning) {
        blocks[blocks.length - 1] = TextBlock(key: last.key, text: last.text + text, reasoning: reasoning);
      } else {
        blocks.add(TextBlock(key: key, text: text, reasoning: reasoning));
      }
      continue;
    }
    if (it.isToolCall) {
      blocks.add(ToolBlock(key: key, name: it.tool.isNotEmpty ? it.tool : 'tool', args: it.text));
      continue;
    }
    if (it.isToolResult) {
      // A tool call always precedes its result, so the newest open block is
      // the one (the ring keeps the tool id, the folded block does not need
      // it).
      ToolBlock? target;
      for (var j = blocks.length - 1; j >= 0; j--) {
        final b = blocks[j];
        if (b is ToolBlock && !b.done) {
          target = b;
          break;
        }
      }
      if (target != null) {
        blocks[blocks.indexOf(target)] = target.closeWith(it.text, error: it.isError);
      } else {
        blocks.add(ToolBlock(
          key: key,
          name: it.tool.isNotEmpty ? it.tool : 'tool',
          args: '',
          result: it.text,
          isError: it.isError,
          done: true,
        ));
      }
    }
  }
  return blocks;
}
