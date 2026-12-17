package api

import (
	"testing"

	"github.com/paulmataruso/easyims/internal/testphone"
)

func TestTestPhoneCallDetailsMasksNumber(t *testing.T) {
	d := testPhoneCallDetails(testphone.TestPhoneCallRequest{Line: "a", Target: "sip:+15551234567@ims.example", DurationS: 5})
	if got := d["target"]; got != "sip:+…4567@ims.example" {
		t.Fatalf("target = %v", got)
	}
}
