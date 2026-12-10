package configengine

import (
	"errors"
	"testing"
)

func TestReservedSecretsRefused(t *testing.T) {
	for _, c := range []string{"db_url «secret:logship.3.ssh_key»", "uri: «secret:open5gs.mongodb_uri»"} {
		if err := checkPlaceholders(c); !errors.Is(err, ErrReservedSecret) {
			t.Fatalf("%q: got %v", c, err)
		}
	}
	if err := checkPlaceholders("x «secret:pyhss.config.password» y"); err != nil {
		t.Fatal(err)
	}
}
