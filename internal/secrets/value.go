package secrets

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// Of is what is secret of a variable a .env file declares. A name that says so (LooksSecret) makes
// the whole value secret, whatever it reads like. Under any other name the value speaks for itself
// (InValue): an ordinary word, a path, a host, a port or a name is none. A place (placeNames) never
// is one.
func Of(name, value string) []string {
	switch {
	case namesPlace(name):
		return nil
	case LooksSecret(name):
		return []string{value}
	}
	return InValue(value)
}

// InValue is what of value looks like a secret, for a variable whose name does not say that it holds
// one:
//
//   - a private key, whole;
//   - the login of a URL (scheme://user:password@host): as it stands there, and the password by
//     itself, unless another part of the same URL is the same word (postgres://postgres:postgres@db);
//   - what a credential's name is set to inside it (?token=…, ;Password=…, "apiKey":"…"), and what
//     follows Bearer or Basic;
//   - a token of a known form (tokenForms);
//   - a string that looks random (looksRandom), whole, or by itself where it is one part of a path or a
//     URL.
//
// Of a string that may be random or not, this says that it is.
func InValue(value string) []string {
	if privateKey().MatchString(value) {
		return []string{value}
	}
	var out []string
	add := func(vs ...string) {
		for _, v := range vs {
			if len(v) >= MinLength && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}
	add(logins(value)...)
	for _, m := range assigned().FindAllStringSubmatch(value, -1) {
		if v := strings.Trim(m[2], `"'`); LooksSecret(m[1]) && v != "" {
			add(m[0], v, unescaped(v))
		}
	}
	for _, m := range authorization().FindAllStringSubmatch(value, -1) {
		if strings.ContainsAny(m[1], "0123456789=") || looksRandom(m[1]) { // not "basic authentication"
			add(m[1])
		}
	}
	add(tokenForms().FindAllString(value, -1)...)
	for _, field := range strings.FieldsFunc(value, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(`,;"'`, r) }) {
		if !strings.Contains(field, "://") && !pathStart().MatchString(field) && looksRandom(field) {
			add(field)
		}
		for _, part := range strings.FieldsFunc(field, func(r rune) bool { return strings.ContainsRune(`/\?&=#@:`, r) }) {
			if looksRandom(part) {
				add(part)
			}
		}
	}
	return out
}

var (
	privateKey = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY`) })
	// assigned finds a name and what it is set to inside a value: a query's, a connection string's, JSON's.
	assigned = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`([A-Za-z_][\w.\-]*)["']?\s*(?:=|:\s*["'])\s*("[^"]*"|'[^']*'|[^\s&;"']+)`)
	})
	authorization = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?i)\b(?:bearer|basic)\s+(\S+)`) })
	// pathStart is how a path begins, on any system.
	pathStart = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^(?:~?[/\\]|\.{1,2}[/\\]|[A-Za-z]:[/\\])`) })
	// tokenForms are the tokens their issuers gave a form to be known by.
	tokenForms = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(strings.Join([]string{
			`gh[a-z]_\w{16,}`, `github_pat_\w{16,}`, `gl[a-z]{2,6}-[\w\-.]{16,}`, // GitHub, GitLab
			`xox[a-z]-[\w\-]{8,}`, `xapp-[\w\-]{8,}`, // Slack
			`(?:sk|rk|pk)_(?:live|test)_\w{8,}`, `whsec_\w{8,}`, `sk-[\w\-]{20,}`, // Stripe, OpenAI, Anthropic
			`(?:AKIA|ASIA)[A-Z0-9]{12,}`, `AIza[\w\-]{20,}`, `ya29\.[\w\-.]{8,}`, `GOCSPX-[\w\-]{8,}`, // AWS, Google
			`eyJ[\w\-]{8,}\.[\w\-]+(?:\.[\w\-]*)*`, // a JSON web token
			`npm_\w{16,}`, `pypi-[\w\-]{16,}`, `hf_\w{16,}`, `dckr_[a-z]+_[\w\-]{8,}`, `do[a-z]_v1_\w{16,}`,
			`SG\.[\w\-]{8,}\.[\w\-]{8,}`, `shp[a-z]{2}_\w{16,}`, `hv[bs]\.[\w\-]{16,}`, `glsa_\w{16,}`, `AGE-SECRET-KEY-\w+`,
		}, "|"))
	})
)

