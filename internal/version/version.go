// Package version holds the build version, injected via -ldflags.
package version

// Version is set at build time with
// -ldflags "-X github.com/keyhole-mcp/keyhole/internal/version.Version=...".
var Version = "dev"
