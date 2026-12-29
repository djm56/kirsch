package hook

import "strings"

// secretSuffixes are the name endings ScrubEnv removes (D11, rule 3). The first
// three are RunCommand's rule; the rest are added so common provider key names
// are covered without listing them.
var secretSuffixes = []string{
	"_TOKEN", "_KEY", "_SECRET", "_APIKEY", "_PASSWORD", "_CREDENTIALS",
}

// ScrubEnv returns a copy of environ (entries of the form NAME=value) without
// the variables a hook must not inherit (D11). A name is removed when, compared
// case-insensitively, it:
//
//   - equals one of keyVars, the API key variables of the configured and
//     built-in model endpoints, which the caller passes in so this package
//     holds no service name;
//   - ends in _TOKEN, _KEY, _SECRET, _APIKEY, _PASSWORD or _CREDENTIALS;
//   - contains _API_KEY;
//   - starts with AWS_; or
//   - starts with KIRSCH_ (the runner then adds its own two).
//
// An entry with no "=" is dropped. The scrub is a name filter: an environment
// secret whose name fits none of these rules, such as a database URL with a
// password in it, is kept and reaches the hook. environ is not modified.
func ScrubEnv(environ []string, keyVars []string) []string {
	out := make([]string, 0, len(environ))
	for _, entry := range environ {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		if secretName(name, keyVars) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// secretName reports whether the variable name is one ScrubEnv removes.
func secretName(name string, keyVars []string) bool {
	upper := strings.ToUpper(name)
	for _, k := range keyVars {
		if k != "" && strings.EqualFold(name, k) {
			return true
		}
	}
	for _, suffix := range secretSuffixes {
		if strings.HasSuffix(upper, suffix) {
			return true
		}
	}
	return strings.Contains(upper, "_API_KEY") ||
		strings.HasPrefix(upper, "AWS_") ||
		strings.HasPrefix(upper, "KIRSCH_")
}
