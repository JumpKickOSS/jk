package licenses

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestClassify(t *testing.T) {
	for _, c := range []struct{ name, text, want string }{
		{"apache", "                                 Apache License\n                           Version 2.0, January 2004\n\n   TERMS AND CONDITIONS FOR USE, REPRODUCTION, AND DISTRIBUTION\n", "Apache-2.0"},
		{"apache header", "Licensed under the Apache License, Version 2.0 (the \"License\");", "Apache-2.0"},
		{"mit", "MIT License\n\nPermission is hereby granted, free of charge, to any person obtaining a copy\nof this software ... The above copyright notice and this permission notice shall be included in all\ncopies", "MIT"},
		{"mit in markdown", "**Permission is hereby granted, free of charge, to any person obtaining a copy** of this. The above copyright notice and this\npermission notice shall be included in all", "MIT"},
		{"mit naming its next paragraph", "Permission is hereby granted, free of charge, to any person obtaining a copy of this. The above copyright notice and this permission notice (including the next paragraph) shall be included in all", "MIT"},
		{"bsd3", "Redistribution and use in source and binary forms, with or without\nmodification, are permitted provided that ...\n * Neither the name of Google Inc. nor", "BSD-3-Clause"},
		{"bsd2", "Redistribution and use in source and binary forms, with or without\nmodification, are permitted provided that the following conditions are met:\n1. ...\n2. ...", "BSD-2-Clause"},
		{"isc", "Permission to use, copy, modify, and/or distribute this software for any purpose with or without fee is hereby granted, provided that the above copyright notice and this permission notice appear in all copies.", "ISC"},
		{"0bsd", "Permission to use, copy, modify, and/or distribute this software for any\npurpose with or without fee is hereby granted.\n\nTHE SOFTWARE IS PROVIDED", "0BSD"},
		{"epl2", "Eclipse Public License - v 2.0\n==============================\n", "EPL-2.0"},
		{"ofl", "This Font Software is licensed under the SIL Open Font License, Version 1.1.", "OFL-1.1"},
		{"mpl", "Mozilla Public License Version 2.0\n==================================", "MPL-2.0"},
		{"choice", "Mozilla Public License Version 2.0\n...\nApache License\nVersion 2.0\nTERMS AND CONDITIONS FOR USE, REPRODUCTION, AND DISTRIBUTION", "Apache-2.0 OR MPL-2.0"},
		{"gpl is not known", "GNU GENERAL PUBLIC LICENSE\nVersion 3, 29 June 2007", ""},
		{"empty", "", ""},
		{"a readme", "This library parses TOML.", ""},
	} {
		if got := Classify(c.text); got != c.want {
			t.Errorf("%s: Classify = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestNamed(t *testing.T) {
	for in, want := range map[string]string{
		"Apache-2.0": "Apache-2.0",
		"apache-2.0": "Apache-2.0",
		"The Apache Software License, Version 2.0":                                            "Apache-2.0",
		"https://www.apache.org/licenses/LICENSE-2.0.txt\r":                                   "Apache-2.0",
		"http://www.apache.org/licenses/LICENSE-2.0.txt":                                      "Apache-2.0",
		"BSD-3-Clause;link=https://asm.ow2.io/LICENSE.txt":                                    "BSD-3-Clause",
		"https://opensource.org/licenses/BSD-3-Clause":                                        "BSD-3-Clause",
		"https://opensource.org/license/mit":                                                  "MIT",
		"Eclipse Public License, Version 2.0;link=\"https://www.eclipse.org/legal/epl-2.0/\"": "EPL-2.0",
		"0BSD":                     "0BSD",
		"The BSD 2-Clause License": "BSD-2-Clause",
		"GPL-3.0":                  "",
		"":                         "",
		"BSD":                      "", // which BSD is not said
	} {
		if got := Named(in); got != want {
			t.Errorf("Named(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsKnown(t *testing.T) {
	for id, want := range map[string]bool{"MIT": true, "Apache-2.0 OR MPL-2.0": true, "GPL-3.0": false, "": false, "MIT OR GPL-3.0": false, "MIT AND EPL-1.0": true, "MIT AND GPL-2.0": false} {
		if IsKnown(id) != want {
			t.Errorf("IsKnown(%q) = %v", id, !want)
		}
	}
}

// TestModuleCacheLicences classifies the licence file of every module in this module's graph,
// read from the local module cache (skipped where the cache does not have them).
func TestModuleCacheLicences(t *testing.T) {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Path}} {{.Dir}}", "all").Output()
	if err != nil {
		t.Skip("go list -m:", err)
	}
	n := 0
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		path, dir, _ := strings.Cut(l, " ")
		if dir == "" || strings.HasPrefix(path, "jumpkick.build/") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, "LICENSE"))
		if err != nil {
			continue
		}
		n++
		if id := Classify(string(b)); !IsKnown(id) {
			t.Errorf("%s: LICENSE classifies as %q", path, id)
		}
	}
	if n == 0 {
		t.Skip("no module in the cache")
	}
}
