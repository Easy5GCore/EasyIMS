// Package version holds build metadata injected with -ldflags.
package version

// Set at build time:
//
//	-ldflags "-X github.com/paulmataruso/easyims/internal/version.Version=v0.1.0
//	          -X github.com/paulmataruso/easyims/internal/version.Commit=abc123"
var (
	Version = "dev"
	Commit  = "unknown"
)
