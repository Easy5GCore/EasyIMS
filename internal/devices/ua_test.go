package devices

import "testing"

func TestParse(t *testing.T) {
	for _, c := range []struct{ ua, label string }{
		{"Samsung IMS 6.0 SM-S921B", "Samsung Galaxy S24 (SM-S921B)"},
		{"SM-A546B-IMS-5.0 Android/14", "Samsung Galaxy A54 (SM-A546B) · Android 14"},
		{"iOS/17.4 (21E219) iPhone", "iPhone · iOS 17.4"},
		{"iOS/16.4 iPhone14,5", "iPhone (iPhone14,5) · iOS 16.4"},
		{"Pixel_8_Pro Android/14", "Google Pixel 8 Pro · Android 14"},
		{"Google_Pixel7_Android 17_CP4A.261205.008.B2", "Google Pixel 7 · Android 17"},
		{"Google_Pixel9ProXL_Android 16_BP1A.250305", "Google Pixel 9 Pro XL · Android 16"},
		{"Google_Pixel 7a_Android 15", "Google Pixel 7a · Android 15"},
		{"Google_Pixel_Fold_Android 15", "Google Pixel Fold · Android 15"},
		{"Google Pixel 6 Pro Android/13", "Google Pixel 6 Pro · Android 13"},
		{"iOS/27.3 (24A100) iPhone", "iPhone · iOS 27.3"},
		{"iPhone_iOS 27.3", "iPhone · iOS 27.3"},
		{"iOS_17_4 iPhone14,5", "iPhone (iPhone14,5) · iOS 17.4"},
		{"SM-S901U1_Android 15_IMS", "Samsung Galaxy S22 (SM-S901U1) · Android 15"},
		{"Samsung IMS 6.0 SM-S901U1", "Samsung Galaxy S22 (SM-S901U1)"},
		{"samsung_SM-A546B_Android 14", "Samsung Galaxy A54 (SM-A546B) · Android 14"},
		{"Samsung IMS 6.0", "Samsung"},
		{"motorola_edge Android 14", "Motorola edge · Android 14"},
		{"Xiaomi_2201123G_Android 13", "Xiaomi 2201123G · Android 13"},
		{"Linphone/5.2.0", "Linphone"},
		{"EasyIMS-TestPhone/1", "EasyIMS Test phone"},
		{"SomethingElse/1.0", "SomethingElse/1.0"},
	} {
		if got := Parse(c.ua).Label; got != c.label {
			t.Errorf("Parse(%q) = %q, want %q", c.ua, got, c.label)
		}
	}
	// Device is the label without the OS: what a TAC is named.
	for ua, dev := range map[string]string{
		"Google_Pixel7_Android 17_CP4A.261205.008.B2": "Google Pixel 7",
		"iOS/27.3 (24A100) iPhone":                    "iPhone",
		"SM-S901U1_Android 15_IMS":                    "Samsung Galaxy S22 (SM-S901U1)",
		"SomethingElse/1.0":                           "",
		"Android 14":                                  "",
	} {
		if got := Parse(ua).Device; got != dev {
			t.Errorf("Parse(%q).Device = %q, want %q", ua, got, dev)
		}
	}
	if Parse("").Label != "" {
		t.Error("empty UA must give an empty label")
	}
	if Parse("SomethingElse/1.0").Recognised {
		t.Error("unknown UA recognised")
	}
}
