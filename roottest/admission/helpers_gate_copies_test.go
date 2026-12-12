package admission_test

// Copies of declarations from test files outside this package.
// Each entry names its source file in a "// from" comment.

import (
	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
)

// from internal/engine/incremental_invariant_gate_test.go
// incrGateErrReuseActive reports whether lang's certificate enables ErrReuse
// (D8 error-tree split). All Parser parses route through internal/ccore.
func incrGateErrReuseActive(lang *gts.Language, incr *gts.Tree) bool {
	if lang == nil || incr == nil {
		return false
	}
	sha, ok := lang.GrammarBlobSHA256()
	if !ok {
		return false
	}
	cert, hasCert := certified.Blobs[sha]
	return hasCert && cert.Modes&certified.ErrReuse != 0
}

// from internal/engine/incremental_invariant_gate_test.go
func incrGateAllowD8ErrorSplit(
	errReuse bool,
	oldErr, freshErr, incrHasErrorNode, incrHasError bool,
	incrFullSpan, incrErrorRootWithoutHasError bool,
) bool {
	if !errReuse {
		return false
	}
	incrErr := incrHasErrorNode || incrHasError
	if !oldErr && !freshErr && !incrErr {
		return false
	}
	if incrHasErrorNode && !incrHasError {
		return false
	}
	if !incrFullSpan || incrErrorRootWithoutHasError {
		return false
	}
	return true
}

// from internal/engine/incremental_invariant_gate_test.go
// incrGateTreeStats walks the tree counting IsError()/IsMissing() nodes.
// Deliberately does NOT use Node.HasError(): the root-cause investigation
// behind this gate found HasError() unreliable as a cleanliness signal.
func incrGateTreeStats(n *gts.Node) (errN, missN int) {
	if n == nil {
		return
	}
	if n.IsError() {
		errN++
	}
	if n.IsMissing() {
		missN++
	}
	for i := 0; i < n.ChildCount(); i++ {
		e, m := incrGateTreeStats(n.Child(i))
		errN += e
		missN += m
	}
	return
}
