package form

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/term"
)

var newProject = Form{
	Title: "New",
	Steps: []Step{
		{Title: "Project", Fields: []Field{
			{Key: "lang", Label: "Language", Kind: KindChoice, Options: []Option{{ID: "java"}, {ID: "kotlin"}}, Default: "java"},
			{Key: "name", Label: "Name", Kind: KindText, Pattern: "[a-z]+"},
			{Key: "group", Label: "Group", Kind: KindText, DefaultFrom: "git-email"},
			{Key: "template", Label: "Template", Kind: KindSearch, Source: "/t?lang={lang}"},
			{Key: "native", Label: "Native", Kind: KindBool, Default: false, Advanced: true},
		}},
		{Title: "Template options", Fields: []Field{
			{Key: "database", Label: "Database", Kind: KindChoice, Options: []Option{{ID: "none"}, {ID: "postgres"}}, Default: "postgres"},
			{Key: "migrations", Label: "Migrations", Kind: KindChoice, Options: []Option{{ID: "flyway"}, {ID: "liquibase"}}, Default: "flyway",
				When: func(v Values) bool { return v["database"] != "none" }},
			{Key: "features", Label: "Features", Kind: KindMulti, Options: []Option{{ID: "web"}, {ID: "cli"}}},
		}},
	},
}

var flags = map[string]Flag{"lang": {Name: "--lang"}, "name": {Positional: true}, "template": {Name: "-t"}}

func sources(endpoints *[]string) Sources {
	return Sources{
		Derived: func(name string) (any, bool) {
			if name == "git-email" {
				return "com.example", true
			}
			return nil, false
		},
		Search: func(_ Field, endpoint, _ string) []Option {
			*endpoints = append(*endpoints, endpoint)
			return []Option{{ID: "spring-boot/webmvc"}, {ID: "cli"}}
		},
	}
}

// expected is what the scripts answer; migrations is hidden by database = none and takes its
// default.
func expected() Values {
	return Values{
		"lang": "kotlin", "name": "demo", "group": "com.example", "template": "cli",
		"native": false, "database": "none", "migrations": "flyway", "features": []string{"web"},
	}
}

func runForm(endpoints *[]string, given Values) func(context.Context, *Asker) (Values, error) {
	return func(ctx context.Context, a *Asker) (Values, error) {
		return a.Run(ctx, newProject, sources(endpoints), given, nil)
	}
}

func TestFormLiveWalksShownFieldsAndSkipsHiddenAndAdvanced(t *testing.T) {
	for _, m := range liveModes {
		t.Run(m.String(), func(t *testing.T) {
			var endpoints []string
			keys := right + enter + // kotlin
				"demo" + enter + // name
				enter + // group default
				down + enter + // template: cli
				left + enter + // database: none, so migrations is hidden
				" " + enter // features: web
			r := script(t, m, keys, "", runForm(&endpoints, nil))
			if r.err != nil || !reflect.DeepEqual(r.answer, expected()) {
				t.Fatalf("answer %v, %v", r.answer, r.err)
			}
			if len(endpoints) == 0 || endpoints[0] != "/t?lang=kotlin" {
				t.Errorf("endpoints %q", endpoints)
			}
			wantContains(t, "screen", r.screen, "□  Language ➜ kotlin", "□  Database ➜ none", "□  Features ➜ web", "Template options")
			wantLacks(t, "screen", r.screen, "Migrations", "Native")
		})
	}
}

func TestFormPlainGetsTheSameAnswers(t *testing.T) {
	var endpoints []string
	r := script(t, plain, "", "2\ndemo\n\ncli\n1\n1\n", runForm(&endpoints, nil))
	if r.err != nil || !reflect.DeepEqual(r.answer, expected()) {
		t.Fatalf("answer %v, %v\n%s", r.answer, r.err, r.written)
	}
	if !strings.HasPrefix(r.written, "jk: = New > Project\nLanguage\n  1) (*) java\n  2) ( ) kotlin\nSelect [1]: -> kotlin\n") {
		t.Errorf("written:\n%s", r.written)
	}
	wantContains(t, "written", r.written, "Group [com.example]: -> com.example\n", "jk: = New > Template options\n")
	wantLacks(t, "written", r.written, "Migrations", "Native", "\x1b")
}

