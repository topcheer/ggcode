package tool

import (
	"fmt"
	"os"
	"time"
)

// corruptStoreTimeLayout is the UTC instant appended to a quarantined store.
const corruptStoreTimeLayout = "20060102T150405.000000000Z"

// quarantineCorruptStore moves an unparseable JSON store aside as
// <path>.corrupt-<utc timestamp>, so the tool starts from an empty store on
// the next call instead of failing on every call until someone deletes the
// file by hand, and the damaged file stays available for inspection. Unlike
// the fixed ".corrupt" name macro and define_tool use, a second corruption
// never overwrites the first copy.
func quarantineCorruptStore(path string) error {
	return os.Rename(path, fmt.Sprintf("%s.corrupt-%s", path, time.Now().UTC().Format(corruptStoreTimeLayout)))
}
