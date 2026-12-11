package farmhome

import "testing"

func TestHugoAPIEndpoint(t *testing.T) {
	got, err := hugoAPIEndpoint(" https://yuoek.icu/ ", "/api/farmhome/version/")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://yuoek.icu/api/farmhome/version/" {
		t.Fatalf("endpoint = %q", got)
	}
}

func TestHugoAPIEndpointRejectsInvalidBaseURL(t *testing.T) {
	for _, value := range []string{"", "yuoek.icu", "ftp://yuoek.icu", "https://user:pass@yuoek.icu"} {
		if _, err := hugoAPIEndpoint(value, "/api/farmhome/version/"); err == nil {
			t.Fatalf("expected %q to be rejected", value)
		}
	}
}
