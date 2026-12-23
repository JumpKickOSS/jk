package main

import (
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/cmd/jk/internal/clientcfg"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/tui"
)

// jkHome is the jk home: the client's override (tests), else the environment's (transport.HomeOf);
// "" when it names none, where only what needs no home runs (homeCheck).
func (c *client) jkHome() string {
	if c.homeDir != "" {
		return c.homeDir
	}
	h, _ := transport.HomeOf(c.env)
	return h
}

// homePacks is the packs directory of the jk home, as a list: empty without a home.
func (c *client) homePacks() []string {
	if h := c.jkHome(); h != "" {
		return []string{filepath.Join(h, "packs")}
	}
	return nil
}

// homeless are the verbs that run with no jk home: they read and write nothing in one.
var homeless = []string{"version", "help", "agent-hook"}

// homeCheck refuses a verb of a jk with no home (transport.ErrNoHome), before it reads a
// configuration or starts a daemon. Help and the version need none.
func (c *client) homeCheck(a *args.App, argv []string, globals *args.Invocation) (code int, done bool) {
	if c.jkHome() != "" {
		return 0, false
	}
	own := argv[:a.OwnArgsEnd(argv)]
	at := a.CommandIndex(own)
	if at < 0 || a.AsksForHelpOrVersion(argv) {
		return 0, false
	}
	if cmd := a.ResolveCommand(own[at]).Value; cmd != nil && slices.Contains(homeless, cmd.Name) {
		return 0, false
	}
	flag, _ := globals.Value(args.OutputOption)
	con := c.console(c.decideWith(globals, output.MachineRequested(flag, c.env), clientcfg.Files{}, false))
	defer con.Close()
	c.fail(con, "Home", transport.ErrNoHome.Error())
	return tui.ExitConfig, true
}

// configFor reads the file layers for inv, once per distinct (start, --config-file, --no-config):
// never before a command runs, so --version and --help read no file.
func (c *client) configFor(inv *args.Invocation) clientcfg.Files {
	start := c.startDir(inv)
	file, _ := inv.Value("config-file")
	o := clientcfg.Options{Home: c.jkHome(), Start: start, ConfigFile: file, NoConfig: inv.IsSet("no-config")}
	o.Ceilings, _ = c.env(clientcfg.CeilingEnv)
	key := o.Start + "\x00" + o.ConfigFile + "\x00" + map[bool]string{true: "1"}[o.NoConfig]
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfgKey == key && c.cfgLoaded {
		return c.cfg
	}
	c.cfg, c.cfgKey, c.cfgLoaded = clientcfg.Load(o), key, true
	return c.cfg
}

// startDir is where the project search starts: -C/--dir against the working directory. The
// config's own dir default cannot apply here (it lives in the file being found).
func (c *client) startDir(inv *args.Invocation) string {
	wd, err := c.getwd()
	if err != nil {
		wd = ""
	}
	if d, ok := inv.Value("dir"); ok && d != "" {
		if !filepath.IsAbs(d) {
			d = filepath.Join(wd, d)
		}
		return filepath.Clean(d)
	}
	return wd
}

// settings is every client setting's effective value for inv, with provenance.
func (c *client) settings(inv *args.Invocation) []clientcfg.Setting {
	return clientcfg.Resolve(c.configFor(inv), clientcfg.Lookup(c.env), flagLookup(inv))
}

// flagLookup answers clientcfg's question about a global option: its value, or "true" for a set
// flag.
func flagLookup(inv *args.Invocation) func(string) (string, bool) {
	return func(name string) (string, bool) {
		if v, ok := inv.Value(name); ok {
			return v, true
		}
		if inv.IsSet(name) {
			return "true", true
		}
		return "", false
	}
}

// setting is the effective value of one key.
func (c *client) setting(inv *args.Invocation, key string) clientcfg.Setting {
	for _, s := range c.settings(inv) {
		if s.Key.Name == key {
			return s
		}
	}
	return clientcfg.Setting{}
}

// boolSetting is a boolean key's effective value (an invalid value reads as its default, false).
func (c *client) boolSetting(inv *args.Invocation, key string) bool {
	s := c.setting(inv, key)
	if !s.Valid {
		return false
	}
	b, _ := clientcfg.ParseBool(s.Value.Raw)
	return b
}

// notifyPolicy is the effective notify setting.
func (c *client) notifyPolicy(inv *args.Invocation) clientcfg.Notify {
	n, _ := clientcfg.ParseNotify(c.setting(inv, "notify").Value.Raw)
	return n
}

// fileLayer is the file settings output.Decide reads below the environment.
func fileLayer(f clientcfg.Files) (output.Layer, string) {
	var l output.Layer
	b := func(key string) *bool {
		v, ok := f.Value(key)
		if !ok {
			return nil
		}
		x, ok := clientcfg.ParseBool(v.Raw)
		if !ok {
			return nil
		}
		return &x
	}
	l.NoAnsi, l.ForceAnsi, l.NoOsc, l.NoProgress = b("no-ansi"), b("force-ansi"), b("no-osc"), b("no-progress")
	if v, ok := f.Value("color"); ok {
		if col, ok := output.ParseColor(v.Raw); ok {
			l.Color = &col
		}
	}
	nerd := ""
	if v, ok := f.Value("nerd-font"); ok {
		nerd = strings.TrimSpace(v.Raw)
	}
	return l, nerd
}
