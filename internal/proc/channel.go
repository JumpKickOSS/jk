package proc

import (
	"io"
	"os"
	"os/exec"
)

// Channel is a connection between this process and one child, apart from the child's standard
// streams: a pipe each way, that the child opens by the names of [Channel.Names]. What the child, or
// a library or a process of its own, prints to its standard output or reads from its standard input
// touches neither. Give it to the child by Spec.Channel and tell the child the names.
//
// On Unix the pipes are the child's descriptors 3 and 4, which a runtime that starts processes
// closes in them; on Windows, where a child is not given handles it can open by number, they are named
// pipes with an unguessable name that only this user can open, once.
//
// Read ends with io.EOF once the child is gone (or closed its end). Write and Read are safe to call
// at once, and Close ends both.
type Channel struct {
	r, w end
	// in and out are the names the child opens to read and to write.
	in, out string
	// files are the child's ends, given to it as it starts and closed here after.
	files []*os.File
}

// end is this process's end of one pipe.
type end interface {
	io.ReadWriteCloser
	// childEnded says the child is gone: an end it never opened has no other side to wait for.
	childEnded()
}

// Names are the files the child opens: in to read what is written here, out to write what is read here.
func (c *Channel) Names() (in, out string) { return c.in, c.out }

func (c *Channel) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c *Channel) Write(p []byte) (int, error) { return c.w.Write(p) }

// Close closes this process's ends.
func (c *Channel) Close() error {
	c.started()
	err := c.w.Close()
	if rerr := c.r.Close(); err == nil {
		err = rerr
	}
	return err
}

func (c *Channel) attach(cmd *exec.Cmd) { cmd.ExtraFiles = append(cmd.ExtraFiles, c.files...) }

// started closes the child's ends here: it holds its own, or will never run.
func (c *Channel) started() {
	for _, f := range c.files {
		f.Close()
	}
	c.files = nil
}

func (c *Channel) childEnded() {
	c.r.childEnded()
	c.w.childEnded()
}
