package config

import "testing"

func TestOrigin(t *testing.T) {
	ok := map[string]string{
		"https://hatchbox.io":              "https://hatchbox.io",
		"https://Hatchbox.io/api/v1/":      "https://hatchbox.io",
		"http://localhost:3000":            "http://localhost:3000",
		"http://127.0.0.1:3000/":           "http://127.0.0.1:3000",
		"https://staging.example.com:8443": "https://staging.example.com:8443",
	}
	for raw, want := range ok {
		if got, err := Origin(raw); err != nil || got != want {
			t.Errorf("Origin(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"http://attacker.example", "hatchbox.io", "ftp://hatchbox.io", ""} {
		if got, err := Origin(raw); err == nil {
			t.Errorf("Origin(%q) = %q; want an error", raw, got)
		}
	}
}
