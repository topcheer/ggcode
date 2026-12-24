package restart

import "testing"

// Windows runner shape of `tasklist /FO CSV /NH`: quoted fields, PID second.
const tasklistSample = `"ggcode.exe","2300","Console","1","123,456 K"` + "\r\n" +
	`"go.exe","2301","Console","1","9,800 K"` + "\r\n"

func TestTasklistCSVHasPID_ReadsTheQuotedPIDColumn(t *testing.T) {
	for _, pid := range []int{2300, 2301} {
		if !tasklistCSVHasPID([]byte(tasklistSample), pid) {
			t.Errorf("pid %d must be found in the quoted CSV body", pid)
		}
	}
}

func TestTasklistCSVHasPID_OtherColumnsDoNotMatch(t *testing.T) {
	// Session number and memory figures are not pids.
	for _, pid := range []int{1, 123, 456, 9, 800, 230, 23000} {
		if tasklistCSVHasPID([]byte(tasklistSample), pid) {
			t.Errorf("pid %d must not match another CSV column", pid)
		}
	}
}

func TestTasklistCSVHasPID_NoMatchAndUnparseableBodies(t *testing.T) {
	// Localized "no tasks" line: a single unquoted field, no PID column.
	noTasks := []byte("INFO: No tasks are running which match the specified criteria.\r\n")
	if tasklistCSVHasPID(noTasks, 2300) {
		t.Error("an INFO line has no PID column")
	}
	for _, body := range [][]byte{nil, []byte(""), []byte(`"ggcode.exe"`)} {
		if tasklistCSVHasPID(body, 2300) {
			t.Errorf("body %q must not report pid 2300", body)
		}
	}
}
