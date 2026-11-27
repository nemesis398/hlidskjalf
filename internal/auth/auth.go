// Package auth guards the hub's machine routes with scoped bearer tokens.
//
// The configuration holds only the SHA-256 of each token. A request presents
// the token in "Authorization: Bearer <token>"; its hash is compared in
// constant time against every configured hash, and the token passes when its
// scope is one the route allows. Bearer routes and the Remote-User routes of
// package web are disjoint: a request that carries Remote-User is refused here.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"

	"github.com/nemesis398/hlidskjalf/internal/config"
)

// Scopes are the scopes a token may carry. It mirrors the list that
// config.Load accepts.
var Scopes = []string{"read", "helper", "wake", "archive", "bridge", "survey", "mc-stats"}

// tokenBytes is the number of random bytes in a new token.
const tokenBytes = 32

type ctxKey int

const (
	clientKey ctxKey = iota
	scopeKey
)

// Client returns the client name of the token that let the request in, or ""
// if the request did not pass Bearer.
func Client(ctx context.Context) string {
	s, _ := ctx.Value(clientKey).(string)
	return s
}

// Scope returns the scope of the token that let the request in, or "".
func Scope(ctx context.Context) string {
	s, _ := ctx.Value(scopeKey).(string)
	return s
}

// Hash returns the SHA-256 of token as 64 lowercase hex characters, the form
// config.Token.SHA256 holds.
func Hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// entry is one configured token with its hash decoded.
type entry struct {
	client, scope string
	hash          []byte
	allowed       bool
}

// Bearer returns middleware that lets a request through only with a
// configured token whose scope is one of scopes. Missing, malformed or
// unknown tokens get 401, a known token of another scope gets 403, and any
// request carrying a Remote-User header gets 400 before its token is looked
// at. Bearer panics when scopes is empty, names an unknown scope, or a token's
// hash is not valid hex: those are wiring errors that must not start a server.
func Bearer(tokens []config.Token, scopes ...string) func(http.Handler) http.Handler {
	if len(scopes) == 0 {
		panic("auth.Bearer: no scopes given")
	}
	want := map[string]bool{}
	for _, s := range scopes {
		if !knownScope(s) {
			panic(fmt.Sprintf("auth.Bearer: unknown scope %q", s))
		}
		want[s] = true
	}
	entries := make([]entry, len(tokens))
	for i, t := range tokens {
		h, err := hex.DecodeString(t.SHA256)
		if err != nil || len(h) != sha256.Size {
			panic(fmt.Sprintf("auth.Bearer: tokens[%d].sha256 is not a SHA-256 in hex", i))
		}
		entries[i] = entry{client: t.Client, scope: t.Scope, hash: h, allowed: want[t.Scope]}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := r.Header["Remote-User"]; ok {
				refuse(w, http.StatusBadRequest, `Bearer realm="hlidskjalf", error="invalid_request"`)
				return
			}
			token, present, ok := parse(r.Header["Authorization"])
			if !present {
				refuse(w, http.StatusUnauthorized, `Bearer realm="hlidskjalf"`)
				return
			}
			if !ok {
				refuse(w, http.StatusUnauthorized, `Bearer realm="hlidskjalf", error="invalid_token"`)
				return
			}
			i := match(entries, token)
			if i < 0 {
				refuse(w, http.StatusUnauthorized, `Bearer realm="hlidskjalf", error="invalid_token"`)
				return
			}
			e := entries[i]
			if !e.allowed {
				refuse(w, http.StatusForbidden, `Bearer realm="hlidskjalf", error="insufficient_scope"`)
				return
			}
			ctx := context.WithValue(r.Context(), clientKey, e.client)
			ctx = context.WithValue(ctx, scopeKey, e.scope)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// match returns the index of the first entry whose hash equals the token's,
// or -1. It compares against every entry, so the time it takes does not tell
// which entry matched or whether one did.
func match(entries []entry, token string) int {
	sum := sha256.Sum256([]byte(token))
	found, idx := 0, -1
	for i, e := range entries {
		eq := subtle.ConstantTimeCompare(sum[:], e.hash)
		take := eq &^ found
		idx = subtle.ConstantTimeSelect(take, i, idx)
		found |= eq
	}
	return idx
}

// parse reads the token from the Authorization header values. present is
// false when there is no header; ok is false when it is not exactly one
// "Bearer <b64token>" (RFC 6750 section 2.1, scheme case-insensitive).
func parse(values []string) (token string, present, ok bool) {
	if len(values) == 0 {
		return "", false, false
	}
	if len(values) != 1 {
		return "", true, false
	}
	scheme, rest, cut := strings.Cut(values[0], " ")
	if !cut || !strings.EqualFold(scheme, "Bearer") {
		return "", true, false
	}
	token = strings.TrimLeft(rest, " ")
	if !isB64Token(token) {
		return "", true, false
	}
	return token, true, true
}

// isB64Token reports whether s is a b64token of RFC 6750:
// 1*( ALPHA / DIGIT / "-" / "." / "_" / "~" / "+" / "/" ) *"=".
func isB64Token(s string) bool {
	body := strings.TrimRight(s, "=")
	if body == "" {
		return false
	}
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-', c == '.', c == '_', c == '~', c == '+', c == '/':
		default:
			return false
		}
	}
	return true
}

func refuse(w http.ResponseWriter, status int, challenge string) {
	w.Header().Set("WWW-Authenticate", challenge)
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, http.StatusText(status), status)
}

func knownScope(s string) bool {
	for _, k := range Scopes {
		if s == k {
			return true
		}
	}
	return false
}

// validClient reports whether c is a client name: lowercase letters, digits
// and inner hyphens, like "claude-code". The narrow alphabet keeps Line's
// output valid YAML without escaping.
func validClient(c string) bool {
	if c == "" || c[0] == '-' || c[len(c)-1] == '-' {
		return false
	}
	for i := 0; i < len(c); i++ {
		ch := c[i]
		if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
			return false
		}
	}
	return true
}

// NewToken makes a token for client with scope: 32 bytes from crypto/rand in
// unpadded base64url, and the config.Token that holds its hash.
func NewToken(client, scope string) (secret string, tok config.Token, err error) {
	if !validClient(client) {
		return "", config.Token{}, fmt.Errorf("auth: client %q must be lowercase letters, digits and hyphens", client)
	}
	if !knownScope(scope) {
		return "", config.Token{}, fmt.Errorf("auth: scope %q is not one of %s", scope, strings.Join(Scopes, ", "))
	}
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", config.Token{}, fmt.Errorf("auth: reading random bytes: %w", err)
	}
	secret = base64.RawURLEncoding.EncodeToString(b)
	return secret, config.Token{Client: client, Scope: scope, SHA256: Hash(secret)}, nil
}

// Line renders tok as one YAML list item for the tokens: section of the
// configuration.
func Line(tok config.Token) string {
	return fmt.Sprintf(`- {client: "%s", scope: "%s", sha256: "%s"}`, tok.Client, tok.Scope, tok.SHA256)
}
