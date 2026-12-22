package corelink

import (
	"testing"

	"github.com/paulmataruso/easyims/internal/version"
)

func TestHeartbeatStatusCarriesVersion(t *testing.T) {
	old := version.Version
	defer func() { version.Version = old }()
	version.Version = "1.2.3"
	st := heartbeatStatus()
	if st["version"] != "1.2.3" || st["mode"] != "subscribers_only" {
		t.Fatalf("status %v", st)
	}
}
