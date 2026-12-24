package restart

import (
	"bytes"
	"encoding/csv"
	"strconv"
	"strings"
)

// tasklistCSVHasPID reports whether a `tasklist /FO CSV /NH` body lists pid
// in its PID column (the second field). Every field of that body is quoted
// ("ggcode.exe","2300","Console","1","12,345 K"), so a substring search for
// ",2300," never matches - which made processAlive report every pid as dead
// on Windows, including a live foreign seat's. Parsing the CSV also keeps a
// pid that merely equals another column (the session number, a memory
// figure) from matching.
func tasklistCSVHasPID(out []byte, pid int) bool {
	want := strconv.Itoa(pid)
	r := csv.NewReader(bytes.NewReader(out))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	for {
		rec, err := r.Read()
		if err != nil {
			return false
		}
		if len(rec) >= 2 && strings.TrimSpace(rec[1]) == want {
			return true
		}
	}
}
