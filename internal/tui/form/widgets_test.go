package form

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/tui"
)

var langs = []Option{{ID: "java", Label: "Java", Help: "The JVM's own"}, {ID: "kotlin", Label: "Kotlin"}, {ID: "groovy"}}

func many() []Option {
	var out []Option
	for i := 1; i <= 12; i++ {
		out = append(out, Option{ID: "o" + strconv.Itoa(i)})
	}
	return out
}

var catalogue = []Option{
	{ID: "spring-boot/webmvc", Help: "Servlet stack"},
	{ID: "spring-boot/webflux", Help: "Reactive stack"},
	{ID: "quarkus/rest"},
	{ID: "cli"},
}

func search(query string) []Option {
	var out []Option
	for _, o := range catalogue {
		if strings.Contains(o.ID, strings.ToLower(query)) {
			out = append(out, o)
		}
	}
	return out
}

func selectLang(def string) func(context.Context, *Asker) (string, error) {
	return func(ctx context.Context, a *Asker) (string, error) {
		return a.Select(ctx, Select{Label: "Language", Options: langs, Default: def})
	}
}

func TestSelectLive(t *testing.T) {
	for _, m := range liveModes {
		t.Run(m.String(), func(t *testing.T) {
			// A short list is one inline row moved with left and right.
			r := script(t, m, right+enter, "", selectLang("kotlin"))
			if r.err != nil || r.answer != "groovy" {
				t.Fatalf("answer %q, %v", r.answer, r.err)
			}
			first := r.first()
			if len(first) != 2 {
				t.Errorf("first frame %q: want the header and one row", first)
			}
			wantContains(t, "inline row", first[len(first)-1], "Java", "Kotlin", "groovy")
			wantRows(t, "settled", r.last(), []string{"□  Language ➜ groovy"})

			// The focused option shows its help under the row.
			r = script(t, m, left+right+enter, "", selectLang(""))
			if r.answer != "java" {
				t.Errorf("answer %q", r.answer)
			}
			if f := r.first(); f[len(f)-1] != "   The JVM's own" {
				t.Errorf("help row %q", f[len(f)-1])
			}

			// A long list is vertical, moved with up and down, and scrolls.
			long := script(t, m, up+enter, "", func(ctx context.Context, a *Asker) (string, error) {
				return a.Select(ctx, Select{Label: "Pick", Options: many()})
			})
			if long.answer != "o12" {
				t.Errorf("answer %q", long.answer)
			}
			scrolled := long.frameWith("12 of 12")
			wantContains(t, "scrolled", scrolled, "   ●  o12", "   ○  o3")
			wantLacks(t, "scrolled", scrolled, "o2\n")
			firstLong := strings.Join(long.first(), "\n")
			wantContains(t, "first", firstLong, "   ●  o1", "   ○  o10")
			wantLacks(t, "first", firstLong, "o11")
		})
	}
}

func TestSegmentsArePillsOnlyOnThePillAxis(t *testing.T) {
	n := script(t, nerd, enter, "", selectLang("kotlin"))
	a := script(t, ansi, enter, "", selectLang("kotlin"))
	wantContains(t, "nerd", n.written, tui.PillLeftNerd, "Kotlin")
	wantLacks(t, "ansi", a.written, tui.PillLeftNerd)
	wantContains(t, "ansi", a.written, " Kotlin ")
}

func TestSelectPlain(t *testing.T) {
	for _, tc := range []struct{ lines, want string }{
		{"3\n", "groovy"},
		{"Kotlin\n", "kotlin"},
		{"java\n", "java"},
		{"9\n\n", "kotlin"},
	} {
		r := script(t, plain, "", tc.lines, selectLang("kotlin"))
		if r.err != nil || r.answer != tc.want {
			t.Errorf("%q: answer %q, %v; want %q", tc.lines, r.answer, r.err, tc.want)
		}
	}
	r := script(t, plain, "", "9\n\n", selectLang("kotlin"))
	want := "Language\n" +
		"  1) ( ) Java  The JVM's own\n" +
		"  2) (*) Kotlin\n" +
		"  3) ( ) groovy\n" +
		"Select [2]: Pick 1-3 or a listed id.\n" +
		"Select [2]: -> Kotlin\n"
	if r.written != want {
		t.Errorf("written:\n%s\nwant:\n%s", r.written, want)
	}
}

