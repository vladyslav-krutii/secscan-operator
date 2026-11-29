package version

import "testing"

func TestString(t *testing.T) {
	// Save and restore the package variables so this test cannot leak state
	// into other tests in the same package.
	oldVersion, oldCommit := Version, Commit
	t.Cleanup(func() { Version, Commit = oldVersion, oldCommit })

	tests := []struct {
		name    string
		version string
		commit  string
		want    string
	}{
		{name: "defaults", version: "dev", commit: "none", want: "dev (none)"},
		{name: "release", version: "v0.1.0", commit: "abc1234", want: "v0.1.0 (abc1234)"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			Version, Commit = tt.version, tt.commit
			if got := String(); got != tt.want {
				t.Errorf("String() = %q, want %q", got, tt.want)
			}
		})
	}
}
