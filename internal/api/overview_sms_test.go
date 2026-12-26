package api

import (
	"errors"
	"testing"

	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/sms"
)

func TestSMSOverviewFrom(t *testing.T) {
	got := smsOverviewFrom(&sms.SMSCStatus{Registered: 3, Waiting: 2, Delivered: 10, Failed: 1, Expired: 2}, nil)
	if want := (&ims.SMSOverview{Available: true, Registered: 3, Queued: 2, Delivered: 10, Failed: 3}); *got != *want {
		t.Fatalf("got %+v", got)
	}
	for _, g := range []*ims.SMSOverview{smsOverviewFrom(nil, errors.New("down")), smsOverviewFrom(nil, nil)} {
		if g.Available || g.Reason == "" {
			t.Fatalf("unavailable: %+v", g)
		}
	}
}
