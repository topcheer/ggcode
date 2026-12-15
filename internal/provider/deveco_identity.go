package provider

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/debug"
)

// This file is what the DevEco Code CLI puts on its own requests to the channel,
// so that the channel sees the client the account was opened for. Each piece was
// read off the CLI (0.2.6) and checked against what it logs.

// devEcoClientID is what the CLI's own terminal client calls itself. The CLI
// takes it from DEVECO_CLIENT and defaults to this.
const devEcoClientID = "cli"

// devEcoBase62 is the alphabet of the random part of the CLI's ids.
const devEcoBase62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

const (
	// devEcoIDRandom is how many base62 characters follow an id's time stamp.
	devEcoIDRandom = 14
	// devEcoIDEven is the first byte value that does not split evenly over the
	// alphabet: below it every character is equally likely.
	devEcoIDEven = 62 * 4
	// devEcoIDBits is the width of an id's time stamp: 36 bits of milliseconds
	// and 12 that keep the id's kind.
	devEcoIDBits = 48
)

var devEcoScpRemote = regexp.MustCompile(`^([^@/:]+@)?([^/:]+):(.+)$`)

// devEcoWorkingDir is the directory a request is made for, and devEcoGitOrigin
// is the origin remote of the repository around a directory; tests pin both.
var (
	devEcoWorkingDir = os.Getwd
	devEcoGitOrigin  = devEcoOriginURL
)

// devEcoUserAgent is what the CLI calls itself on every request to DevEco.
func devEcoUserAgent() string {
	return auth.DevEcoUserAgent()
}

// newDevEcoChatID is the conversation id the channel insists on, in the CLI's
// shape: a UUID with its dashes taken out. Without a Chat-Id header the channel
// answers 400 before the model is reached.
func newDevEcoChatID() string {
	var b [16]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		debug.Log("provider", "deveco: chat id randomness unavailable: %v", err)
		return fmt.Sprintf("%032x", time.Now().UnixNano())
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return hex.EncodeToString(b[:])
}

// devEcoRequestID is the id of one request, as the CLI's message id: the time
// it was made, counting up.
func devEcoRequestID(now time.Time, rnd io.Reader) (string, error) {
	return devEcoID("msg_", now, rnd, false)
}

// devEcoSessionID is the id of a session, as the CLI's: the time it began,
// counting down, so that newer sessions sort first.
func devEcoSessionID(now time.Time, rnd io.Reader) (string, error) {
	return devEcoID("ses_", now, rnd, true)
}

// devEcoID is a CLI id: the prefix, twelve hex digits of time, fourteen
// characters of randomness. A descending id is the complement of an ascending
// one, which is how the CLI leaves its mark in the lowest bits.
func devEcoID(prefix string, now time.Time, rnd io.Reader, descending bool) (string, error) {
	if rnd == nil {
		rnd = cryptorand.Reader
	}
	tail := make([]byte, devEcoIDRandom)
	var one [1]byte
	for i := range tail {
		for {
			if _, err := io.ReadFull(rnd, one[:]); err != nil {
				return "", fmt.Errorf("deveco: id randomness: %w", err)
			}
			if int(one[0]) < devEcoIDEven {
				break
			}
		}
		tail[i] = devEcoBase62[int(one[0])%len(devEcoBase62)]
	}
	stamp := uint64(now.UnixMilli())%(1<<36)<<12 | 1
	if descending {
		stamp ^= 1<<devEcoIDBits - 1
	}
	return prefix + fmt.Sprintf("%012x", stamp) + string(tail), nil
}

// devEcoProjectID is the id the CLI gives a directory: its git remote when it
// has one, and the directory itself when it has none.
func devEcoProjectID(dir string, origin func(string) (string, bool)) string {
	if remote, ok := origin(dir); ok {
		if key := devEcoRemoteKey(remote); key != "" {
			return devEcoHash("git-remote:" + key)
		}
	}
	return devEcoHash("dir:" + dir)
}

// devEcoRemoteKey is how the CLI writes a remote down: the host in lower case
// and the path without its .git. A remote it cannot read that way is no key.
func devEcoRemoteKey(remote string) string {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return ""
	}
	if u, err := url.Parse(remote); err == nil {
		if strings.EqualFold(u.Scheme, "file") {
			return ""
		}
		if u.Host != "" {
			return strings.ToLower(u.Hostname()) + "/" + devEcoRemotePath(u.Path)
		}
	}
	if m := devEcoScpRemote.FindStringSubmatch(remote); len(m) == 4 {
		return strings.ToLower(m[2]) + "/" + devEcoRemotePath(m[3])
	}
	return ""
}

func devEcoRemotePath(path string) string {
	path = strings.TrimLeft(path, "/")
	if strings.HasSuffix(path, ".git/") {
		path = strings.TrimSuffix(path, ".git/")
	} else {
		path = strings.TrimSuffix(path, ".git")
	}
	return strings.TrimRight(path, "/")
}

func devEcoHash(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// devEcoOriginURL is the origin remote of the repository around dir, as git
// reports it from inside that directory.
func devEcoOriginURL(dir string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", false
	}
	remote := strings.TrimSpace(string(out))
	return remote, remote != ""
}

// devEcoIdentityHeaders is the identity DevEco's channel gets unless the user
// chose one: the CLI's. The stock headers of the OpenAI protocol name a Claude
// CLI, which is not who the account was opened for. A user agent or client the
// user picked stays as it is.
func devEcoIdentityHeaders(h http.Header) http.Header {
	out := h.Clone()
	if out == nil {
		out = make(http.Header)
	}
	stock := DefaultHeadersForProtocol("openai")
	if ua := out.Get("User-Agent"); ua == "" || ua == stock.Get("User-Agent") {
		out.Set("User-Agent", devEcoUserAgent())
		for _, header := range []string{"X-App", "Anthropic-Version"} {
			if out.Get(header) == stock.Get(header) {
				out.Del(header)
			}
		}
	}
	if out.Get("X-DevEco-Client") == "" {
		out.Set("X-DevEco-Client", devEcoClientID)
	}
	return out
}

// devEcoImprovementFlag is the CLI's header for whether the account let the
// channel use its data for tool improvement.
func devEcoImprovementFlag(tokens *auth.DevEcoTokenSource) string {
	return strconv.FormatBool(tokens != nil && tokens.ImprovementConsent())
}
