// Package graph is the language-neutral code graph: symbol ids, spans, grades,
// the per-file fragment an extractor emits (JSON and binary forms), the
// extractor SPI, the linker that merges fragments and resolves their mentions,
// the immutable query store and its binary snapshot, and answer budgets.
//
// Nodes are symbols (SCIP-shaped ids, see [Symbol]), file-scoped local
// symbols ([LocalNodeID]), files ("file:<path>") and anchors ("<kind>:<key>",
// see [AnchorID]). Edges carry a relation from an open vocabulary and a
// [Grade]; positions are [Span]s in 1-based lines and 1-based UTF-8 byte
// columns. Facts come in two tiers ([Tier]); for a file the exact tier
// supersedes the syntactic one ([Linker]).
//
// The [Linker] holds its facts as interned string ids and, given a [Loader],
// keeps no fragment: the content-addressed cache holds them (in the binary
// form, [Fragment.MarshalBinary]). [Linker.Graph] returns the last full graph
// with the files changed since laid over it, so an edit costs about its own
// files; a background compaction folds the overlay into a new base.
//
// Sub-packages: query answers the tools' questions (usages, find, outline,
// anchors, impact) with honest completeness; extract/ids is the symbol-id
// scheme the language extractors share; extract/syntactic is the tree-sitter
// syntactic tier; extract/envconfig reads configuration and environment
// anchors.
//
// fragment.schema.json is the JSON form's schema and the source of the
// protocol's graph-fragment.schema.json ([FragmentSchema]).
package graph
