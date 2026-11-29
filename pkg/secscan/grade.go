package secscan

import (
	"fmt"
	"strings"
)

// Grade is a SecScan letter grade: A (best) to F (worst).
// See SecScan docs/GRADING.md: A >= 90, B >= 75, C >= 60, D >= 40, else F.
type Grade string

// The grades SecScan can return.
const (
	GradeA Grade = "A"
	GradeB Grade = "B"
	GradeC Grade = "C"
	GradeD Grade = "D"
	GradeF Grade = "F"
)

// rank orders grades so they can be compared; a higher number is better.
var rank = map[Grade]int{GradeA: 5, GradeB: 4, GradeC: 3, GradeD: 2, GradeF: 1}

// ParseGrade turns user input such as "b" into a Grade.
func ParseGrade(s string) (Grade, error) {
	g := Grade(strings.ToUpper(strings.TrimSpace(s)))
	if _, ok := rank[g]; !ok {
		return "", fmt.Errorf("invalid grade %q: want one of A, B, C, D, F", s)
	}
	return g, nil
}

// Valid reports whether g is one of A, B, C, D, F.
func (g Grade) Valid() bool {
	_, ok := rank[g]
	return ok
}

// AtLeast reports whether g is as good as or better than minimum.
// An unknown grade is never "at least" anything: fail closed.
func (g Grade) AtLeast(minimum Grade) bool {
	if !g.Valid() || !minimum.Valid() {
		return false
	}
	return rank[g] >= rank[minimum]
}
