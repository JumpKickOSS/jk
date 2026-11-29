package sched

import (
	"cmp"
	"slices"
)

// Stage is the category of an action. The vocabulary is open: a pack may name a stage this package
// has never heard of, and it sorts after the known ones.
type Stage string

// Known stages, in the order a build passes through them.
const (
	StageResolve  Stage = "resolve"
	StageGenerate Stage = "generate"
	StageCompile  Stage = "compile"
	StageProcess  Stage = "process"
	StageTest     Stage = "test"
	StagePackage  Stage = "package"
	StageVerify   Stage = "verify"
	StagePublish  Stage = "publish"
)

// StageOrder ranks stages. Stages it does not list rank after every listed one, by name.
type StageOrder []Stage

// DefaultStageOrder is the order of the known stages.
var DefaultStageOrder = StageOrder{StageResolve, StageGenerate, StageCompile, StageProcess, StageTest, StagePackage, StageVerify, StagePublish}

// Rank is s's position; len(o) for a stage o does not list.
func (o StageOrder) Rank(s Stage) int {
	if i := slices.Index(o, s); i >= 0 {
		return i
	}
	return len(o)
}

// Compare orders a before b by rank, then by name.
func (o StageOrder) Compare(a, b Stage) int {
	if c := cmp.Compare(o.Rank(a), o.Rank(b)); c != 0 {
		return c
	}
	return cmp.Compare(a, b)
}
