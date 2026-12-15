package configengine

import (
	"errors"
	"fmt"
	"testing"
)

func TestNotText(t *testing.T) {
	agentErr := fmt.Errorf("agent: %w", errors.New("/etc/asterisk/minivm.conf: not a UTF-8 text file: invalid request"))
	if !notText(agentErr) {
		t.Fatal("the agent's non-text refusal must be recognised")
	}
	for _, err := range []error{nil, errors.New("database is closed"), errors.New("permission denied")} {
		if notText(err) {
			t.Fatalf("%v must not count as a non-text file", err)
		}
	}
}
