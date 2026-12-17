package api

import (
	"slices"
	"testing"

	"github.com/paulmataruso/easyims/internal/callrecords"
	"github.com/paulmataruso/easyims/internal/devices"
)

func TestDevicesForRecordsOnlyNamedNumbers(t *testing.T) {
	all := []devices.Device{{Identity: "15551110001"}, {Identity: "15551110002"}, {Identity: "15551110003"}, {Identity: "15551110004"}}
	recs := []callrecords.CallRecord{{From: "15551110001", To: "+15551110002"}, {From: "x", To: "y", ForwardedTo: "sip:15551110003@ims.example"}}
	got := devicesForRecords(all, recs, nil)
	if len(got) != 3 {
		t.Fatalf("got %d devices: %+v", len(got), got)
	}
	for _, d := range got {
		if d.Identity == "15551110004" {
			t.Fatal("a number no record names must not be returned")
		}
	}
	if len(devicesForRecords(all, nil, nil)) != 0 {
		t.Fatal("no records, no devices")
	}
}

func TestDevicesForRecordsFindsIMSIRegisteredDevice(t *testing.T) {
	const imsi = "001010000000001"
	all := []devices.Device{{Identity: imsi}, {Identity: "001010000000002"}}
	imsiOf := func(n string) string {
		if n == "15551110001" {
			return imsi
		}
		return "" // no subscriber
	}
	recs := []callrecords.CallRecord{{From: "15551110001", To: "15559990000"}}
	got := devicesForRecords(all, recs, imsiOf)
	if len(got) != 1 || got[0].Identity != imsi || !slices.Equal(got[0].Numbers, []string{"15551110001"}) {
		t.Fatalf("want the IMSI's device matched for the MSISDN: %+v", got)
	}
	// A number without a subscriber matches nothing; the other IMSI's device
	// is not on the page and must not leak.
	got = devicesForRecords(all, []callrecords.CallRecord{{From: "15559990000", To: "15559990001"}}, imsiOf)
	if len(got) != 0 {
		t.Fatalf("leak: %+v", got)
	}
}
