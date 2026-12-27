package pack

import (
	"context"
	"fmt"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/bundle"
	"jumpkick.build/jk/internal/cas"
)

// A marked tree's files are kept in bundles (internal/bundle): its record names each as
// "@tree/<output>/<number>", and their index as "@index/<output>".
const (
	recTree  = "@tree/"
	recIndex = "@index/"
)

// bundleName is the record name of bundle i of output name.
func bundleName(name string, i int) string { return fmt.Sprintf("%s%s/%05d", recTree, name, i) }

// layTree lays the tree r holds of output name down at root (bundle.Lay; at says where a file goes,
// a marker beside its place); begin is told what the tree holds before any of it is laid down, and
// laid how many files each bundle put there. On an error some of the tree is there.
func layTree(ctx context.Context, c *action.Cache, r *action.Record, name, root string, at func(p string) string, begin func(treeCount), laid func(files int)) error {
	out, ok := r.Outputs[recIndex+name]
	if !ok {
		return fmt.Errorf("%w: none", bundle.ErrBadIndex)
	}
	text, err := c.ReadBlob(out.Blob)
	if err != nil {
		return fmt.Errorf("index: %w", err)
	}
	bundles, err := bundle.Parse(text)
	if err != nil {
		return err
	}
	blobs := make([]cas.Digest, len(bundles))
	var n treeCount
	for i, b := range bundles {
		out, ok := r.Outputs[bundleName(name, i)]
		if !ok || !out.IsBlob() {
			return fmt.Errorf("%w: bundle %d is not in the record", bundle.ErrBadIndex, i)
		}
		blobs[i] = out.Blob
		n.add(treeCount{int64(len(b.Files)), b.Size})
	}
	begin(n)
	return bundle.Lay(ctx, c, blobs, bundles, root, at, laid)
}
