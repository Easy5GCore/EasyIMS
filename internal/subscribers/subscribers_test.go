package subscribers

import "testing"

// TS 35.208 test set 1.
func TestDeriveOPc(t *testing.T) {
	got, err := DeriveOPc("465b5ce8b199b49faa5f0a2ee238a6bc", "cdc202d5123e20f62b6d676ac72cb318")
	if err != nil {
		t.Fatal(err)
	}
	if want := "CD63CB71954A9F4E48A5994E37A02BAF"; got != want {
		t.Fatalf("OPc = %s, want %s", got, want)
	}
}

func TestScrub(t *testing.T) {
	in := "(IntegrityError) Duplicate entry '001010000000001' for key 'imsi' [SQL: INSERT INTO auc ...] [parameters: ('465B5CE8B199B49FAA5F0A2EE238A6BC', ...)]"
	out := scrub(in)
	if out != "(IntegrityError) Duplicate entry '001010000000001' for key 'imsi'" {
		t.Fatalf("scrub: %q", out)
	}
	if scrub("key 465B5CE8B199B49FAA5F0A2EE238A6BC") != "key <redacted>" {
		t.Fatal("hex key not redacted")
	}
}
