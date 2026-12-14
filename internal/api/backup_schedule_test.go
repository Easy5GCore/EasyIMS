package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/backuptarget"
)

func target(f BackupTargetFields) BackupTarget {
	return BackupTarget{ID: "t00000001", BackupTargetFields: f}
}

func TestValidateTarget(t *testing.T) {
	ok := []BackupTargetFields{
		{Name: "offsite", Type: backuptarget.KindSFTP, Host: "backup.example.net", User: "easyims", Auth: "key", Dir: "backups/ims1"},
		{Name: "pw", Type: backuptarget.KindSFTP, Host: "10.1.2.3", User: "u", Auth: "password"},
		{Name: "bucket", Type: backuptarget.KindS3, Endpoint: "https://s3.example.com", Bucket: "ims-backups", AccessKey: "AK"},
		{Name: "minio", Type: backuptarget.KindS3, Endpoint: "minio.lan:9000", Bucket: "ims", AccessKey: "AK", PathStyle: true},
		{Name: "nas", Type: backuptarget.KindPath, Path: "/mnt/nas/ims"},
	}
	for _, f := range ok {
		tg := target(f)
		if err := validateTarget(&tg); err != nil {
			t.Errorf("%s: %v", f.Name, err)
		}
		if f.Type == backuptarget.KindSFTP && tg.Port != 22 {
			t.Errorf("%s: port %d", f.Name, tg.Port)
		}
	}
	bad := map[string]BackupTargetFields{
		"no name":         {Type: backuptarget.KindPath, Path: "/mnt/x"},
		"sftp no host":    {Name: "a", Type: backuptarget.KindSFTP, User: "u", Auth: "key"},
		"sftp host path":  {Name: "a", Type: backuptarget.KindSFTP, Host: "h/x", User: "u", Auth: "key"},
		"sftp no auth":    {Name: "a", Type: backuptarget.KindSFTP, Host: "h", User: "u"},
		"s3 url with dir": {Name: "a", Type: backuptarget.KindS3, Endpoint: "https://s3.example.com/bucket", Bucket: "bbb", AccessKey: "k"},
		"s3 no key":       {Name: "a", Type: backuptarget.KindS3, Endpoint: "s3.example.com", Bucket: "bbb"},
		"s3 bad bucket":   {Name: "a", Type: backuptarget.KindS3, Endpoint: "s3.example.com", Bucket: "a/b", AccessKey: "k"},
		"path relative":   {Name: "a", Type: backuptarget.KindPath, Path: "mnt/x"},
		"path system":     {Name: "a", Type: backuptarget.KindPath, Path: "/etc/easyims"},
		"path store":      {Name: "a", Type: backuptarget.KindPath, Path: "/var/lib/easyims-backups"},
		"unknown type":    {Name: "a", Type: "ftp"},
	}
	for name, f := range bad {
		tg := target(f)
		if err := validateTarget(&tg); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestFilterTargetIDs(t *testing.T) {
	ts := []BackupTarget{{ID: "a"}, {ID: "b"}}
	got := filterTargetIDs([]string{"b", "gone", "b", "a"}, ts)
	if strings.Join(got, ",") != "b,a" {
		t.Fatalf("got %v", got)
	}
}

func TestTargetWhereHasNoSecrets(t *testing.T) {
	tg := target(BackupTargetFields{Type: backuptarget.KindS3, Endpoint: "s3.example.com", Bucket: "b", Prefix: "/ims/", AccessKey: "AKIA-ACCESS"})
	w := tg.where()
	if w != "s3.example.com/b/ims/" || strings.Contains(w, "AKIA") {
		t.Fatalf("where %q", w)
	}
	sf := target(BackupTargetFields{Type: backuptarget.KindSFTP, Host: "h.example", User: "u", Dir: "/srv/b"})
	if sf.where() != "sftp://u@h.example:22/srv/b" {
		t.Fatalf("where %q", sf.where())
	}
}

// Without a database the status shows defaults: nothing scheduled, nothing to warn about.
func TestStatusDefaults(t *testing.T) {
	s := &Server{}
	st, err := s.backupStatus(context.Background(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if st.Attention || len(st.Kinds) != 2 || st.Kinds[0].Enabled || st.Kinds[0].NextRun != nil || st.LastGood != nil {
		t.Fatalf("status %+v", st)
	}
	if s.backupHealth(context.Background()) != nil {
		t.Fatal("health shows scheduled backups with none scheduled")
	}
}

func TestBackupRuntimeClaim(t *testing.T) {
	var b backupRuntime
	if !b.claim("full") || b.claim("full") || !b.claim("subscribers") {
		t.Fatal("claim")
	}
	if !b.isRunning("full") {
		t.Fatal("running")
	}
	b.release("full")
	if b.isRunning("full") || !b.claim("full") {
		t.Fatal("release")
	}
}
