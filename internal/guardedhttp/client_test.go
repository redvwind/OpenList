package guardedhttp

import (
	"net/http"
	"testing"
)

func TestCheckAddress(t *testing.T) {
	for _, address := range []string{
		"invalid", "localhost:80", "127.0.0.1:80", "10.1.2.3:443", "172.16.1.2:80",
		"192.168.0.1:80", "169.254.169.254:80", "224.0.0.1:80", "0.0.0.0:80",
		"[::]:80", "[::1]:80", "[::ffff:127.0.0.1]:80", "[fd00::1]:80", "[fe80::1%eth0]:80", "[ff02::1]:80",
	} {
		if err := checkAddress("tcp", address, nil); err == nil {
			t.Errorf("allowed %s", address)
		}
	}
	for _, address := range []string{"1.1.1.1:443", "[2606:4700:4700::1111]:80"} {
		if err := checkAddress("tcp", address, nil); err != nil {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestURLAndRedirectPolicy(t *testing.T) {
	client := NewClient(0, nil)
	for _, raw := range []string{"file:///tmp/image", "ftp://example.org/image", "http://user:pass@example.org", "/relative"} {
		req, err := http.NewRequest("GET", raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateURL(req.URL); err == nil {
			t.Errorf("accepted %s", raw)
		}
		if err := client.CheckRedirect(req, make([]*http.Request, 1)); err == nil {
			t.Errorf("allowed redirect to %s", raw)
		}
	}
	for _, raw := range []string{"http://example.org", "https://example.org"} {
		req, err := http.NewRequest("GET", raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Referer", "https://origin.invalid/?token=test")
		if err := client.CheckRedirect(req, make([]*http.Request, 5)); err != nil || req.Header.Get("Referer") != "" {
			t.Errorf("fifth redirect: %v, headers %v", err, req.Header)
		}
		if err := client.CheckRedirect(req, make([]*http.Request, 6)); err == nil {
			t.Error("allowed sixth redirect")
		}
	}
}

func TestRejectCredentials(t *testing.T) {
	for _, key := range []string{"Authorization", "Proxy-Authorization", "cookie"} {
		req, err := http.NewRequest("GET", "https://example.invalid", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header[key] = []string{"test"}
		if _, err := NewClient(0, nil).Transport.RoundTrip(req); err == nil || err.Error() != "credentials not allowed" {
			t.Errorf("%s: %v", key, err)
		}
	}
}
