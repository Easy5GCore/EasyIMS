package corelink

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/db"
	"github.com/paulmataruso/easyims/internal/devices"
	"github.com/paulmataruso/easyims/internal/ims"
)

func TestReportsFrom(t *testing.T) {
	seen := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	list := []devices.Device{
		{Identity: "15551110001", Info: devices.Parse("iOS/27.3 (24A100) iPhone"), IMEITAC: "35027005", LastSeen: seen, Registered: true},
		{Identity: "001010000000001", Info: devices.Parse("Old UA"), LastSeen: seen.Add(-time.Hour)}, // same IMSI, older: dropped
		{Identity: "001010000000002", Info: devices.Parse("Google_Pixel7_Android 17_CP4A.261205.008.B2"), LastSeen: seen},
		{Identity: "15559990000", Info: devices.Parse("Linphone/5.2.0"), LastSeen: seen}, // no subscriber
	}
	imsi := map[string]string{"15551110001": "001010000000001", "001010000000001": "001010000000001", "001010000000002": "001010000000002"}
	got := ReportsFrom(list, func(id string) string { return imsi[id] })
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	if g := got[0]; g.IMSI != "001010000000001" || g.Name != "iPhone · iOS 27.3" || g.ModelName != "iPhone" || g.TAC != "35027005" || !g.Registered || !g.Recognised {
		t.Errorf("%+v", g)
	}
	if g := got[1]; g.Name != "Google Pixel 7 · Android 17" || g.ModelName != "Google Pixel 7" || g.OS != "Android 17" || g.TAC != "" {
		t.Errorf("%+v", g)
	}
	b, _ := json.Marshal(got[0])
	for _, k := range []string{`"imsi"`, `"name"`, `"model_name"`, `"tac"`, `"last_seen"`, `"recognised"`, `"registered"`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("%s missing in %s", k, b)
		}
	}
}

func TestSendDevicesOnlyWhenChanged(t *testing.T) {
	var calls int
	var last struct {
		Devices []DeviceReport `json:"devices"`
	}
	status := 200
	c, _ := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/link/devices" || r.Method != http.MethodPost {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		calls++
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &last)
		w.WriteHeader(status)
		if status != 200 {
			_, _ = w.Write([]byte(`{"status":404,"detail":"not found"}`))
		}
	})
	rep := []DeviceReport{{IMSI: "001010000000001", Name: "iPhone · iOS 27.3", ModelName: "iPhone", Recognised: true}}
	s := &Service{log: slog.New(slog.DiscardHandler)}
	s.Devices = func(context.Context) ([]DeviceReport, error) { return rep, nil }
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()

	s.sendDevices(ctx, c, "l1", t0)
	s.sendDevices(ctx, c, "l1", t0.Add(time.Minute)) // unchanged
	if calls != 1 || len(last.Devices) != 1 {
		t.Fatalf("calls %d", calls)
	}
	// Only last_seen / registered moved: still unchanged.
	rep = []DeviceReport{{IMSI: "001010000000001", Name: "iPhone · iOS 27.3", ModelName: "iPhone", Recognised: true, Registered: true, LastSeen: t0}}
	s.sendDevices(ctx, c, "l1", t0.Add(2*time.Minute))
	if calls != 1 {
		t.Errorf("a refreshed last_seen was sent: %d", calls)
	}
	// A new name is sent at once; an unchanged one again after resendEvery.
	rep[0].Name = "iPhone · iOS 27.4"
	s.sendDevices(ctx, c, "l1", t0.Add(3*time.Minute))
	if calls != 2 || last.Devices[0].Name != "iPhone · iOS 27.4" {
		t.Errorf("calls %d %+v", calls, last.Devices)
	}
	s.sendDevices(ctx, c, "l1", t0.Add(3*time.Minute+resendEvery))
	if calls != 3 {
		t.Errorf("resend: %d", calls)
	}
	// Another core: sent again.
	s.sendDevices(ctx, c, "l2", t0.Add(3*time.Minute+resendEvery+time.Second))
	if calls != 4 {
		t.Errorf("new link: %d", calls)
	}
	// Nothing to report: nothing sent.
	rep = nil
	s.sendDevices(ctx, c, "l2", t0.Add(time.Hour))
	if calls != 4 {
		t.Errorf("empty list sent: %d", calls)
	}
}

func TestSendDevicesLeavesACoreWithoutTheCallAlone(t *testing.T) {
	var calls int
	c, _ := testServer(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"status":404,"detail":"not found"}`))
	})
	s := &Service{log: slog.New(slog.DiscardHandler)}
	s.Devices = func(context.Context) ([]DeviceReport, error) {
		return []DeviceReport{{IMSI: "001010000000001", Name: "x"}}, nil
	}
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	s.sendDevices(ctx, c, "l1", t0)
	s.sendDevices(ctx, c, "l1", t0.Add(5*time.Minute))
	if calls != 1 {
		t.Fatalf("an older core was asked again: %d", calls)
	}
	s.sendDevices(ctx, c, "l1", t0.Add(unsupportedFor+time.Second))
	if calls != 2 {
		t.Errorf("not retried after the pause: %d", calls)
	}
	// No hook, no call.
	(&Service{}).sendDevices(ctx, c, "l1", t0)
	if calls != 2 {
		t.Error("no hook must send nothing")
	}
}

// TestDevicesKeepTACInDB runs against a MariaDB named by EASYIMS_TEST_DB: the
// IMEI TAC of a REGISTER is stored with the device and survives a refresh
// that carries none, but not a change of phone.
func TestDevicesKeepTACInDB(t *testing.T) {
	spec := os.Getenv("EASYIMS_TEST_DB")
	if spec == "" {
		t.Skip("EASYIMS_TEST_DB not set")
	}
	cred, rest, _ := strings.Cut(spec, "@")
	user, pass, _ := strings.Cut(cred, ":")
	addr, name, _ := strings.Cut(rest, "/")
	ctx := context.Background()
	d, err := db.Open(ctx, appconfig.Database{User: user, Password: pass, Address: addr, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	_, _ = d.ExecContext(ctx, `DELETE FROM ue_devices`)
	svc := devices.New(d, slog.New(slog.DiscardHandler))
	state := func(ua, tac string) *ims.AccessState {
		return &ims.AccessState{Available: true, UEs: []ims.UEAccess{{IMPU: "sip:001010000000001@ims.example.net", UserAgent: ua, IMEITAC: tac}}}
	}
	now := time.Now()
	iphone := "iOS/27.3 (24A100) iPhone"
	for i, c := range []struct{ ua, tac, want string }{
		{iphone, "35027005", "35027005"},
		{iphone, "", "35027005"},                  // a refresh without +sip.instance keeps it
		{"Google_Pixel7_Android 17_CP4A", "", ""}, // another phone: the old TAC is not the new phone's
		{"Google_Pixel7_Android 17_CP4A", "35999999", "35999999"},
	} {
		if err := svc.Observe(ctx, state(c.ua, c.tac), now.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		list, err := svc.List(ctx, nil)
		if err != nil || len(list) != 1 || list[0].IMEITAC != c.want {
			t.Fatalf("step %d: %+v %v", i, list, err)
		}
	}
}
