package agent

import (
	"github.com/topcheer/ggcode/internal/permission"
)

type stubDenyPolicy struct {
	mode permission.PermissionMode
}