func toggle(defaults ...string) func(context.Context, *Asker) ([]string, error) {
	return func(ctx context.Context, a *Asker) ([]string, error) {
		return a.MultiSelect(ctx, MultiSelect{Label: "Features", Options: langs, Defaults: defaults})
	}
}

func TestMultiSelectLive(t *testing.T) {
	for _, m := range liveModes {
		t.Run(m.String(), func(t *testing.T) {
			r := script(t, m, down+" "+enter, "", toggle("groovy"))
			if !slices.Equal(r.answer, []string{"kotlin", "groovy"}) {
				t.Errorf("answer %q, %v", r.answer, r.err)
			}
			wantRows(t, "first frame", r.first(), []string{
				"■  Features",
				"   □  Java  The JVM's own",
				"   □  Kotlin",
				"   ■  groovy",
				"   1 of 3 selected · space toggles · a all",
			})
			wantContains(t, "after the toggle", r.frameWith("2 of 3"), "   ■  Kotlin", "   □  Java")
			wantRows(t, "settled", r.last(), []string{"□  Features ➜ Kotlin, groovy"})

			for _, tc := range []struct {
				keys string
				want []string
			}{
				{"a" + enter, []string{"java", "kotlin", "groovy"}},
				{"aa" + enter, []string{}},
				{"A" + enter, []string{"java", "kotlin", "groovy"}},
			} {
				r := script(t, m, tc.keys, "", toggle())
				if r.err != nil || !slices.Equal(r.answer, tc.want) || r.answer == nil {
					t.Errorf("%q: answer %#v, %v; want %q", tc.keys, r.answer, r.err, tc.want)
				}
			}
		})
	}
}

func TestMultiSelectPlain(t *testing.T) {
	for _, tc := range []struct {
		lines string
		want  []string
	}{
		{"3 1\n", []string{"java", "groovy"}},
		{"kotlin,groovy\n", []string{"kotlin", "groovy"}},
		{"all\n", []string{"java", "kotlin", "groovy"}},
		{"none\n", []string{}},
		{"rust\n\n", []string{"kotlin"}},
	} {
		r := script(t, plain, "", tc.lines, toggle("kotlin"))
		if r.err != nil || !slices.Equal(r.answer, tc.want) {
			t.Errorf("%q: answer %q, %v; want %q", tc.lines, r.answer, r.err, tc.want)
		}
	}
	r := script(t, plain, "", "rust\n\n", toggle("kotlin"))
	want := "Features\n" +
		"  1) [ ] Java  The JVM's own\n" +
		"  2) [x] Kotlin\n" +
		"  3) [ ] groovy\n" +
		"Select (e.g. 1 3, all, none) [2]: Pick 1-3 or a listed id.\n" +
		"Select (e.g. 1 3, all, none) [2]: -> Kotlin\n"
	if r.written != want {
		t.Errorf("written:\n%s\nwant:\n%s", r.written, want)
	}
}

func template(label string) func(context.Context, *Asker) (string, error) {
	return func(ctx context.Context, a *Asker) (string, error) {
		return a.Typeahead(ctx, Typeahead{Label: label, Search: search})
	}
}

func TestTypeaheadLive(t *testing.T) {
	for _, m := range liveModes {
		t.Run(m.String(), func(t *testing.T) {
			r := script(t, m, "web"+down+enter, "", template("Template"))
			if r.answer != "spring-boot/webflux" {
				t.Errorf("answer %q, %v", r.answer, r.err)
			}
			wantContains(t, "first", strings.Join(r.first(), "\n"), "   ○  quarkus/rest", "   ○  cli")
			narrowed := r.frameWith("   web▏")
			wantContains(t, "narrowed", narrowed, "   ●  spring-boot/webmvc  Servlet stack", "   ○  spring-boot/webflux  Reactive stack")
			wantLacks(t, "narrowed", narrowed, "quarkus")
			wantRows(t, "settled", r.last(), []string{"□  Template ➜ spring-boot/webflux"})

			// Nothing matches: a hint and a red row, and the question keeps asking.
			r = script(t, m, "zz"+enter+backspace+backspace+"cl"+enter, "", template("Template"))
			if r.answer != "cli" {
				t.Errorf("answer %q, %v", r.answer, r.err)
			}
			wantContains(t, "no match", r.frameWith("Nothing matches"), "   no match", "   Nothing matches 'zz'.")
		})
	}
}

