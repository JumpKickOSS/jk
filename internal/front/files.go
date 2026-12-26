package front

import (
	"context"

	"jumpkick.build/jk/internal/httpapi"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/srctree"
)

// Files opens a workspace of the journal for the file viewer.
func (b *httpBackends) Files(_ context.Context, dir string) (*srctree.Tree, error) {
	if b.f.cfg.Pipeline == nil {
		return nil, &httpapi.Error{Code: httpapi.CodeUnsupported, Message: "this jkd keeps no history"}
	}
	return openRecorded(b.f.cfg.Pipeline.Journal(), dir)
}

// openRecorded opens dir when the journal holds a run in it as a workspace's root, and nothing
// else: neither a directory above or below one, nor a project nobody ran jk in.
func openRecorded(j *journal.Journal, dir string) (*srctree.Tree, error) {
	if len(j.List(journal.Filter{Workspace: dir, Limit: 1}).Runs) == 0 {
		return nil, &httpapi.Error{Code: httpapi.CodeUnknownJob, Message: dir + " is no workspace this jkd has a run of; name one as GET /api/history does"}
	}
	t, err := srctree.Open(dir)
	if err != nil {
		return nil, &httpapi.Error{Code: httpapi.CodeUnknownJob, Message: "the workspace " + dir + " cannot be opened; is it still there?"}
	}
	return t, nil
}
