package version

import (
	"runtime"
	"runtime/debug"
	"testing"
)

func TestInfo_Human(t *testing.T) {
	cases := []struct {
		name string
		in   Info
		want string
	}{
		{
			name: "version only",
			in:   Info{Version: "dev", Go: "go1.25"},
			want: "dev go1.25",
		},
		{
			name: "commit, no date",
			in:   Info{Version: "dev", Commit: "abc123", Go: "go1.25"},
			want: "dev (abc123) go1.25",
		},
		{
			name: "commit exactly 12 chars is not truncated",
			in:   Info{Version: "v1.2.3", Commit: "abcdef012345", Go: "go1.25"},
			want: "v1.2.3 (abcdef012345) go1.25",
		},
		{
			name: "commit longer than 12 chars is truncated to 12",
			in:   Info{Version: "v1.2.3", Commit: "0123456789abcdef", Go: "go1.25"},
			want: "v1.2.3 (0123456789ab) go1.25",
		},
		{
			name: "commit and date",
			in:   Info{Version: "v1.2.3", Commit: "abcdef012345", Date: "2026-01-01", Go: "go1.25"},
			want: "v1.2.3 (abcdef012345, 2026-01-01) go1.25",
		},
		{
			name: "date only, no commit",
			in:   Info{Version: "v1.2.3", Date: "2026-01-01", Go: "go1.25"},
			want: "v1.2.3 (2026-01-01) go1.25",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.in.Human(); got != c.want {
				t.Fatalf("Human() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestGet_LinkerValuesWinOverVCS(t *testing.T) {
	restore(t)
	Version, Commit, Date = "v9.9.9", "deadbeefcafef00d", "2030-12-31T00:00:00Z"
	got := Get()
	if got.Version != "v9.9.9" || got.Commit != "deadbeefcafef00d" || got.Date != "2030-12-31T00:00:00Z" {
		t.Fatalf("injected build identity must win verbatim: %+v", got)
	}
	if got.Go != runtime.Version() {
		t.Fatalf("Go = %q, want %q", got.Go, runtime.Version())
	}
}

// Whether a test binary carries VCS stamps depends on the toolchain, so this
// cannot assert the commit or the date.
func TestGet_DefaultsReportGoAndDoNotPanic(t *testing.T) {
	restore(t)
	Version, Commit, Date = "dev", "", ""
	got := Get()
	if got.Version != "dev" {
		t.Fatalf("Version should stay %q, got %q", "dev", got.Version)
	}
	if got.Go == "" {
		t.Fatalf("Go must always be populated: %+v", got)
	}
}

// The build infos have the shapes that go1.27.5 embeds, as `go version -m` prints
// them.
func TestResolve_FromBuildInfo(t *testing.T) {
	const (
		commit = "b915507378a36b783b397df89e0f9d6701e8838d"
		date   = "2026-12-28T12:32:29Z"
		pseudo = "v2.0.0-20261228123229-b915507378a3"
	)
	stamps := []debug.BuildSetting{
		{Key: "vcs", Value: "git"},
		{Key: "vcs.revision", Value: commit},
		{Key: "vcs.time", Value: date},
	}
	source := Info{Version: "dev", Go: "go1.27.5"}
	released := Info{Version: "1.2.3", Commit: "deadbeef", Date: "2030-12-31T00:00:00Z", Go: "go1.27.5"}
	nix := Info{Version: "dev", Commit: "b915507", Go: "go1.27.5"}
	cases := []struct {
		name     string
		in       Info
		main     string
		settings []debug.BuildSetting
		want     Info
	}{
		{"go install of a tag", source, "v2.0.0", nil, Info{Version: "v2.0.0", Go: "go1.27.5"}},
		{"go install of an untagged commit", source, pseudo, nil, Info{Version: pseudo, Go: "go1.27.5"}},
		{"checkout", source, pseudo, stamps, Info{Version: "dev", Commit: commit, Date: date, Go: "go1.27.5"}},
		{"modified checkout", source, pseudo + "+dirty", stamps, Info{Version: "dev", Commit: commit, Date: date, Go: "go1.27.5"}},
		{"directory without VCS stamps", source, "(devel)", nil, source},
		{"no module version", source, "", nil, source},
		{"nix build, which sets the commit alone", nix, "(devel)", nil, nix},
		{"linker values win", released, "v1.0.0", stamps, released},
		{"linker values win without VCS stamps", released, "v1.0.0", nil, released},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bi := &debug.BuildInfo{Main: debug.Module{Version: c.main}, Settings: c.settings}
			if got := resolve(c.in, bi); got != c.want {
				t.Errorf("resolve() = %+v, want %+v", got, c.want)
			}
		})
	}
}

func restore(t *testing.T) {
	t.Helper()
	v, c, d := Version, Commit, Date
	t.Cleanup(func() { Version, Commit, Date = v, c, d })
}