func TestTypeaheadPlain(t *testing.T) {
	r := script(t, plain, "", "zz\nspring\n2\n", template("Template"))
	if r.answer != "spring-boot/webflux" {
		t.Errorf("answer %q, %v", r.answer, r.err)
	}
	want := "Template (type to search): Nothing matches 'zz'.\n" +
		"Template (type to search):   1) spring-boot/webmvc\n" +
		"  2) spring-boot/webflux\n" +
		"Pick 1-2, or search again.\n" +
		"Template (type to search): -> spring-boot/webflux\n"
	if r.written != want {
		t.Errorf("written:\n%s\nwant:\n%s", r.written, want)
	}
	if r := script(t, plain, "", "quark\n", template("T")); r.answer != "quarkus/rest" {
		t.Errorf("one match: %q, %v", r.answer, r.err)
	}
}

func name(ctx context.Context, a *Asker) (string, error) {
	return a.Line(ctx, Line{Key: "name", Label: "Name", Help: "Also the directory", Pattern: "[a-z][a-z0-9-]*", Required: true})
}

func group(ctx context.Context, a *Asker) (string, error) {
	return a.Line(ctx, Line{Label: "Group", Default: "com.example"})
}

func TestLineLive(t *testing.T) {
	for _, m := range liveModes {
		t.Run(m.String(), func(t *testing.T) {
			r := script(t, m, "Demo"+enter+strings.Repeat(backspace, 4)+"demo"+enter, "", name)
			if r.answer != "demo" {
				t.Errorf("answer %q, %v", r.answer, r.err)
			}
			wantContains(t, "miss", r.frameWith("does not match"),
				"■  Name  Also the directory", "   Demo▏", "   'Demo' does not match [a-z][a-z0-9-]*.")
			wantRows(t, "settled", r.last(), []string{"□  Name ➜ demo"})

			// Tab types the default in for editing; so does the right arrow.
			for _, k := range []string{tab, right} {
				if r := script(t, m, k+".app"+enter, "", group); r.answer != "com.example.app" {
					t.Errorf("%q: answer %q, %v", k, r.answer, r.err)
				}
			}
			// A required empty line says so.
			req := script(t, m, enter+"x"+enter, "", name)
			if req.answer != "x" {
				t.Errorf("answer %q", req.answer)
			}
			wantContains(t, "required", req.frameWith("needed"), "   A value is needed.")
		})
	}
}

func TestLinePlainReasksUntilThePatternMatches(t *testing.T) {
	r := script(t, plain, "", "Demo\n\ndemo\n", name)
	if r.answer != "demo" {
		t.Errorf("answer %q, %v", r.answer, r.err)
	}
	want := "Name (Also the directory): 'Demo' does not match [a-z][a-z0-9-]*.\n" +
		"Name (Also the directory): A value is needed.\n" +
		"Name (Also the directory): -> demo\n"
	if r.written != want {
		t.Errorf("written:\n%s\nwant:\n%s", r.written, want)
	}
}

func TestLineTakesItsDefaultOnAnEmptyLine(t *testing.T) {
	for _, m := range allModes {
		r := script(t, m, enter, "\n", group)
		if r.answer != "com.example" {
			t.Errorf("%v: answer %q, %v", m, r.answer, r.err)
		}
		if m == plain && !strings.HasPrefix(r.written, "Group [com.example]: -> com.example") {
			t.Errorf("written %q", r.written)
		}
	}
}

func TestBackingOut(t *testing.T) {
	for _, tc := range []struct {
		mode scriptMode
		keys string
		want error
	}{
		{nerd, "de" + ctrlC, ErrInterrupted},
		{ansi, "de" + ctrlC, ErrInterrupted},
		{ansi, "de" + esc, ErrCancelled},
		{plain, "", ErrNoAnswer}, // end of input, no default
	} {
		r := script(t, tc.mode, tc.keys, "", name)
		if !errors.Is(r.err, tc.want) || r.answer != "" {
			t.Errorf("%v %q: %q, %v; want %v", tc.mode, tc.keys, r.answer, r.err, tc.want)
		}
		if tc.mode != plain {
			wantRows(t, "cancelled row", r.last(), []string{"✘  Name"})
		}
	}
	if errors.Is(ErrInterrupted, ErrCancelled) {
		t.Error("Ctrl-C must be told apart from backing out")
	}
	r := script(t, plain, "", "", name)
	if r.err == nil || r.err.Error() != "name needs a value" {
		t.Errorf("no answer: %v", r.err)
	}
}

