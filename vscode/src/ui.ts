// OnboardUI implemented with VS Code's QuickPick and InputBox.
import * as vscode from "vscode";
import type { InputOptions, OnboardUI, PickItem } from "./onboarding";

type ValuedItem = vscode.QuickPickItem & { value: string };

const toItem = (item: PickItem): ValuedItem => ({
  label: item.label,
  description: item.description,
  detail: item.detail,
  value: item.value,
});

export class VscodeOnboardUI implements OnboardUI {
  async pick(title: string, placeholder: string, items: PickItem[]): Promise<string | undefined> {
    const picked = await vscode.window.showQuickPick<ValuedItem>(items.map(toItem), {
      title,
      placeHolder: placeholder,
      ignoreFocusOut: true,
    });
    return picked?.value;
  }

  /**
   * A QuickPick whose first entry is "use what I typed" whenever the typed
   * text is not one of the offered items: type an id, press Enter.
   */
  pickOrType(title: string, placeholder: string, items: PickItem[], typedItem: PickItem): Promise<string | undefined> {
    return new Promise<string | undefined>((resolve) => {
      const quickPick = vscode.window.createQuickPick<ValuedItem>();
      quickPick.title = title;
      quickPick.placeholder = placeholder;
      quickPick.ignoreFocusOut = true;

      const toItems = (typed: string): ValuedItem[] => {
        const base = items.map(toItem);
        const trimmed = typed.trim();
        if (!trimmed || items.some((i) => i.value === trimmed)) return base;
        return [
          { ...toItem(typedItem), label: `${typedItem.label}: ${trimmed}`, description: undefined, value: trimmed },
          ...base,
        ];
      };
      quickPick.items = toItems("");
      quickPick.onDidChangeValue((value) => {
        quickPick.items = toItems(value);
      });
      quickPick.onDidAccept(() => {
        const chosen = quickPick.activeItems[0]?.value ?? quickPick.value.trim();
        resolve(chosen || undefined);
        quickPick.hide();
      });
      // Escape / focus lost. Also fires after onDidAccept; the second resolve is a no-op.
      quickPick.onDidHide(() => resolve(undefined));
      quickPick.show();
    });
  }

  async input(title: string, placeholder: string, options?: InputOptions): Promise<string | undefined> {
    return vscode.window.showInputBox({
      title,
      placeHolder: placeholder,
      password: options?.password,
      value: options?.value,
      prompt: options?.prompt,
      ignoreFocusOut: true,
    });
  }

  withProgress<T>(title: string, fn: () => Promise<T>): Promise<T> {
    return Promise.resolve(
      vscode.window.withProgress({ location: vscode.ProgressLocation.Notification, title }, () => fn()),
    );
  }
}