func TestFormAnswersGivenUpFrontAreShownSettled(t *testing.T) {
	var endpoints []string
	given := Values{"lang": "kotlin", "name": "demo", "template": "cli", "native": true}
	r := script(t, plain, "", "\n1\n1\n", runForm(&endpoints, given))
	if r.err != nil || r.answer["native"] != true || r.answer["lang"] != "kotlin" {
		t.Fatalf("answer %v, %v", r.answer, r.err)
	}
	wantContains(t, "written", r.written, "Language\n-> kotlin\n", "Name\n-> demo\n", "Native\n-> Yes\n")
	wantLacks(t, "written", r.written, "Select [1]: -> kotlin")

	live := script(t, ansi, enter+enter+enter+" "+enter, "", runForm(&endpoints, given))
	if live.err != nil {
		t.Fatal(live.err)
	}
	wantContains(t, "screen", live.screen, "□  Language ➜ kotlin", "□  Name ➜ demo")
}

func TestFormSettledAnswersAreNotShownAgain(t *testing.T) {
	var endpoints []string
	settled := Values{"lang": "kotlin", "name": "demo", "group": "com.example", "template": "cli"}
	r := script(t, plain, "", "1\n1\n", func(ctx context.Context, a *Asker) (Values, error) {
		return a.Run(ctx, newProject, sources(&endpoints), nil, settled)
	})
	if r.err != nil || !reflect.DeepEqual(r.answer, expected()) {
		t.Fatalf("answer %v, %v", r.answer, r.err)
	}
	wantLacks(t, "written", r.written, "Project", "Language")
}

func TestFormBackingOutOfAnyFieldAnswersNothing(t *testing.T) {
	for _, m := range allModes {
		var endpoints []string
		r := script(t, m, enter+ctrlC, "1\n", runForm(&endpoints, nil))
		if r.err == nil || r.answer != nil {
			t.Errorf("%v: %v, %v", m, r.answer, r.err)
		}
	}
}

func TestSummaryPrintsTheEquivalentCommand(t *testing.T) {
	const command = "jk new demo --lang kotlin -t cli -p database=none -p features=web"
	line, err := newProject.Command("jk new", expected(), flags, sources(new([]string)).Derived)
	if err != nil || line != command {
		t.Fatalf("command %q, %v", line, err)
	}
	for _, m := range allModes {
		r := script(t, m, "", "", func(_ context.Context, a *Asker) (bool, error) {
			a.Summary(line)
			return true, nil
		})
		if m == plain {
			if r.written != "Equivalent command: "+command+"\n" {
				t.Errorf("plain %q", r.written)
			}
		} else if got := strings.Join(r.last(), ""); got != "Equivalent command  "+command {
			t.Errorf("%v %q", m, got)
		}
	}
}

func TestCommandSpelling(t *testing.T) {
	f := Form{Steps: []Step{{Fields: []Field{
		{Key: "dir", Kind: KindPath},
		{Key: "fast", Kind: KindBool, Default: true},
		{Key: "slow", Kind: KindBool},
		{Key: "msg", Kind: KindText, Optional: true},
	}}}}
	fl := map[string]Flag{"fast": {Name: "--fast"}, "slow": {Name: "--slow"}, "dir": {Positional: true}}
	for _, tc := range []struct {
		answers Values
		want    string
	}{
		{Values{"dir": "a b", "slow": true}, "x 'a b' --slow"},
		{Values{"dir": "d", "fast": false, "slow": false}, "x d --fast=false --slow=false"},
		{Values{"dir": "d", "slow": true, "msg": "it's"}, `x d --slow -p 'msg=it'\''s'`},
	} {
		if got, err := f.Command("x", tc.answers, fl, nil); err != nil || got != tc.want {
			t.Errorf("%v: %q, %v; want %q", tc.answers, got, err, tc.want)
		}
	}
	if _, err := f.Command("x", Values{}, fl, nil); err == nil {
		t.Error("unsettled answers must not render")
	}
}