func mkdirs(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		if err := os.MkdirAll(filepath.Join(dir, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPathLive(t *testing.T) {
	for _, m := range liveModes {
		t.Run(m.String(), func(t *testing.T) {
			dir := t.TempDir()
			mkdirs(t, dir, "alpha", "alpine", "beta", ".hidden")
			if err := os.WriteFile(filepath.Join(dir, "alps.txt"), []byte("a file is not a candidate"), 0o644); err != nil {
				t.Fatal(err)
			}
			r := script(t, m, "a"+tab+"h"+tab+enter, "", func(ctx context.Context, a *Asker) (string, error) {
				return a.Path(ctx, Path{Label: "Directory", Default: ".", Required: true, Complete: Directories(dir, t.TempDir())})
			})
			if r.answer != "alpha/" {
				t.Errorf("answer %q, %v", r.answer, r.err)
			}
			wantContains(t, "listed", r.frameWith("alpine/"), "   alp▏", "   alpha/  alpine/")
			wantRows(t, "settled", r.last(), []string{"□  Directory ➜ alpha/"})

			empty := t.TempDir()
			r = script(t, m, "zz"+tab+backspace+backspace+"out"+enter, "", func(ctx context.Context, a *Asker) (string, error) {
				return a.Path(ctx, Path{Label: "Directory", Required: true, Complete: Directories(empty, empty)})
			})
			if r.answer != "out" {
				t.Errorf("answer %q, %v", r.answer, r.err)
			}
			wantContains(t, "nothing completes", r.frameWith("No directory"), "No directory starts with 'zz'.")
		})
	}
}

func TestPathPlain(t *testing.T) {
	dir := t.TempDir()
	ask := func(ctx context.Context, a *Asker) (string, error) {
		return a.Path(ctx, Path{Label: "Directory", Default: ".", Required: true, Complete: Directories(dir, dir)})
	}
	if r := script(t, plain, "", "work/apps\n", ask); r.answer != "work/apps" {
		t.Errorf("answer %q, %v", r.answer, r.err)
	}
	r := script(t, plain, "", "\n", ask)
	if r.answer != "." || r.written != "Directory [.]: -> .\n" {
		t.Errorf("answer %q, written %q", r.answer, r.written)
	}
}

func TestDirectoriesCompletion(t *testing.T) {
	base, home := t.TempDir(), t.TempDir()
	mkdirs(t, base, "alpha", "alpine", ".git", "sub/inner")
	mkdirs(t, home, "proj", ".config")
	for _, tc := range []struct {
		partial string
		want    []string
	}{
		{"", []string{"alpha/", "alpine/", "sub/"}},
		{"al", []string{"alpha/", "alpine/"}},
		{".", []string{".git/"}},
		{"sub/", []string{"sub/inner/"}},
		{"~/", []string{"~/proj/"}},
		{"~/.c", []string{"~/.config/"}},
		{"nowhere/", nil},
	} {
		if got := Directories(base, home)(tc.partial); !slices.Equal(got, tc.want) {
			t.Errorf("%q: %q, want %q", tc.partial, got, tc.want)
		}
	}
}

func confirm(def Default) func(context.Context, *Asker) (bool, error) {
	return func(ctx context.Context, a *Asker) (bool, error) {
		return a.Confirm(ctx, Confirm{Label: "Proceed", Default: def})
	}
}

func TestConfirmLive(t *testing.T) {
	for _, m := range liveModes {
		for _, tc := range []struct {
			def  Default
			keys string
			want bool
		}{
			{DefaultNo, "y", true},
			{DefaultYes, "N", false},
			{DefaultNo, enter, false},
			{DefaultYes, enter, true},
			{NoDefault, enter, false},
			{DefaultNo, right + left + right + enter, true},
			{DefaultNo, tab + enter, true},
		} {
			r := script(t, m, tc.keys, "", confirm(tc.def))
			if r.err != nil || r.answer != tc.want {
				t.Errorf("%v %v %q: %v, %v", m, tc.def, tc.keys, r.answer, r.err)
			}
			wantRows(t, "settled", r.last(), []string{"□  Proceed ➜ " + yesNoText(tc.want)})
		}
	}
	n := script(t, nerd, enter, "", confirm(DefaultYes))
	a := script(t, ansi, enter, "", confirm(DefaultYes))
	wantContains(t, "nerd", n.written, tui.PillLeftNerd, "Yes")
	wantLacks(t, "ansi", a.written, tui.PillLeftNerd)
	wantContains(t, "ansi", a.frameWith("Yes"), "    Yes   No")
}

func TestConfirmPlain(t *testing.T) {
	for _, tc := range []struct {
		def          Default
		lines        string
		want         bool
		wantWritten  string
		wantNoAnswer bool
	}{
		{DefaultNo, "maybe\nyes\n", true, "Proceed [y/N]: Answer y or n.\nProceed [y/N]: -> Yes\n", false},
		{DefaultYes, "\n", true, "Proceed [Y/n]: -> Yes\n", false},
		{NoDefault, "\nn\n", false, "Proceed [y/n]: Answer y or n.\nProceed [y/n]: -> No\n", false},
		{NoDefault, "", false, "Proceed [y/n]: \n", true},
	} {
		r := script(t, plain, "", tc.lines, confirm(tc.def))
		if r.answer != tc.want || r.written != tc.wantWritten || errors.Is(r.err, ErrNoAnswer) != tc.wantNoAnswer {
			t.Errorf("%v %q: %v, %v, written %q", tc.def, tc.lines, r.answer, r.err, r.written)
		}
	}
}

func TestInlineConfirm(t *testing.T) {
	const lead = "Update Now?"
	inline := func(ctx context.Context, a *Asker) (bool, error) { return a.InlineConfirm(ctx, lead, true) }
	for _, tc := range []struct {
		keys    string
		want    bool
		err     error
		settled string
	}{
		{enter, true, nil, lead + " ➜ Yes"},
		{right + enter, false, nil, lead + " ➜ No"},
		{"n", false, nil, lead + " ➜ No"},
		{"y", true, nil, lead + " ➜ Yes"},
		{esc, false, ErrCancelled, lead},
		{ctrlC, false, ErrInterrupted, lead},
	} {
		r := script(t, ansi, tc.keys, "", inline)
		if r.answer != tc.want || !errors.Is(r.err, tc.err) || (tc.err == nil && r.err != nil) {
			t.Errorf("%q: %v, %v", tc.keys, r.answer, r.err)
		}
		wantRows(t, "settled", r.last(), []string{tc.settled})
	}
	// The live row shows both answers after the lead.
	r := script(t, ansi, enter, "", inline)
	row := rows(r.frames[1])[0]
	if !strings.HasPrefix(row, lead+" ") || strings.Index(row, "Yes") > strings.LastIndex(row, "No") {
		t.Errorf("live row %q", row)
	}

	for _, tc := range []struct {
		lines   string
		want    bool
		err     error
		written string
	}{
		{"\n", true, nil, lead + " [Y/n]: -> Yes\n"},
		{"n\n", false, nil, lead + " [Y/n]: -> No\n"},
		{"maybe\nno\n", false, nil, lead + " [Y/n]: Answer y or n.\n" + lead + " [Y/n]: -> No\n"},
		{"", false, ErrCancelled, lead + " [Y/n]: \n"},
	} {
		r := script(t, plain, "", tc.lines, inline)
		if r.answer != tc.want || !errors.Is(r.err, tc.err) || (tc.err == nil && r.err != nil) || r.written != tc.written {
			t.Errorf("plain %q: %v, %v, written %q", tc.lines, r.answer, r.err, r.written)
		}
	}
}

func TestTypeaheadDrainedBeforeAnInlineConfirm(t *testing.T) {
	rec := newRecorder(t, "n") // typed before the question appeared
	a := New(Config{Mode: Live, Session: rec, Theme: themeOf(ansi)})
	rec.FeedAfter(2*typeaheadDrain, []byte(enter))
	got, err := a.InlineConfirm(context.Background(), "Go?", true)
	if err != nil || !got {
		t.Errorf("got %v, %v: the early n must be discarded", got, err)
	}
}
