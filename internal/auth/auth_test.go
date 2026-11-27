package auth_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/nemesis398/hlidskjalf/internal/auth"
	"github.com/nemesis398/hlidskjalf/internal/config"
)

// Invented secrets; only their hashes go into the configuration.
const (
	alphaSecret = "alpha-read-secret"
	betaSecret  = "beta-read-secret"
	gammaSecret = "gamma-helper-secret"
	deltaSecret = "delta-wake-secret"
)

func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func testTokens() []config.Token {
	return []config.Token{
		{Client: "alpha", Scope: "read", SHA256: hashOf(alphaSecret)},
		{Client: "beta", Scope: "read", SHA256: hashOf(betaSecret)},
		{Client: "gamma", Scope: "helper", SHA256: hashOf(gammaSecret)},
		{Client: "delta", Scope: "wake", SHA256: hashOf(deltaSecret)},
	}
}

// seen records what the protected handler saw, if it was reached at all.
type seen struct {
	called        bool
	client, scope string
}

func route(t *testing.T, scopes ...string) (http.Handler, *seen) {
	t.Helper()
	s := &seen{}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.called = true
		s.client = auth.Client(r.Context())
		s.scope = auth.Scope(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	return auth.Bearer(testTokens(), scopes...)(next), s
}

func do(h http.Handler, header http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/ingest", nil)
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func bearer(secret string) http.Header {
	return http.Header{"Authorization": {"Bearer " + secret}}
}

func wantRefused(t *testing.T, rec *httptest.ResponseRecorder, s *seen, status int) {
	t.Helper()
	if rec.Code != status {
		t.Errorf("status = %d, want %d", rec.Code, status)
	}
	if s.called {
		t.Errorf("protected handler was reached")
	}
	if status == http.StatusUnauthorized {
		if got := rec.Header().Get("WWW-Authenticate"); !strings.HasPrefix(got, "Bearer") {
			t.Errorf("WWW-Authenticate = %q, want a Bearer challenge", got)
		}
	}
}

func TestMissingTokenIs401(t *testing.T) {
	h, s := route(t, "read")
	wantRefused(t, do(h, nil), s, http.StatusUnauthorized)
}

func TestUnknownTokenIs401(t *testing.T) {
	h, s := route(t, "read")
	wantRefused(t, do(h, bearer("not-a-configured-secret")), s, http.StatusUnauthorized)
}

func TestHashItselfIsNotAToken(t *testing.T) {
	h, s := route(t, "read")
	wantRefused(t, do(h, bearer(hashOf(alphaSecret))), s, http.StatusUnauthorized)
}

func TestMalformedAuthorizationIs401(t *testing.T) {
	for name, header := range map[string]http.Header{
		"basic scheme":    {"Authorization": {"Basic " + alphaSecret}},
		"other scheme":    {"Authorization": {"Token " + alphaSecret}},
		"no space":        {"Authorization": {"Bearer" + alphaSecret}},
		"scheme only":     {"Authorization": {"Bearer"}},
		"empty token":     {"Authorization": {"Bearer "}},
		"empty header":    {"Authorization": {""}},
		"token with tail": {"Authorization": {"Bearer " + alphaSecret + " extra"}},
		"two headers":     {"Authorization": {"Bearer " + alphaSecret, "Bearer " + alphaSecret}},
	} {
		t.Run(name, func(t *testing.T) {
			h, s := route(t, "read")
			wantRefused(t, do(h, header), s, http.StatusUnauthorized)
		})
	}
}

// RFC 6750 section 2.1 and RFC 9110 section 11.1: the scheme is
// case-insensitive, so a lowercase "bearer" is accepted.
func TestLowercaseSchemeAccepted(t *testing.T) {
	for _, scheme := range []string{"bearer", "BEARER", "BeArEr"} {
		h, s := route(t, "read")
		rec := do(h, http.Header{"Authorization": {scheme + " " + alphaSecret}})
		if rec.Code != http.StatusOK || !s.called || s.client != "alpha" {
			t.Errorf("%s: status %d, called %v, client %q; want 200 for alpha", scheme, rec.Code, s.called, s.client)
		}
	}
}

func TestWrongScopeIs403(t *testing.T) {
	h, s := route(t, "helper")
	wantRefused(t, do(h, bearer(alphaSecret)), s, http.StatusForbidden)
}

func TestRemoteUserDoesNotPassBearer(t *testing.T) {
	for _, user := range []string{"alice", ""} {
		h, s := route(t, "read")
		header := bearer(alphaSecret)
		header["Remote-User"] = []string{user}
		rec := do(h, header)
		if rec.Code != http.StatusBadRequest || s.called {
			t.Errorf("Remote-User %q with a valid token: status %d, called %v; want 400, not reached", user, rec.Code, s.called)
		}
	}
	// Remote-User alone is not a credential here either.
	h, s := route(t, "read")
	wantRefused(t, do(h, http.Header{"Remote-User": {"alice"}}), s, http.StatusBadRequest)
}

func TestClientAndScopeInContext(t *testing.T) {
	h, s := route(t, "helper")
	rec := do(h, bearer(gammaSecret))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if s.client != "gamma" || s.scope != "helper" {
		t.Errorf("context holds %q/%q, want gamma/helper", s.client, s.scope)
	}
}

func TestEmptyContextHasNoClient(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if auth.Client(req.Context()) != "" || auth.Scope(req.Context()) != "" {
		t.Errorf("a context the middleware never saw carries a client or scope")
	}
}

func TestTwoTokensShareAScope(t *testing.T) {
	for secret, client := range map[string]string{alphaSecret: "alpha", betaSecret: "beta"} {
		h, s := route(t, "read")
		rec := do(h, bearer(secret))
		if rec.Code != http.StatusOK || s.client != client || s.scope != "read" {
			t.Errorf("%s: status %d, context %q/%q; want 200 and %s/read", client, rec.Code, s.client, s.scope, client)
		}
	}
}

func TestRouteWithSeveralScopes(t *testing.T) {
	for secret, want := range map[string]int{gammaSecret: 200, deltaSecret: 200, alphaSecret: 403} {
		h, _ := route(t, "helper", "wake")
		if rec := do(h, bearer(secret)); rec.Code != want {
			t.Errorf("%s: status %d, want %d", secret, rec.Code, want)
		}
	}
}

func TestTokenNewHashMatches(t *testing.T) {
	secret, tok, err := auth.NewToken("claude-code", "read")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(secret)
	if err != nil {
		t.Fatalf("token %q is not unpadded base64url: %v", secret, err)
	}
	if len(raw) != 32 {
		t.Errorf("token carries %d random bytes, want 32", len(raw))
	}
	if tok.Client != "claude-code" || tok.Scope != "read" || tok.SHA256 != hashOf(secret) {
		t.Errorf("config.Token = %+v, want claude-code/read and the SHA-256 of the token", tok)
	}

	// The printed line pastes under tokens: and reads back as the same token.
	var back []config.Token
	if err := yaml.Unmarshal([]byte(auth.Line(tok)), &back); err != nil {
		t.Fatalf("line %q is not YAML: %v", auth.Line(tok), err)
	}
	if len(back) != 1 || back[0] != tok {
		t.Errorf("line reads back as %+v, want [%+v]", back, tok)
	}
	if strings.Contains(auth.Line(tok), secret) || strings.Contains(auth.Line(tok), "\n") {
		t.Errorf("line %q holds the secret or more than one line", auth.Line(tok))
	}

	// The token opens a route of its scope.
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	if rec := do(auth.Bearer([]config.Token{tok}, "read")(next), bearer(secret)); rec.Code != http.StatusOK {
		t.Errorf("a fresh token on its own route: status %d, want 200", rec.Code)
	}

	other, _, err := auth.NewToken("claude-code", "read")
	if err != nil || other == secret {
		t.Errorf("two new tokens are equal or failed: %v", err)
	}
}

func TestTokenNewRejectsBadInput(t *testing.T) {
	for _, in := range [][2]string{{"claude-code", "admin"}, {"", "read"}, {"a b", "read"}, {"x\"y", "read"}, {"Alpha", "read"}} {
		if _, _, err := auth.NewToken(in[0], in[1]); err == nil {
			t.Errorf("NewToken(%q, %q) succeeded, want an error", in[0], in[1])
		}
	}
}
