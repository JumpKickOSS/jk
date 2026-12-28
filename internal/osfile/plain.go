package osfile

import (
	"errors"
	"io/fs"
	"os"
	"strings"
)

// Plain is err as a person reads it: a file that one of the calls os.RemoveAll and an os.Root make
// (unlinkat, openat, mkdirat…) names comes with what the system said of it, without the call's name:
// "unlinkat a.jar: …" is "a.jar: …". It wraps err.
func Plain(err error) error {
	if err == nil {
		return nil
	}
	text := err.Error()
	plain := text
	eachError(err, func(e error) {
		if pe, ok := e.(*fs.PathError); ok && relativeCall(pe.Op) {
			plain = strings.ReplaceAll(plain, pe.Error(), pe.Path+": "+pe.Err.Error())
		}
	})
	if plain == text {
		return err
	}
	return &saidError{plain, err}
}

// Refused is err, met in moving or removing the file path, as path and what the system said: a
// rename's error names two files, and only its caller knows which of them a person has to look at.
// It wraps err.
func Refused(path string, err error) error {
	if err == nil {
		return nil
	}
	why := err
	var pe *fs.PathError
	var le *os.LinkError
	if errors.As(err, &pe) {
		why = pe.Err
	} else if errors.As(err, &le) {
		why = le.Err
	}
	return &saidError{path + ": " + why.Error(), err}
}

// relativeCall reports whether op is a call that takes a directory's handle.
func relativeCall(op string) bool {
	return strings.HasSuffix(op, "at") && op != "stat" && op != "lstat" && op != "fstat"
}

// eachError calls f with err and every error it wraps.
func eachError(err error, f func(error)) {
	if err == nil {
		return
	}
	f(err)
	switch w := err.(type) {
	case interface{ Unwrap() error }:
		eachError(w.Unwrap(), f)
	case interface{ Unwrap() []error }:
		for _, e := range w.Unwrap() {
			eachError(e, f)
		}
	}
}

// saidError is err in other words.
type saidError struct {
	text string
	err  error
}

func (e *saidError) Error() string { return e.text }
func (e *saidError) Unwrap() error { return e.err }
