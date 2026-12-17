package api

import (
	"testing"

	"github.com/paulmataruso/easyims/internal/callrecords"
	"github.com/paulmataruso/easyims/internal/devices"
)

func TestDevicesForRecordsOnlyNamedNumbers(t *testing.T) {
	all := []devices.Device{{Identity: "15551110001"}, {Identity: "15551110002"}, {Identity: "15551110003"}, {Identity: "15551110004"}}
	recs := []callrecords.CallRecord{{From: "15551110001", To: "+15551110002"}, {From: "x", To: "y", ForwardedTo: "sip:15551110003@ims.example"}}
	got := devicesForRecords(all, recs)
	if len(got) != 3 {
		t.Fatalf("got %d devices: %+v", len(got), got)
	}
	for _, d := range got {
		if d.Identity == "15551110004" {
			t.Fatal("a number no record names must not be returned")
		}
	}
	if len(devicesForRecords(all, nil)) != 0 {
		t.Fatal("no records, no devices")
	}
}