func TestCheck(t *testing.T) {
	derived := sources(new([]string)).Derived
	for _, tc := range []struct {
		name    string
		answers Values
		want    []string // problem messages; nil means settled
	}{
		{"defaults and answers", Values{"name": "demo", "template": "cli", "features": []string{}}, nil},
		{"missing", Values{}, []string{"name needs a value", "template needs a value", "features needs a value"}},
		{"empty required text", Values{"name": "", "template": "cli", "features": []string{"web"}}, []string{"name needs a value"}},
		{"pattern", Values{"name": "Demo", "template": "cli", "features": []string{"web"}}, []string{"name must match [a-z]+; got 'Demo'"}},
		{"option", Values{"name": "d", "template": "cli", "lang": "rust", "features": []string{"web"}}, []string{"lang must be one of java, kotlin; got 'rust'"}},
		{"bool", Values{"name": "d", "template": "cli", "native": "yes", "features": []string{"web"}}, []string{"native must be true or false"}},
		{"multi twice", Values{"name": "d", "template": "cli", "features": []string{"web", "web"}}, []string{"features lists an option twice"}},
		{"multi type", Values{"name": "d", "template": "cli", "features": "web"}, []string{"features must be a list of web, cli"}},
		{"search empty", Values{"name": "d", "template": "", "features": []string{"web"}}, []string{"template needs a value"}},
		{"unknown key", Values{"name": "d", "template": "cli", "zz": 1, "features": []string{"web"}}, []string{"'zz' is not a field of this form"}},
	} {
		_, err := newProject.Check(tc.answers, derived)
		var got []string
		var ue *UnsettledError
		if errors.As(err, &ue) {
			for _, p := range ue.Problems {
				got = append(got, p.Message)
			}
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	v, _ := newProject.Check(Values{"name": "d", "template": "cli", "features": []string{"cli", "web"}, "database": "none"}, derived)
	if !reflect.DeepEqual(v["features"], []string{"web", "cli"}) || v["migrations"] != "flyway" {
		t.Errorf("settled %v: multi in option order, hidden field defaulted", v)
	}
}

func TestUnattended(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name      string
		assumeYes bool
		ask       func(*Asker) (any, error)
		want      any
		wantErr   string
	}{
		{"line default", false, func(a *Asker) (any, error) { return a.Line(ctx, Line{Label: "G", Default: "d"}) }, "d", ""},
		{"line required", false, func(a *Asker) (any, error) { return a.Line(ctx, Line{Key: "name", Label: "Name", Required: true}) }, "", "name needs a value"},
		{"line optional", false, func(a *Asker) (any, error) { return a.Line(ctx, Line{Label: "M"}) }, "", ""},
		{"confirm declines", false, func(a *Asker) (any, error) { return a.Confirm(ctx, Confirm{Label: "Go", Default: DefaultYes}) }, false, ""},
		{"confirm --yes", true, func(a *Asker) (any, error) { return a.Confirm(ctx, Confirm{Label: "Go", Default: DefaultNo}) }, true, ""},
		{"inline declines", false, func(a *Asker) (any, error) { return a.InlineConfirm(ctx, "Go?", true) }, false, ""},
		{"inline --yes", true, func(a *Asker) (any, error) { return a.InlineConfirm(ctx, "Go?", false) }, true, ""},
		{"select default", false, func(a *Asker) (any, error) {
			return a.Select(ctx, Select{Label: "L", Options: langs, Default: "kotlin"})
		}, "kotlin", ""},
		{"select --yes takes the default", true, func(a *Asker) (any, error) {
			return a.Select(ctx, Select{Label: "L", Options: langs, Default: "kotlin"})
		}, "kotlin", ""},
		{"select no default", false, func(a *Asker) (any, error) { return a.Select(ctx, Select{Label: "Language", Options: langs}) }, "", "Language needs a value"},
		{"multi defaults", false, func(a *Asker) (any, error) {
			return a.MultiSelect(ctx, MultiSelect{Label: "F", Options: langs, Defaults: []string{"groovy", "java"}})
		}, []string{"java", "groovy"}, ""},
		{"typeahead no default", false, func(a *Asker) (any, error) { return a.Typeahead(ctx, Typeahead{Key: "t", Search: search}) }, "", "t needs a value"},
		{"path default", false, func(a *Asker) (any, error) { return a.Path(ctx, Path{Label: "D", Default: "."}) }, ".", ""},
	} {
		var out bytes.Buffer
		a := New(Config{Mode: Unattended, Out: &out, AssumeYes: tc.assumeYes})
		got, err := tc.ask(a)
		if tc.wantErr != "" {
			if err == nil || err.Error() != tc.wantErr || !errors.Is(err, ErrNoAnswer) {
				t.Errorf("%s: err %v, want %q", tc.name, err, tc.wantErr)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %#v, %v; want %#v", tc.name, got, err, tc.want)
		}
		if out.Len() != 0 {
			t.Errorf("%s: an unattended question wrote %q", tc.name, out.String())
		}
	}

	// A form unattended: given answers and defaults, nothing asked.
	a := New(Config{Mode: Unattended})
	v, err := a.Run(ctx, newProject, sources(new([]string)), Values{"name": "demo", "template": "cli", "features": []string{"web"}}, nil)
	if err != nil || v["group"] != "com.example" || v["lang"] != "java" {
		t.Errorf("unattended form %v, %v", v, err)
	}
	_, err = a.Run(ctx, newProject, sources(new([]string)), Values{"name": "demo", "features": []string{}}, nil)
	if !errors.Is(err, ErrNoAnswer) || err.Error() != "template needs a value" {
		t.Errorf("unattended form without an answer: %v", err)
	}
}

func TestPlainEndOfInputTakesDefaultsFromThenOn(t *testing.T) {
	var out bytes.Buffer
	a := New(Config{Mode: Plain, In: strings.NewReader(""), Out: &out})
	ctx := context.Background()
	if v, err := a.Line(ctx, Line{Label: "G", Default: "d"}); v != "d" || err != nil {
		t.Errorf("%q, %v", v, err)
	}
	if !a.Ended() {
		t.Error("input ended")
	}
	if v, err := a.Select(ctx, Select{Label: "L", Options: langs, Default: "java"}); v != "java" || err != nil {
		t.Errorf("%q, %v", v, err)
	}
	if _, err := a.Line(ctx, Line{Key: "n", Required: true}); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("required after end: %v", err)
	}
}

func TestDecide(t *testing.T) {
	for _, tc := range []struct {
		f    Facts
		want Mode
	}{
		{Facts{StdinTTY: true, SessionLive: true, ANSI: true}, Live},
		{Facts{StdinTTY: true, SessionLive: true}, Plain},
		{Facts{StdinTTY: true, ANSI: true}, Plain},
		{Facts{SessionLive: true, ANSI: true}, Unattended},
		{Facts{NonInteractive: true, StdinTTY: true, SessionLive: true, ANSI: true}, Unattended},
	} {
		if got := Decide(tc.f); got != tc.want {
			t.Errorf("%+v: %v, want %v", tc.f, got, tc.want)
		}
	}
}

func TestNewFallsBack(t *testing.T) {
	dead := term.NewMemory(nil)
	dead.Close()
	if m := New(Config{Mode: Live, Session: dead, In: strings.NewReader("")}).Mode(); m != Plain {
		t.Errorf("dead session with input: %v", m)
	}
	if m := New(Config{Mode: Live}).Mode(); m != Unattended {
		t.Errorf("no session, no input: %v", m)
	}
}

func TestLiveQuestionEndsWithTheContextOrTheTerminal(t *testing.T) {
	rec := newRecorder(t, "")
	a := New(Config{Mode: Live, Session: rec, Theme: themeOf(ansi)})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := a.Line(ctx, Line{Label: "Name"}); !errors.Is(err, ErrCancelled) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("context: %v", err)
	}
	if rec.Mode() != term.ModeCooked {
		t.Error("left in prompt mode")
	}

	rec = newRecorder(t, "")
	a = New(Config{Mode: Live, Session: rec, Theme: themeOf(ansi)})
	time.AfterFunc(100*time.Millisecond, func() { rec.Close() })
	if _, err := a.Line(context.Background(), Line{Label: "Name"}); !errors.Is(err, ErrCancelled) {
		t.Errorf("terminal gone: %v", err)
	}
}
