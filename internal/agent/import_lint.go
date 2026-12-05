package agent

import (
	"regexp"
	"sync"
	"time"
)

const maxImportWarnings = 4

type goImportInfo struct {
	name string
	path string
}

var commonGoStdlib = map[string]string{
	"fmt":       "fmt",
	"os":        "os",
	"strings":   "strings",
	"strconv":   "strconv",
	"time":      "time",
	"errors":    "errors",
	"context":   "context",
	"sync":      "sync",
	"io":        "io",
	"bytes":     "bytes",
	"bufio":     "bufio",
	"regexp":    "regexp",
	"sort":      "sort",
	"math":      "math",
	"path":      "path",
	"filepath":  "path/filepath",
	"reflect":   "reflect",
	"unicode":   "unicode",
	"hash":      "hash",
	"image":     "image",
	"crypto":    "crypto",
	"json":      "encoding/json",
	"xml":       "encoding/xml",
	"base64":    "encoding/base64",
	"hex":       "encoding/hex",
	"binary":    "encoding/binary",
	"http":      "net/http",
	"url":       "net/url",
	"smtp":      "net/smtp",
	"mail":      "net/mail",
	"flag":      "flag",
	"log":       "log",
	"logf":      "log",
	"slog":      "log/slog",
	"syscall":   "syscall",
	"signal":    "os/signal",
	"exec":      "os/exec",
	"user":      "os/user",
	"env":       "os",
	"text":      "text/template",
	"template":  "html/template",
	"html":      "html",
	"tar":       "archive/tar",
	"zip":       "archive/zip",
	"sql":       "database/sql",
	"driver":    "database/sql/driver",
	"redis":     "",
	"testing":   "testing",
	"tabwriter": "text/tabwriter",
	"scanner":   "text/scanner",
	"rand":      "math/rand",
	"big":       "math/big",
	"cmplx":     "math/cmplx",
	"bits":      "math/bits",
	"sha256":    "crypto/sha256",
	"sha1":      "crypto/sha1",
	"md5":       "crypto/md5",
	"hmac":      "crypto/hmac",
	"aes":       "crypto/aes",
	"cipher":    "crypto/cipher",
	"des":       "crypto/des",
	"tls":       "crypto/tls",
	"x509":      "crypto/x509",
	"ssh":       "golang.org/x/crypto/ssh",
	"pbkdf2":    "golang.org/x/crypto/pbkdf2",
	"bcrypt":    "golang.org/x/crypto/bcrypt",
	"yaml":      "gopkg.in/yaml.v3",
	"uuid":      "github.com/google/uuid",
}

const goModCacheTTL = 30 * time.Second

type goModCacheEntry struct {
	importMap map[string]string
	modTime   time.Time
	loadedAt  time.Time
}

var (
	goModCacheMu    sync.RWMutex
	goModCacheStore = make(map[string]goModCacheEntry)
)

var goModRequirePattern = regexp.MustCompile(`^\s*([a-zA-Z0-9._\-/]+)\s+v[0-9]`)
