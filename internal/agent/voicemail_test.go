package agent

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func vmMsg(t *testing.T, box, folder, id string, at time.Time, flag string) {
	t.Helper()
	d := filepath.Join(vmSpool, box, folder)
	if err := os.MkdirAll(d, 0o750); err != nil {
		t.Fatal(err)
	}
	txt := ";\n; Message Information file\n;\n[message]\norigmailbox=" + box + "\ncallerid=\"Someone\" <15125550199>\norigtime=" +
		strconv.FormatInt(at.Unix(), 10) + "\nmsg_id=" + id + "-1\nflag=" + flag + "\nduration=7\n"
	if err := os.WriteFile(filepath.Join(d, id+".txt"), []byte(txt), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, id+".wav16"), []byte("RIFF....WAVE"), 0o640); err != nil {
		t.Fatal(err)
	}
}

func TestVoicemailSpool(t *testing.T) {
	old := vmSpool
	vmSpool = t.TempDir()
	defer func() { vmSpool = old }()
	now := time.Now()
	vmMsg(t, "15125550100", "INBOX", "msg0000", now.Add(-time.Hour), "")
	vmMsg(t, "15125550100", "Urgent", "msg0000", now.Add(-2*time.Hour), "Urgent")
	vmMsg(t, "15125550100", "Old", "msg0000", now.Add(-40*24*time.Hour), "")
	vmMsg(t, "15125550100", "Old", "msg0001", now.Add(-24*time.Hour), "")
	if err := os.WriteFile(filepath.Join(vmSpool, "15125550100", "unavail.wav16"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	// A link the asterisk user planted is never followed.
	if err := os.Symlink("/etc/passwd", filepath.Join(vmSpool, "15125550100", "INBOX", "msg0009.txt")); err != nil {
		t.Fatal(err)
	}

	b := vmList("15125550100")
	if !b.Exists || len(b.Messages) != 4 || b.Counts.New != 1 || b.Counts.Old != 2 || b.Counts.Urgent != 1 {
		t.Fatalf("%+v", b)
	}
	if m := b.Messages[0]; m.Folder != "INBOX" || m.Duration != 7 || m.CallerID != `"Someone" <15125550199>` || m.Size != 12 {
		t.Fatalf("%+v", m)
	}
	if len(b.Greeting) != 1 || b.Greeting[0] != "unavail" {
		t.Fatalf("greetings %v", b.Greeting)
	}
	if b := vmList("15125550101"); b.Exists || len(b.Messages) != 0 {
		t.Fatalf("%+v", b)
	}
	for _, bad := range [][3]string{{"../etc", "", ""}, {"15125550100", "../x", ""}, {"15125550100", "INBOX", "msg0000.wav"}, {"12", "", ""}} {
		if vmCheck(bad[0], bad[1], bad[2]) == nil {
			t.Errorf("%v accepted", bad)
		}
	}

	// Retention: the 40-day-old heard message goes.
	sw := vmSweep(now.Add(-30 * 24 * time.Hour))
	if sw.Deleted != 1 || sw.Changed["15125550100"].Old != 1 {
		t.Fatalf("%+v", sw)
	}
	if _, err := os.Stat(filepath.Join(vmSpool, "15125550100", "Old", "msg0000.wav16")); !os.IsNotExist(err) {
		t.Fatal("recording kept")
	}
	if _, err := os.Stat("/etc/passwd"); err != nil {
		t.Fatal(err)
	}

	// Delete one message.
	if ok, err := vmRemove(filepath.Join(vmSpool, "15125550100", "INBOX"), "msg0000"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if c := vmList("15125550100").Counts; c.New != 0 || c.Old != 1 || c.Urgent != 1 {
		t.Fatalf("%+v", c)
	}
}
