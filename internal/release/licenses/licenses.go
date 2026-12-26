// Package licenses names the licence of a third-party component from what it ships: a licence
// file's text, a licence name or a licence URL. It knows the handful of permissive and weak
// copyleft licences a release of jk may carry and nothing else: an unknown text is "", never a
// guess, so the notices generator fails loudly instead of shipping a wrong attribution.
package licenses

import (
	"regexp"
	"strings"
)

// Known are the SPDX identifiers a release may ship. Anything else needs the owner's decision.
var Known = []string{"0BSD", "Apache-2.0", "BSD-2-Clause", "BSD-3-Clause", "EPL-1.0", "EPL-2.0",
	"ISC", "MIT", "MPL-2.0", "OFL-1.1", "PostgreSQL", "Unicode-3.0", "Unlicense", "Zlib"}

// IsKnown reports whether id is one of Known, or a choice ("A OR B") or a sum ("A AND B") of them.
func IsKnown(id string) bool {
	if id == "" {
		return false
	}
	for _, part := range strings.FieldsFunc(strings.NewReplacer(" OR ", "\x00", " AND ", "\x00").Replace(id), func(r rune) bool { return r == 0 }) {
		found := false
		for _, k := range Known {
			found = found || k == part
		}
		if !found {
			return false
		}
	}
	return true
}

var space = regexp.MustCompile(`[\s*#/>]+`)

// norm folds a licence text to lower case single-spaced words, comment leaders dropped.
func norm(s string) string {
	return strings.TrimSpace(space.ReplaceAllString(strings.ToLower(s), " "))
}

// Classify names the licence of a licence file's text, or "" when the text is none it knows.
func Classify(text string) string {
	t := norm(text)
	// A choice of two licences in one file (DOMPurify's MPL-2.0 or Apache-2.0).
	if strings.Contains(t, "mozilla public license version 2.0") && strings.Contains(t, "apache license") &&
		strings.Contains(t, "terms and conditions for use, reproduction, and distribution") {
		return "Apache-2.0 OR MPL-2.0"
	}
	has := func(ps ...string) bool {
		for _, p := range ps {
			if !strings.Contains(t, norm(p)) {
				return false
			}
		}
		return true
	}
	switch {
	case has("apache license", "version 2.0") && (has("terms and conditions for use, reproduction, and distribution") ||
		has("licensed under the apache license, version 2.0")):
		return "Apache-2.0"
	case has("mozilla public license version 2.0") || has("mozilla public license, v. 2.0"):
		return "MPL-2.0"
	case has("eclipse public license - v 2.0") || has("eclipse public license v. 2.0") || has("eclipse public license, version 2.0") ||
		has("eclipse public license - version 2.0"):
		return "EPL-2.0"
	case has("eclipse public license - v 1.0") || has("eclipse public license v1.0"):
		return "EPL-1.0"
	case has("eclipse distribution license - v 1.0") || has("eclipse distribution license v1.0"):
		return "BSD-3-Clause" // the EDL is the BSD 3-clause text
	case has("sil open font license", "version 1.1"):
		return "OFL-1.1"
	case has("this is free and unencumbered software released into the public domain"):
		return "Unlicense"
	case has("permission is hereby granted, free of charge, to any person obtaining a copy",
		"the above copyright notice and this permission notice") &&
		(has("this permission notice shall be included") || has("this permission notice (including the next paragraph) shall be included")):
		return "MIT"
	case has("permission to use, copy, modify, and/or distribute this software for any purpose with or without fee is hereby granted") ||
		has("permission to use, copy, modify, and distribute this software for any purpose with or without fee is hereby granted"):
		if has("the above copyright notice and this permission notice appear in all copies") {
			return "ISC"
		}
		return "0BSD"
	case has("this software is provided 'as-is', without any express or implied warranty",
		"altered source versions must be plainly marked as such"):
		return "Zlib"
	case has("unicode", "permission is hereby granted, free of charge, to any person obtaining a copy of data files"):
		return "Unicode-3.0"
	case has("redistribution and use in source and binary forms, with or without modification, are permitted"):
		if has("neither the name") || has("names of its contributors may be used to endorse") ||
			has("may not be used to endorse or promote products derived") {
			return "BSD-3-Clause"
		}
		return "BSD-2-Clause"
	}
	return ""
}

// byName maps the licence names and URLs that manifests and build descriptors write to SPDX
// identifiers. Keys are normalised (norm, then trailing ".txt", ".html", ".php" and "/" removed).
var byName = map[string]string{
	"apache-2.0": "Apache-2.0", "apache 2": "Apache-2.0", "apache 2.0": "Apache-2.0",
	"apache license, version 2.0": "Apache-2.0", "the apache license, version 2.0": "Apache-2.0",
	"the apache software license, version 2.0": "Apache-2.0", "apache license 2.0": "Apache-2.0",
	"http:www.apache.org licenses license-2.0": "Apache-2.0", "https:www.apache.org licenses license-2.0": "Apache-2.0",
	"mit": "MIT", "the mit license": "MIT", "mit license": "MIT",
	"https:opensource.org license mit": "MIT", "https:opensource.org licenses mit": "MIT",
	"http:www.opensource.org licenses mit-license": "MIT",
	"bsd-3-clause": "BSD-3-Clause", "https:opensource.org licenses bsd-3-clause": "BSD-3-Clause",
	"the bsd 3-clause license": "BSD-3-Clause", "bsd-2-clause": "BSD-2-Clause", "the bsd 2-clause license": "BSD-2-Clause",
	"http:www.opensource.org licenses bsd-license": "BSD-2-Clause",
	"0bsd": "0BSD", "epl-2.0": "EPL-2.0", "eclipse public license, version 2.0": "EPL-2.0",
	"eclipse public license v2.0": "EPL-2.0", "eclipse public license - v 2.0": "EPL-2.0",
	"epl-1.0": "EPL-1.0", "eclipse public license - v 1.0": "EPL-1.0", "mpl-2.0": "MPL-2.0",
	"isc": "ISC", "ofl-1.1": "OFL-1.1",
}

// Named maps a licence name, SPDX id or URL (as manifests write them, maybe with a ";link=…"
// suffix) to an SPDX identifier, or "" when it is none it knows.
func Named(s string) string {
	s, _, _ = strings.Cut(s, ";")
	s = strings.Trim(strings.TrimSpace(s), `"`)
	for _, k := range Known {
		if strings.EqualFold(s, k) {
			return k
		}
	}
	n := norm(strings.NewReplacer("//", " ", "/", " ").Replace(s))
	n = strings.ReplaceAll(n, ": ", ":")
	for _, suf := range []string{".txt", ".html", ".php", ".md"} {
		n = strings.TrimSuffix(n, suf)
	}
	return byName[strings.TrimSpace(n)]
}
