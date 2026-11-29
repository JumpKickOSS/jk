package main

import (
	"os"
	"path/filepath"
	"strings"

	"jumpkick.build/jk/cmd/jk/internal/clientcfg"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
)

// jkHome is the jk home: the client's override (tests), else $JK_HOME, else ~/.jk.
func (c *client) jkHome() string {
	if c.homeDir != "" {
		return c.homeDir
	}
	if v, ok := c.env("JK_HOME"); ok && v != "" {
		return v
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return filepath.Join(h, ".jk")
	}
	return ".jk"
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
