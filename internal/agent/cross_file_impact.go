package agent

import (
	"go/ast"
	"sync"
	"time"
)

type crossFileImpactState struct {
	fired bool
	mu    sync.Mutex
}

func newCrossFileImpactState() *crossFileImpactState {
	return &crossFileImpactState{}
}

func (c *crossFileImpactState) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fired = false
}

const maxImpactFiles = 8

const maxScanFiles = 30

const impactScanTimeout = 5 * time.Second

type impactRemovedSymbol struct {
	name     string
	category string
}

type fileImpact struct {
	editedFile    string
	removedSyms   []impactRemovedSymbol
	affectedFiles []string
}

type impactPending struct {
	relPath string
	file    *ast.File
	near    []impactNearMiss
}

type impactSiblingScan struct {
	affectedSet map[string]bool
	pkgFiles    []*ast.File
	pendings    []impactPending
}

const maxImpactNearMiss = 32

type impactNearMiss struct {
	recv ast.Expr
	sel  string
}

type impactRefVisitor struct {
	names        map[string]bool
	methodOwners map[string]map[string]bool
	nearMiss     []impactNearMiss
	found        bool
}