// logins are the logins in value's URLs, and what of them is secret by itself.
func logins(value string) []string {
	var out []string
	for rest := value; ; {
		i := strings.Index(rest, "://")
		if i < 0 {
			return out
		}
		scheme := rest[:i]
		if j := strings.LastIndexFunc(scheme, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("+-.", r)
		}); j >= 0 {
			scheme = scheme[j+1:]
		}
		rest = rest[i+len("://"):]
		whole := rest
		if j := strings.IndexFunc(whole, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(`"'`, r) }); j >= 0 {
			whole = whole[:j]
		}
		login, host, ok := cutLogin(whole)
		if !ok {
			continue
		}
		user, password, _ := strings.Cut(login, ":")
		if looksRandom(user) {
			out = append(out, user)
		}
		if password == "" {
			continue
		}
		out = append(out, login, "//"+login+"@", scheme+"://"+login+"@")
		others := strings.FieldsFunc(user+"/"+scheme+"/"+host, func(r rune) bool { return strings.ContainsRune("/:?&=,.", r) })
		if !slices.Contains(others, password) {
			out = append(out, password, unescaped(password))
		}
	}
}

// cutLogin is a URL after its scheme as the login before the host and the rest. A password written with
// a / or a # of its own, which should be escaped there, is one all the same: what stands after a host's
// colon is a port, a number.
func cutLogin(s string) (login, rest string, ok bool) {
	authority := s
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		authority = s[:i]
	}
	if strings.HasPrefix(authority, "[") { // an IPv6 host
		return "", s, false
	}
	at := strings.LastIndex(authority, "@")
	if at < 0 {
		_, port, colon := strings.Cut(authority, ":")
		if !colon || strings.Trim(port, "0123456789") == "" && port != "" {
			return "", s, false
		}
		if at = strings.LastIndex(s, "@"); at < 0 {
			return "", s, false
		}
	}
	return s[:at], s[at+1:], true
}

// unescaped is v without URL escapes; v itself where it has none, or no valid ones.
func unescaped(v string) string {
	if u, err := url.PathUnescape(v); err == nil {
		return u
	}
	return v
}

var (
	hexRun = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^(?:[0-9a-f]+|[0-9A-F]+)$`) })
	uuid   = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	})
	// pieces are what a written name is made of: words, capitalised or not, abbreviations and numbers.
	pieces = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`[A-Z]?[a-z]+|[A-Z]+|[0-9]+`) })
)

// looksRandom reports whether s, one word of a value, reads as made by a machine to be guessed by no
// one. A name is made of pieces (words, numbers) of some length, whatever joins them; in a random
// string of letters and digits a piece ends after two characters or so. Its parts are judged one by
// one, as - _ . / and : part a name, and then all together, for a random string that has those
// characters in it.
func looksRandom(s string) bool {
	if uuid().MatchString(s) {
		return true
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(`-_./\:`, r) })
	if slices.ContainsFunc(parts, func(p string) bool { return randomWord(lettersAndDigits(p)) }) {
		return true
	}
	if strings.Contains(s, ":") { // addresses: an IPv6 host, a list of ports
		return false
	}
	all := lettersAndDigits(s)
	return len(all) >= 14 && pieceLength(all) < 2
}

func lettersAndDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return r
		}
		return -1
	}, s)
}

// randomWord is looksRandom of a run of letters and digits.
func randomWord(s string) bool {
	digits := strings.ContainsAny(s, "0123456789")
	letters := strings.Trim(s, "0123456789") != ""
	switch n := len(s); {
	case n < 8:
		return false
	case !letters:
		return n >= 24 // a number that long is no identifier and no time
	case hexRun().MatchString(s) && digits && n >= 16:
		return true
	case !digits && (s == strings.ToLower(s) || s == strings.ToUpper(s)):
		return n >= 16 && unspeakable(strings.ToLower(s))
	case n < 10:
		return pieceLength(s) < 1.5
	case n < 16:
		return pieceLength(s) < 2
	default:
		return pieceLength(s) < 3
	}
}

// pieceLength is the mean length of the pieces s, letters and digits alone, is made of.
func pieceLength(s string) float64 {
	return float64(len(s)) / float64(max(1, len(pieces().FindAllString(s, -1))))
}

// unspeakable reports whether small letters are no words of any language written in them: hardly a vowel,
// or a long run without one.
func unspeakable(s string) bool {
	vowels, run, longest := 0, 0, 0
	for _, r := range s {
		if strings.ContainsRune("aeiouy", r) {
			vowels, run = vowels+1, 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	return vowels*5 < len(s) || longest >= 6 || longest >= 5 && vowels*3 < len(s)
}
