package devices

import "testing"

func TestParse(t *testing.T) {
	for _, c := range []struct{ ua, label string }{
		{"Samsung IMS 6.0 SM-S921B", "Samsung Galaxy S24 (SM-S921B)"},
		{"SM-A546B-IMS-5.0 Android/14", "Samsung Galaxy A54 (SM-A546B) · Android 14"},
		{"iOS/17.4 (21E219) iPhone", "iPhone · iOS 17.4"},
		{"iOS/16.4 iPhone14,5", "iPhone (iPhone14,5) · iOS 16.4"},
		{"Pixel_8_Pro Android/14", "Pixel 8 Pro · Android 14"},
		{"Linphone/5.2.0", "Linphone"},
		{"EasyIMS-TestPhone/1", "EasyIMS Test phone"},
		{"SomethingElse/1.0", "SomethingElse/1.0"},
	} {
		if got := Parse(c.ua).Label; got != c.label {
			t.Errorf("Parse(%q) = %q, want %q", c.ua, got, c.label)
		}
	}
	if Parse("").Label != "" {
		t.Error("empty UA must give an empty label")
	}
	if Parse("SomethingElse/1.0").Recognised {
		t.Error("unknown UA recognised")
	}
}
