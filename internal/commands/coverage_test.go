package commands

import (
	"testing"
)

func TestLoaderCommandDirs(t *testing.T) {
	l := &Loader{}
	dirs := l.CommandDirs()
	_ = dirs
}

func TestLoaderList(t *testing.T) {
	l := &Loader{}
	cmds := l.List()
	_ = cmds
}
