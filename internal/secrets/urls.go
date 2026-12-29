package secrets

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// A URL that a person, a build file or a variable gives may hold a login: a user and a password before
// the host, a token in the user's place (http, https), or one in the query. jk sends none of them (a
// login is stored: jk repo login), so none is written anywhere either. The functions here are the one
// place that takes them out; the Java pack's is SafeUri (packs/java/jvm/shared/host).

// WithoutLogins is text with the login of every URL in it taken out, and Mask in place of what a query
// gives a credential's name (?token=…). It is for what is shown or kept: a message, a record.
func WithoutLogins(text string) string {
	return eachURL(text, func(scheme, rest string) string {
		rest = withoutUser(scheme, rest)
		path, query, ok := strings.Cut(rest, "?")
		if !ok {
			return rest
		}
		query, fragment, anchored := strings.Cut(query, "#")
		parts := strings.Split(query, "&")
		for i, p := range parts {
			if name, v, ok := strings.Cut(p, "="); ok && v != "" && credentialParam(name) {
				parts[i] = name + "=" + Mask
			}
		}
		rest = path + "?" + strings.Join(parts, "&")
		if anchored {
			rest += "#" + fragment
		}
		return rest
	})
}

// URLForMessage is WithoutLogins of what was given for a URL, which may lack its scheme (bob:pw@host).
func URLForMessage(given string) string {
	if strings.Contains(given, "://") {
		return WithoutLogins(given)
	}
	return strings.TrimPrefix(WithoutLogins("https://"+given), "https://")
}

// WithoutUser is a URL that goes on being used, without the login before its host.
func WithoutUser(url string) string { return eachURL(url, withoutUser) }

// WithoutLoginsIn is v with WithoutLogins of each of its strings.
func WithoutLoginsIn[T any](v T) (T, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return v, err
	}
	var tree any
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if err := d.Decode(&tree); err != nil {
		return v, err
	}
	var walk func(any) any
	walk = func(x any) any {
		switch x := x.(type) {
		case string:
			return WithoutLogins(x)
		case []any:
			for i := range x {
				x[i] = walk(x[i])
			}
		case map[string]any:
			for k := range x {
				x[k] = walk(x[k])
			}
		}
		return x
	}
	if raw, err = json.Marshal(walk(tree)); err != nil {
		return v, err
	}
	var out T
	err = json.Unmarshal(raw, &out)
	return out, err
}

// Logins is what is secret of the logins in text's URLs, for a Set: as InValue finds them, and a token
// in the user's place of an http URL. One taken from the environment (${NAME}) is no text of its own.
func Logins(text string) (out []string) {
	eachURL(text, func(scheme, rest string) string {
		login, _, ok := cutLogin(rest)
		switch {
		case !ok || strings.Contains(login, "${"):
		case strings.Contains(login, ":"):
			out = append(out, logins(scheme+"://"+rest)...)
		case web(scheme):
			out = append(out, "//"+login+"@")
			if looksRandom(login) {
				out = append(out, login)
			}
		}
		return rest
	})
	return out
}

// GivenLogins is Logins of what was given for a URL, which may lack its scheme (see URLForMessage).
func GivenLogins(given string) []string {
	if given != "" && !strings.Contains(given, "://") {
		given = "https://" + given
	}
	return Logins(given)
}

// An image's name has no scheme (registry.example/app:1.0), so no login in one is seen by the functions
// above. The two below are for a value known to be such a name, or a part of one: in any other text
// bob:pw@host is not told from npm:left-pad@1.3.0 or an address of a mailbox.

// WithoutImageLogin is an image's name without the login before its registry.
func WithoutImageLogin(name string) string {
	scheme, _, rest := cutImageLogin(name)
	return scheme + rest
}

// ImageLogins is what is secret of the login in an image's name, for a Set.
func ImageLogins(name string) (out []string) {
	_, login, rest := cutImageLogin(name)
	if login == "" || strings.Contains(login, "${") {
		return nil
	}
	host, _, _ := strings.Cut(rest, "/")
	out = append(out, login+"@"+host)
	if looksRandom(login) {
		out = append(out, login)
	}
	if user, password, ok := strings.Cut(login, ":"); ok && password != "" {
		if looksRandom(user) {
			out = append(out, user)
		}
		out = append(out, login, login+"@")
		if !slices.Contains(append(strings.FieldsFunc(rest, func(r rune) bool { return strings.ContainsRune("/:@.", r) }), user), password) {
			out = append(out, password, unescaped(password))
		}
	}
	return out
}

// digest is what an image's name ends with that says which: name@sha256:….
var digest = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`@(?:sha\d+:[^@]*|[a-z][a-z0-9]*(?:[+._-][a-z0-9]+)*:[0-9a-fA-F]{32,})$`)
})

func cutImageLogin(name string) (scheme, login, rest string) {
	if i := strings.Index(name, "://"); i >= 0 {
		scheme, name = name[:i+len("://")], name[i+len("://"):]
	}
	bare, which := name, ""
	if at := digest().FindStringIndex(name); at != nil {
		bare, which = name[:at[0]], name[at[0]:]
	}
	at := strings.LastIndex(bare, "@")
	if at < 1 {
		return scheme, "", name
	}
	login, bare = bare[:at], bare[at+1:]
	if host, _, _ := strings.Cut(bare, "/"); !strings.Contains(login, ":") {
		if _, port, ok := strings.Cut(host, ":"); ok && strings.Trim(port, "0123456789") != "" {
			return scheme, "", name // git@github.com:x/y, a repository of git's
		}
	}
	return scheme, login, bare + which
}

func withoutUser(scheme, rest string) string {
	if login, host, ok := cutLogin(rest); ok && (web(scheme) || strings.Contains(login, ":")) {
		return host
	}
	return rest
}

// web reports whether a user alone is a login: over ssh it is an account's name (git@).
func web(scheme string) bool {
	return strings.HasSuffix(scheme, "http") || strings.HasSuffix(scheme, "https")
}

// credentialParam reports whether a query's parameter holds a credential: its name LooksSecret, or is
// one of the names signed addresses use.
func credentialParam(name string) bool {
	switch n := strings.ToLower(name); n {
	case "sig":
		return true
	default:
		return LooksSecret(name) || strings.HasSuffix(n, "signature") || strings.HasSuffix(n, "apikey")
	}
}

// eachURL is text with each URL in it, after its scheme and ://, as each gives it back. A URL ends at a
// space, a quote, a < > or `, and where the next one starts (GOPROXY's list).
func eachURL(text string, each func(scheme, rest string) string) string {
	if !strings.Contains(text, "://") {
		return text
	}
	var b strings.Builder
	for {
		i := strings.Index(text, "://")
		if i < 0 {
			b.WriteString(text)
			return b.String()
		}
		scheme := text[schemeAt(text[:i]):i]
		i += len("://")
		b.WriteString(text[:i])
		text = text[i:]
		end := len(text)
		if j := strings.IndexAny(text, " \t\r\n\"'<>`"); j >= 0 {
			end = j
		}
		if j := strings.Index(text[:end], "://"); j >= 0 {
			end = schemeAt(text[:j])
		}
		b.WriteString(each(strings.ToLower(scheme), text[:end]))
		text = text[end:]
	}
}

// schemeAt is where the scheme text ends with starts.
func schemeAt(text string) int {
	return len(strings.TrimRightFunc(text, func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("+-.", r)
	}))
}
