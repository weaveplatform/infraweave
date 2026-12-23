package version

import (
	"cmp"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ErrFormat refuses a module version number that is no semantic version,
// in Spacelift's words.
var ErrFormat = errors.New("could not parse module version: invalid semantic version")

// ErrBuildMetadata refuses a semantic version that carries build
// metadata, in Spacelift's words with infraweave's name.
var ErrBuildMetadata = errors.New("infraweave does not support build metadata in module versions")

// Number is a module version's number: a semantic version with an
// optional pre-release and no build metadata.
type Number struct {
	Major, Minor, Patch uint64
	Pre                 string
}

// Parse reads s as a module version's number. It drops one leading v,
// reads a missing minor or patch as 0 and drops leading zeros, so v0.1.1
// is 0.1.1, 0.2 is 0.2.0 and 01.2.3 is 1.2.3; it keeps a pre-release and
// refuses build metadata with ErrBuildMetadata and anything else that is
// no semantic version with ErrFormat.
//
// ref: Spacelift as observed, 2026-12-19
func Parse(s string) (Number, error) {
	s = strings.TrimPrefix(s, "v")
	core, build, hasBuild := strings.Cut(s, "+")
	n, err := parse(core)
	switch {
	case err != nil:
		return Number{}, err
	case hasBuild && build != "":
		return Number{}, ErrBuildMetadata
	case hasBuild:
		return Number{}, ErrFormat
	}
	return n, nil
}

// parse reads s, a number with no build metadata and no leading v.
func parse(s string) (Number, error) {
	release, pre, hasPre := strings.Cut(s, "-")
	if hasPre && !validPre(pre) {
		return Number{}, ErrFormat
	}
	parts := strings.Split(release, ".")
	if len(parts) > 3 {
		return Number{}, ErrFormat
	}
	var fields [3]uint64
	for i, p := range parts {
		if p == "" || strings.Trim(p, "0123456789") != "" {
			return Number{}, ErrFormat
		}
		v, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return Number{}, ErrFormat
		}
		fields[i] = v
	}
	return Number{Major: fields[0], Minor: fields[1], Patch: fields[2], Pre: pre}, nil
}

// validPre reports whether pre is a semantic version's pre-release: dot
// separated identifiers of ASCII letters, digits and hyphens, none empty.
func validPre(pre string) bool {
	for id := range strings.SplitSeq(pre, ".") {
		if id == "" {
			return false
		}
		for _, r := range id {
			if (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && r != '-' {
				return false
			}
		}
	}
	return true
}

// String is n as it is stored and answered: major.minor.patch, then the
// pre-release after a hyphen.
func (n Number) String() string {
	s := fmt.Sprintf("%d.%d.%d", n.Major, n.Minor, n.Patch)
	if n.Pre != "" {
		s += "-" + n.Pre
	}
	return s
}

// Compare orders n and o by semantic version precedence: negative when n
// is lower, zero when equal, positive when n is higher. A pre-release is
// lower than its release.
func (n Number) Compare(o Number) int {
	if c := cmp.Compare(n.Major, o.Major); c != 0 {
		return c
	}
	if c := cmp.Compare(n.Minor, o.Minor); c != 0 {
		return c
	}
	if c := cmp.Compare(n.Patch, o.Patch); c != 0 {
		return c
	}
	switch {
	case n.Pre == o.Pre:
		return 0
	case n.Pre == "":
		return 1
	case o.Pre == "":
		return -1
	}
	a, b := strings.Split(n.Pre, "."), strings.Split(o.Pre, ".")
	for i := range min(len(a), len(b)) {
		if c := comparePre(a[i], b[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(a), len(b))
}

// comparePre orders two pre-release identifiers: numeric ones by value,
// below every alphanumeric one, which order by their bytes.
func comparePre(a, b string) int {
	x, errA := strconv.ParseUint(a, 10, 64)
	y, errB := strconv.ParseUint(b, 10, 64)
	switch {
	case errA == nil && errB == nil:
		return cmp.Compare(x, y)
	case errA == nil:
		return -1
	case errB == nil:
		return 1
	}
	return strings.Compare(a, b)
}

// State is a module version's state.
type State string

// The states of a module version.
const (
	StatePending State = "PENDING"
	StateActive  State = "ACTIVE"
	StateFailed  State = "FAILED"
)

// Held is a version of a module as the number rule reads it: its ID,
// number, state and commit, and whether it is FAILED because its PARSE
// run did not finish.
type Held struct {
	ID          kernel.ULID
	Number      Number
	State       State
	Commit      string
	ParseFailed bool
}

// InUseError refuses a number a PENDING or ACTIVE version of the module
// carries; Held is that version.
type InUseError struct{ Held Held }

func (e *InUseError) Error() string {
	return fmt.Sprintf("version %q already exists", e.Held.Number)
}

// Free is nil when no PENDING or ACTIVE version of held carries n, and an
// *InUseError naming the one that does otherwise. A FAILED version's
// number is free unless its PARSE run did not finish, and no rule orders
// numbers: a skipped or a lower number is accepted.
//
// ref: Spacelift as observed, 2026-12-19; decision 0014 § "Module versions"
// ref: capture C361
func Free(held []Held, n Number) error {
	for _, h := range held {
		holds := h.State == StatePending || h.State == StateActive || h.ParseFailed
		if holds && h.Number.Compare(n) == 0 && h.Number.Pre == n.Pre {
			return &InUseError{Held: h}
		}
	}
	return nil
}

// ErrSegment refuses a registry protocol version segment that is no
// version number.
var ErrSegment = errors.New("invalid module version")

// ParseSegment reads a registry protocol download's version segment as
// Parse reads a number, and refuses one that is none with an error
// ErrSegment wraps, whose text is Spacelift's: invalid module version:
// followed by the quoted segment.
//
// ref: Spacelift as observed, 2026-12-19; report 15 § 9.3
func ParseSegment(s string) (Number, error) {
	n, err := Parse(s)
	if err != nil {
		return Number{}, fmt.Errorf("%w: %q", ErrSegment, s)
	}
	return n, nil
}
