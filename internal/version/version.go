// Package version carries pare's build identity. Version/Commit/Date are
// injected at release time via -ldflags "-X .../internal/version.Version=..."
// (see .goreleaser.yaml). A plain `go build` has no linker flags, so Get falls
// back to the VCS stamps Go embeds: a source build still names its commit.
package version

import (
	"runtime"
	"runtime/debug"
	"strings"
)

// Set only by the linker. A value written here would go stale.
var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

// Info's JSON form is the output of `pare version --json`.
type Info struct {
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	Date    string `json:"date,omitempty"`
	Go      string `json:"go"`
}

func Get() Info {
	info := Info{Version: Version, Commit: Commit, Date: Date, Go: runtime.Version()}
	if info.Commit == "" || info.Date == "" {
		if bi, ok := debug.ReadBuildInfo(); ok {
			for _, s := range bi.Settings {
				switch s.Key {
				case "vcs.revision":
					if info.Commit == "" {
						info.Commit = s.Value
					}
				case "vcs.time":
					if info.Date == "" {
						info.Date = s.Value
					}
				}
			}
		}
	}
	return info
}

func (i Info) Human() string {
	var b strings.Builder
	b.WriteString(i.Version)
	if i.Commit != "" {
		c := i.Commit
		if len(c) > 12 {
			c = c[:12]
		}
		b.WriteString(" (" + c)
		if i.Date != "" {
			b.WriteString(", " + i.Date)
		}
		b.WriteString(")")
	} else if i.Date != "" {
		b.WriteString(" (" + i.Date + ")")
	}
	b.WriteString(" " + i.Go)
	return b.String()
}
