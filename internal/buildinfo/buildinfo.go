// Package buildinfo carries the identity of the sidecar build. The values are
// injected by scripts/build.ps1 through -ldflags so the panel can tell two
// sidecars apart (the P0 hazard: an old binary answering on a lower port).
package buildinfo

import (
	"runtime"
	"strconv"
	"time"
)

// Injected at link time; the defaults keep `go run` and `go test` working.
var (
	Version   = "0.2.0-go"
	Commit    = "dev"
	BuildTime = "0" // unix seconds, injected as a string (-X only sets strings)
	BuiltAt   = ""  // RFC3339 UTC build timestamp
)

// Unix returns the build time in unix seconds (0 when unknown).
func Unix() int64 {
	n, err := strconv.ParseInt(BuildTime, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// GoVersion returns the toolchain that produced this binary.
func GoVersion() string { return runtime.Version() }

// Now is the build-agnostic timestamp helper used by the frame data plane.
func Now() time.Time { return time.Now() }
