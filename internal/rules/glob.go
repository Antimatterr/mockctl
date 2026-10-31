package rules

import (
	"regexp"
	"strings"
)

// Glob is a compiled wildcard pattern.
//
// In path mode "*" matches any run of characters except "/", "**" matches
// anything including "/", and "?" matches a single non-"/" character.
// In loose mode (used for header and query values) "*" also crosses "/".
type Glob struct {
	src string
	re  *regexp.Regexp
}

type globMode int

const (
	globPath globMode = iota
	globLoose
)

func compileGlob(pattern string, mode globMode, caseInsensitive bool) (*Glob, error) {
	var b strings.Builder
	if caseInsensitive {
		b.WriteString("(?i)")
	}
	b.WriteString("^")
	runes := []rune(pattern)
	for i := 0; i < len(runes); i++ {
		switch r := runes[i]; {
		case r == '*' && i+1 < len(runes) && runes[i+1] == '*':
			b.WriteString(".*")
			i++
		case r == '*':
			if mode == globLoose {
				b.WriteString(".*")
			} else {
				b.WriteString("[^/]*")
			}
		case r == '?':
			if mode == globLoose {
				b.WriteString(".")
			} else {
				b.WriteString("[^/]")
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, err
	}
	return &Glob{src: pattern, re: re}, nil
}

func (g *Glob) Match(s string) bool { return g.re.MatchString(s) }

func (g *Glob) String() string { return g.src }
