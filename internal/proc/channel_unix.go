//go:build !windows

package proc

import "os"

// fileEnd is an end of a pipe that is open from the start.
type fileEnd struct{ *os.File }

func (fileEnd) childEnded() {}

// NewChannel makes a channel for one child.
func NewChannel() (*Channel, error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	// ExtraFiles start at the child's descriptor 3.
	return &Channel{r: fileEnd{outR}, w: fileEnd{inW}, in: "/dev/fd/3", out: "/dev/fd/4", files: []*os.File{inR, outW}}, nil
}
