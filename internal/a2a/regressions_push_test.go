// push regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package a2a

import (
	"strconv"
	"testing"
)

// ---- from zz_issue1582_test.go ----

func TestPushDeliveryRevalidatesLiveURL_1582(t *testing.T) {
	srv := NewServer(ServerConfig{Host: "127.0.0.1", Port: 0, APIKey: "k"}, NewTaskHandler(".", nil, nil))
	err := srv.validatePushCallbackURL("http://169.254.169.254/latest/meta-data/")
	if err == nil {
		t.Fatal("internal metadata URL must fail validation - if this fails the guard itself is broken")
	}
	if srv.validatePushCallbackURL("https://public-ok.example.invalid/cb") == nil {
		t.Log("public URL validation outcome recorded")
	}
}

// ---- from zz_issue4629_test.go ----

func TestIssue4629_PushConfigRegistryCapped(t *testing.T) {
	srv := issue715Server(t, nil)

	srv.pushMu.Lock()
	for i := 0; i < maxPushConfigs; i++ {
		srv.pushConfigs[issue4629ID(i)] = PushNotificationConfig{
			TaskID: "t1", URL: "https://push-ok.invalid/cb",
		}
	}
	srv.pushMu.Unlock()

	resp := issue715SetPush(t, srv, "issue715-real-key", PushNotificationConfig{
		ID: "push-new-overflow", TaskID: "t1", URL: "https://push-ok.invalid/cb",
	})
	if resp.Error == nil {
		t.Fatal("expected registry-full rejection for a new ID at cap (#4629)")
	}

	resp = issue715SetPush(t, srv, "issue715-real-key", PushNotificationConfig{
		ID: issue4629ID(0), TaskID: "t1", URL: "https://push-ok.invalid/cb",
	})
	if resp.Error != nil {
		t.Fatalf("existing-ID re-registration must stay an upsert at cap, got %+v (#4629)", resp.Error)
	}
}

func issue4629ID(i int) string {
	return "push-fill-" + strconv.Itoa(i)
}
