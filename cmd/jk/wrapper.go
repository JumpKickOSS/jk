package main

import (
	"context"
	_ "embed"
	"os"
	"path/filepath"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/tui"
)

//go:embed wrapper/jk.sh
var wrapperSh []byte

//go:embed wrapper/jk.bat
var wrapperBat []byte

// jk wrapper writes ./jk and ./jk.bat into the workspace root (the directory given, else this
// one's workspace): scripts a checkout commits so that anyone can build it with ./jk, installing
// jk first when they have none.
func (c *client) wrapperCommand() *args.Command {
	return &args.Command{Name: "wrapper", Help: "Write ./jk and ./jk.bat: scripts that run (and if need be install) jk", Run: c.cmdWrapper}
}

// wrapperHint follows what jk wrapper wrote.
const wrapperHint = "commit them: ./jk runs jk, and installs it first where there is none"

func (c *client) cmdWrapper(_ context.Context, inv *args.Invocation) int {
	con := c.console(c.decide(inv, false))
	defer con.Close()
	dir, err := c.jobDir(inv)
	if err != nil {
		return c.fail(con, "Wrapper", err.Error())
	}
	for d := dir; ; {
		if _, err := os.Stat(filepath.Join(d, "jk.toml")); err == nil {
			dir = d
		}
		up := filepath.Dir(d)
		if up == d {
			break
		}
		d = up
	}
	for _, f := range []struct {
		name string
		data []byte
		mode os.FileMode
	}{{"jk", wrapperSh, 0o755}, {"jk.bat", wrapperBat, 0o644}} {
		p := filepath.Join(dir, f.name)
		if err := os.WriteFile(p, f.data, f.mode); err != nil {
			return c.fail(con, "Wrapper", err.Error())
		}
		_ = os.Chmod(p, f.mode)
	}
	msg := "Wrote jk and jk.bat"
	if wd, err := c.getwd(); err == nil && relWithin(wd, dir) != "." {
		msg += " in " + relWithin(wd, dir)
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Wrapper", msg))
	con.Hint(wrapperHint)
	return tui.ExitOK
}
