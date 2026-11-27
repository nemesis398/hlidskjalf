package main

import (
	"fmt"
	"strings"

	"github.com/nemesis398/hlidskjalf/internal/auth"
	"github.com/nemesis398/hlidskjalf/internal/config"
)

const tokenUsage = "usage: hlidskjalf token new CLIENT SCOPE\nscopes: "

// runToken implements "token new CLIENT SCOPE". It prints the new token, and
// nothing else, on stdout, and the configuration line with the token's hash,
// and nothing else, on stderr, so the two can be redirected apart.
func runToken(args []string) int {
	if len(args) != 3 || args[0] != "new" {
		fmt.Fprintln(stderr, tokenUsage+strings.Join(config.Scopes(), ", "))
		return 64
	}
	secret, tok, err := auth.NewToken(args[1], args[2])
	if err != nil {
		fmt.Fprintln(stderr, "hlidskjalf token:", err)
		return 64
	}
	fmt.Fprintln(stdout, secret)
	fmt.Fprintln(stderr, auth.Line(tok))
	return 0
}
