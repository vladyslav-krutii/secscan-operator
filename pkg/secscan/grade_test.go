package secscan

import "testing"

func TestParseGrade(t *testing.T) {
	for in, want := range map[string]Grade{"A": GradeA, "b": GradeB, " c ": GradeC, "F": GradeF} {
		got, err := ParseGrade(in)
		if err != nil || got != want {
			t.Errorf("ParseGrade(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "E", "A+", "AB"} {
		if _, err := ParseGrade(bad); err == nil {
			t.Errorf("ParseGrade(%q): want error", bad)
		}
	}
}

func TestGradeAtLeast(t *testing.T) {
	tests := []struct {
		grade, minimum Grade
		want           bool
	}{
		{GradeA, GradeB, true},
		{GradeB, GradeB, true},
		{GradeC, GradeB, false},
		{GradeF, GradeA, false},
		{"Z", GradeF, false}, // unknown grade fails closed
		{GradeA, "Z", false},
	}
	for _, tt := range tests {
		if got := tt.grade.AtLeast(tt.minimum); got != tt.want {
			t.Errorf("%q.AtLeast(%q) = %v, want %v", tt.grade, tt.minimum, got, tt.want)
		}
	}
}
