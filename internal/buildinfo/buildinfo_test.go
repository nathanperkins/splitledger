package buildinfo

import "testing"

func TestResolveFrom(t *testing.T) {
	cases := []struct {
		name        string
		version     string
		commit      string
		vcsRev      string
		vcsModified bool
		wantInfo    Info
		wantLabel   string
	}{
		{
			name:        "ldflags override VCS and shorten full SHA",
			version:     "v1.8.0",
			commit:      "483eed21796e07784f906879d08d24ec199605f4",
			vcsRev:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			vcsModified: true,
			wantInfo:    Info{Version: "v1.8.0", Commit: "483eed2"},
			wantLabel:   "v1.8.0 (483eed2)",
		},
		{
			name:      "preserves dirty suffix on explicit commit",
			commit:    "483EED21796E0778-dirty",
			wantInfo:  Info{Commit: "483eed2-dirty"},
			wantLabel: "483eed2-dirty",
		},
		{
			name:        "falls back to clean VCS revision",
			vcsRev:      "0123456789abcdef0123456789abcdef01234567",
			vcsModified: false,
			wantInfo:    Info{Commit: "0123456"},
			wantLabel:   "0123456",
		},
		{
			name:        "falls back to dirty VCS revision",
			vcsRev:      "0123456789abcdef0123456789abcdef01234567",
			vcsModified: true,
			wantInfo:    Info{Commit: "0123456-dirty"},
			wantLabel:   "0123456-dirty",
		},
		{
			name:      "version only",
			version:   "v2.0.0",
			wantInfo:  Info{Version: "v2.0.0"},
			wantLabel: "v2.0.0",
		},
		{
			name:      "duplicate version and commit collapses",
			version:   "483eed2",
			commit:    "483eed2",
			wantInfo:  Info{Version: "483eed2", Commit: "483eed2"},
			wantLabel: "483eed2",
		},
		{
			name:      "strips whitespace and control characters",
			version:   "  v1.2.3\n\t ",
			commit:    " abc1234\r\n",
			wantInfo:  Info{Version: "v1.2.3", Commit: "abc1234"},
			wantLabel: "v1.2.3 (abc1234)",
		},
		{
			name:      "empty metadata returns dev label",
			wantInfo:  Info{},
			wantLabel: "dev",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveFrom(tc.version, tc.commit, tc.vcsRev, tc.vcsModified)
			if got != tc.wantInfo {
				t.Fatalf("resolveFrom() = %+v, want %+v", got, tc.wantInfo)
			}
			if label := got.Label(); label != tc.wantLabel {
				t.Fatalf("Label() = %q, want %q", label, tc.wantLabel)
			}
		})
	}
}
