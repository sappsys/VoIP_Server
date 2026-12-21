// Package dialrules compares outside telephone numbers: which ones an extension may
// call, and which callers are blocked.
package dialrules

import (
	"slices"
	"strings"

	"github.com/sappsys/VoIP_Server/internal/config"
)

// Policies of config.Extension.OutsideCalls.
const (
	All    = ""
	None   = "none"
	Only   = "only"
	Except = "except"
)

// Normalize writes a number the way it is dialled nationally: without spaces and
// punctuation, and with +CC and 00CC replaced by 0.
func Normalize(number, countryCode string) string {
	number = strings.TrimSpace(number)
	plus := strings.HasPrefix(number, "+")
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r == '*' || r == '#' {
			return r
		}
		return -1
	}, number)
	if plus {
		digits = "00" + digits
	}
	if countryCode != "" {
		if rest, ok := strings.CutPrefix(digits, "00"+countryCode); ok && rest != "" {
			return "0" + strings.TrimPrefix(rest, "0") // +44 (0)20…
		}
	}
	return digits
}

// ukCallPrefixes are dialled before a UK number to hide or show the caller's own.
var ukCallPrefixes = []string{"141", "1470"}

// Allowed reports whether e may call an outside number (without the trunk prefix).
func Allowed(e *config.Extension, number string, sec config.SecurityConfig) bool {
	if e == nil || e.OutsideCalls == All {
		return true
	}
	if slices.Contains(sec.EmergencyNumbers, strings.TrimSpace(number)) {
		return true
	}
	n := Normalize(number, sec.CountryCode)
	if sec.CountryCode == "44" {
		for _, p := range ukCallPrefixes {
			if rest, ok := strings.CutPrefix(n, p); ok && len(rest) > 5 {
				n = Normalize(rest, sec.CountryCode)
				break
			}
		}
	}
	listed := slices.ContainsFunc(e.OutsideNumbers, func(start string) bool {
		start = Normalize(start, sec.CountryCode)
		return start != "" && strings.HasPrefix(n, start)
	})
	switch e.OutsideCalls {
	case Only:
		return listed
	case Except:
		// A * or # could make the provider see another number than we do.
		return !listed && !strings.ContainsAny(n, "*#")
	}
	return false
}

// Matches reports whether a caller's number is the blocked one. A blocked number
// ending in * stands for every number that starts with it.
func Matches(blocked, caller, countryCode string) bool {
	start, prefix := strings.CutSuffix(strings.TrimSpace(blocked), "*")
	b, c := Normalize(start, countryCode), Normalize(caller, countryCode)
	if b == "" {
		return false
	}
	if prefix {
		return strings.HasPrefix(c, b)
	}
	return b == c
}

// Withheld reports whether a caller's number (the user part of From) says that the
// number is hidden.
func Withheld(number string) bool {
	switch strings.ToLower(strings.TrimSpace(number)) {
	case "", "anonymous", "withheld", "unavailable", "unknown", "private", "restricted":
		return true
	}
	return false
}
