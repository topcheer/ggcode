package secretfield

import "strings"

// credentialWords are matched against whole words of a field name. The name is
// split on separators (., _, -, ...), camelCase boundaries (SecretKey, APIKey)
// and letter/digit boundaries, so "tokenize", "author" or "keyboard" are not
// mistaken for credentials while "GITHUB_TOKEN", "appToken" or "DSN" are.
var credentialWords = map[string]bool{
	"secret": true, "secrets": true,
	"password": true, "passwd": true, "pwd": true, "pass": true,
	"passphrase": true, "passcode": true,
	"credential": true, "credentials": true,
	"token": true, "tokens": true,
	"key": true, "keys": true,
	"auth": true, "authorization": true,
	"bearer": true, "jwt": true,
	"cookie": true, "cookies": true,
	"dsn": true, "ak": true, "sk": true,
}

// gluedSuffixWords are also recognised when glued to the end of a name with no
// separator ("appsecret", "slacktoken", "apikey"). Short or ambiguous words
// (ak, sk, pwd, pass, auth, dsn, jwt) are deliberately excluded so that
// "task", "bypass" and "oauth" do not match.
var gluedSuffixWords = []string{
	"secrets", "secret", "password", "passwd", "passphrase", "passcode",
	"credentials", "credential", "tokens", "token", "keys", "key",
	"bearer", "cookies", "cookie",
}

// quantityWords before "token(s)"/"key(s)" turn the field into a limit or a
// count (max_tokens, context_tokens) rather than a credential.
var quantityWords = map[string]bool{
	"max": true, "min": true, "num": true, "count": true, "limit": true,
	"budget": true, "total": true, "input": true, "output": true,
	"prompt": true, "completion": true, "cache": true, "context": true,
	"window": true, "size": true, "len": true, "length": true, "per": true,
	"rate": true, "usage": true, "reserve": true, "threshold": true,
}

// settingWords after a credential word describe a non-secret attribute of it
// (auth_type, token_url, key_path, token_count) rather than the credential.
var settingWords = map[string]bool{
	"type": true, "mode": true, "url": true, "uri": true, "enabled": true,
	"provider": true, "method": true, "mechanism": true, "strategy": true,
	"name": true, "version": true, "style": true, "scheme": true,
	"timeout": true, "endpoint": true, "algorithm": true, "algo": true,
	"format": true, "encoding": true, "ttl": true, "expiry": true,
	"lifetime": true, "path": true, "dir": true, "directory": true,
	"file": true, "count": true, "limit": true, "budget": true,
	"usage": true, "total": true, "size": true, "len": true, "length": true,
	"max": true, "min": true,
}

// LooksLikeSecretField reports whether a config/extra field name denotes a
// credential (token, key, password, dsn, ...) that must not be echoed.
// Matching is case-insensitive.
func LooksLikeSecretField(key string) bool {
	if key == "" {
		return false
	}
	words := splitWords(key)
	for i, w := range words {
		if credentialWords[w] {
			if i > 0 && quantityWords[words[i-1]] {
				continue
			}
			if i+1 < len(words) && settingWords[words[i+1]] {
				continue
			}
			return true
		}
		// glued form inside this word ("appsecret", "slacktoken"); a
		// qualifier-split word such as "max_tokens" never reaches here
		// because "tokens" itself is a credential word handled above.
		for _, kw := range gluedSuffixWords {
			if len(w) > len(kw) && strings.HasSuffix(w, kw) {
				return true
			}
		}
	}
	return false
}

// splitWords lowercases a field name and splits it into words on
// non-alphanumerics, camelCase boundaries (SecretKey, APIKey) and
// letter/digit boundaries (token2).
func splitWords(key string) []string {
	var words []string
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			words = append(words, strings.ToLower(b.String()))
			b.Reset()
		}
	}
	runes := []rune(key)
	for i, r := range runes {
		if !isAlnum(r) {
			flush()
			continue
		}
		if i > 0 && isAlnum(runes[i-1]) {
			prev := runes[i-1]
			switch {
			case isLower(prev) && isUpper(r): // camelCase
				flush()
			case isUpper(prev) && isUpper(r) && i+1 < len(runes) && isLower(runes[i+1]): // APIKey
				flush()
			case isDigit(prev) != isDigit(r): // token2 / 2fa
				flush()
			}
		}
		b.WriteRune(r)
	}
	flush()
	return words
}

func isAlnum(r rune) bool {
	return isLower(r) || isUpper(r) || isDigit(r)
}

func isLower(r rune) bool { return r >= 'a' && r <= 'z' }

func isUpper(r rune) bool { return r >= 'A' && r <= 'Z' }

func isDigit(r rune) bool { return r >= '0' && r <= '9' }
