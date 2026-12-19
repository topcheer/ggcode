package tui2

import "strings"

// cronDocSyncReminderSuffix is appended to scheduled-job prompts so the run
// can be correlated back to its cron entry. It mirrors the legacy TUI text.
const cronDocSyncReminderSuffix = "\n\n[Reminder] If this task involves code changes, update related documentation (docs/guide/, README.md, docs/design/) to keep them in sync."

// WithCronDocSyncReminder decorates a cron prompt once.
func WithCronDocSyncReminder(prompt string) string {
	if strings.HasSuffix(prompt, cronDocSyncReminderSuffix) {
		return prompt
	}
	return prompt + cronDocSyncReminderSuffix
}

// StripCronDocSyncReminder removes the decoration added by
// WithCronDocSyncReminder so outcome matching can compare the original prompt.
func StripCronDocSyncReminder(prompt string) string {
	return strings.TrimSuffix(prompt, cronDocSyncReminderSuffix)
}
