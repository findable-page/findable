package audit

import (
	"net/http"
	"testing"
)

func TestHSTSRequiresPositiveMaxAgeOnHTTPS(t *testing.T) {
	const (
		secureURL   = "https://example.com"
		positiveAge = "max-age=31536000"
	)
	for _, tc := range []struct {
		name, pageURL, header string
		want                  bool
	}{
		{"missing", secureURL, "", false},
		{"zero", secureURL, "max-age=0", false},
		{"missing max-age", secureURL, "includeSubDomains", false},
		{"invalid max-age", secureURL, "max-age=abc", false},
		{"negative max-age", secureURL, "max-age=-1", false},
		{"duplicate max-age", secureURL, "max-age=1; max-age=2", false},
		{"quoted extension", secureURL, `custom="foo;max-age=31536000;bar"`, false},
		{"quoted extension plus policy", secureURL, `custom="foo;bar"; max-age=31536000`, true},
		{"positive", secureURL, "max-age=31536000; includeSubDomains", true},
		{"quoted", secureURL, `MAX-AGE="31536000"`, true},
		{"insecure response", "http://example.com", positiveAge, false},
		{"IPv4 host", "https://127.0.0.1", positiveAge, false},
		{"IPv6 host", "https://[::1]", positiveAge, false},
		{"missing host", "https:", positiveAge, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			headers := make(http.Header)
			if tc.header != "" {
				headers.Set("Strict-Transport-Security", tc.header)
			}
			s := Analyze(tc.pageURL, "<html></html>", "", headers, http.StatusOK)
			check := findCheck(s.SEO.Checks, "hsts")
			if check == nil || check.Pass != tc.want {
				t.Fatalf("hsts check = %+v, want pass=%v", check, tc.want)
			}
		})
	}
}
