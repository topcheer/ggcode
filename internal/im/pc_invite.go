package im

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"
)

const PCInviteURIPrefix = "privateclaw://connect?payload="

func PCEncodeInviteToURI(invite PCInvite) (string, error) {
	data, err := json.Marshal(invite)
	if err != nil {
		return "", err
	}
	encoded := pcB64.EncodeToString(data)
	return PCInviteURIPrefix + encoded, nil
}

func pcBuildMessageID(prefix string) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s-%x", prefix, b)
}

func pcNowISO() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
}

func pcGenerateRequestID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return fmt.Sprintf("req-%x", b)
}
