package version

import "testing"

func TestFormatBuildVersion(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  string
		want string
	}{
		{"", ""},
		{"(devel)", ""},
		{"v0.0.0", ""},
		{"v1.0.0-alpha.6", "1.0.0-alpha.6"},
		{"v1.2.3", "1.2.3"},
		{"v1.2.3+dirty", "1.2.3+dirty"},
		{"v1.0.0-alpha.6.0.20261223192210-cfa4d292b0b5", "1.0.0-alpha.6+cfa4d29"},
		{"v1.0.0-alpha.6.0.20261223192210-cfa4d292b0b5+dirty", "1.0.0-alpha.6+cfa4d29.dirty"},
		{"v1.0.1-0.20261223192210-cfa4d292b0b5", "1.0.1+cfa4d29"},
		{"v0.0.0-20261223192210-cfa4d292b0b5", Version + "+cfa4d29"},
	}
	for _, tc := range cases {
		if got := formatBuildVersion(tc.raw); got != tc.want {
			t.Errorf("formatBuildVersion(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
