// notification regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package mcp

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

// ---- from zz_issue3044_test.go ----

func TestIssue3044_V1_JSONRPCErrorNotInfra(t *testing.T) {
	rpcErr := &Error{Code: -32603, Message: "Internal error: upstream server error"}
	wrapped := fmt.Errorf("mcp[srv]: tools/call: %w", rpcErr)
	if isInfraError(wrapped) {
		t.Fatal("JSON-RPC semantic error with infra-looking text must not classify as infra")
	}

	decorated := decorateSpecError(fmt.Errorf("mcp[srv]: tools/call: %w", rpcErr))
	if decorated != nil && isInfraError(decorated) {
		t.Fatal("decorated JSON-RPC error must not classify as infra")
	}

	if !isInfraError(errors.New("dial tcp: connection refused")) {
		t.Fatal("transport error must still classify as infra")
	}
}

func TestIssue3044_V1_ThreeSemanticErrorsDoNotOpenBreaker(t *testing.T) {
	b := newServerBreaker("semantic")
	for i := 0; i < 3; i++ {
		err := fmt.Errorf("mcp[srv]: tools/call: %w",
			&Error{Code: -32603, Message: "Internal error: upstream server error"})

		if isInfraError(err) {
			b.recordFailure(err)
		} else {
			b.recordSuccess()
		}
	}
	if blocked, _ := b.gate(); blocked {
		t.Fatalf("breaker must stay closed after 3 semantic errors")
	}
}

func TestIssue3044_V2_PendingURLElicitationsBounded(t *testing.T) {
	c := &Client{name: "flood"}
	for i := 0; i < pendingURLElicitationsCap+50; i++ {
		c.trackURLElicitation(fmt.Sprintf("el-%d", i))
	}
	c.mu.Lock()
	n := len(c.pendingURLElicitations)
	c.mu.Unlock()
	if n > pendingURLElicitationsCap {
		t.Fatalf("pending set must stay bounded at %d, grew to %d", pendingURLElicitationsCap, n)
	}
}

func TestIssue3044_V3_ResultAndErrorRejected(t *testing.T) {
	_, err := ParseMessage([]byte(`{"jsonrpc":"2.0","id":1,"result":{},"error":{"code":-32600,"message":"x"}}`))
	if err == nil {
		t.Fatal("message with both result and error must be rejected")
	}
}

func TestIssue3044_V3_NullIDIsNotification(t *testing.T) {
	msg, err := ParseMessage([]byte(`{"jsonrpc":"2.0","id":null,"method":"notifications/initialized"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, isReq := msg.(*Request); isReq {
		t.Fatal("null id must be parsed as Notification, not Request")
	}
	if _, isNotif := msg.(*Notification); !isNotif {
		t.Fatalf("expected Notification, got %T", msg)
	}
}

// ---- from zz_issue4882_test.go ----

func TestPutIfFreshDropsStaleRefill(t *testing.T) {
	lc := &listingCache{}
	cur := lc.epoch(cacheTools)

	lc.invalidateKind(cacheTools)
	if got := lc.epoch(cacheTools); got == cur {
		t.Fatal("invalidateKind must bump the epoch")
	}
	lc.putIfFresh(cacheTools, "", []string{"stale"}, time.Minute, cur)
	if _, ok := lc.get(cacheTools, ""); ok {
		t.Fatal("#4882 regression: stale pre-invalidation refill overwrote the invalidation — cache serves pre-notification data until TTL")
	}

	fresh := lc.epoch(cacheTools)
	lc.putIfFresh(cacheTools, "", []string{"fresh"}, time.Minute, fresh)
	v, ok := lc.get(cacheTools, "")
	s, sok := v.([]string)
	if !ok || !sok || s[0] != "fresh" {
		t.Fatalf("post-invalidation store must land: ok=%v v=%v", ok, v)
	}
}

func TestClearBumpsAllKindEpochs(t *testing.T) {
	lc := &listingCache{}
	kinds := []listingCacheKind{cacheTools, cachePrompts, cacheResources, cacheResourceRead, cacheResourceTemplates}
	epochs := map[listingCacheKind]uint64{}
	for _, k := range kinds {
		epochs[k] = lc.epoch(k)
		lc.putIfFresh(k, "key", "seed", time.Minute, epochs[k])
	}
	lc.clear()
	for _, k := range kinds {
		if lc.epoch(k) == epochs[k] {
			t.Fatalf("clear must bump epoch for kind %d", k)
		}
		if _, ok := lc.get(k, "key"); ok {
			t.Fatalf("clear must drop entries for kind %d", k)
		}
		lc.putIfFresh(k, "key", "stale", time.Minute, epochs[k])
		if _, ok := lc.get(k, "key"); ok {
			t.Fatalf("#4882: stale refill resurrected kind %d entry after clear", k)
		}
	}
}

func TestInvalidateKindIsolated(t *testing.T) {
	lc := &listingCache{}
	toolsEpoch := lc.epoch(cacheTools)
	promptsEpoch := lc.epoch(cachePrompts)

	lc.invalidateKind(cacheTools)

	lc.putIfFresh(cachePrompts, "", "p", time.Minute, promptsEpoch)
	if _, ok := lc.get(cachePrompts, ""); !ok {
		t.Fatal("unrelated kind's epoch must be untouched by another kind's invalidation")
	}
	if toolsEpoch == lc.epoch(cacheTools) {
		t.Fatal("tools epoch must have bumped")
	}
}

func TestNotificationInvalidationBumpsEpoch(t *testing.T) {
	c := &Client{}
	before := c.listingCache.epoch(cacheTools)
	if !c.cacheInvalidateForNotification("notifications/tools/list_changed", nil) {
		t.Fatal("tools/list_changed must match the notification handler")
	}
	if c.listingCache.epoch(cacheTools) == before {
		t.Fatal("notification invalidation must bump the tools epoch (#4882 acceptance criterion)")
	}

	pages := []CacheableResult{{TTLms: int64(time.Minute.Milliseconds()), CacheScope: "public"}}
	if ok := c.storeListingsCache(cacheTools, "", []string{"stale"}, pages, before); !ok {
		t.Fatal("result is cacheable per pages; the CAS drop must happen inside putIfFresh")
	}
	if _, hit := c.listingCache.get(cacheTools, ""); hit {
		t.Fatal("#4882 regression: stale refill landed after the notification — hot-refresh data overwritten until TTL")
	}
}
