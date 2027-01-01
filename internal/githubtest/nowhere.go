package githubtest

import (
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// nowhere is the address of the proxy of LeadNowhere.
var nowhere string

// LeadNowhere keeps the tests of a package away from the real GitHub, whatever environment
// they give womm, and from the token and the gh of this machine, if they hand on their own.
// TestMain calls it before the first test, because Go reads the proxy once for each process.
//
// The proxy is a server of this process with a certificate that nobody knows. So every
// request, also one of a womm that a test starts, ends there before it is sent. That is a
// fault after which womm does not try again, as it does if nobody listens.
func LeadNowhere() error {
	wall := httptest.NewUnstartedServer(http.NotFoundHandler())
	wall.Config.ErrorLog = log.New(io.Discard, "", 0)
	wall.StartTLS()

	nowhere = wall.URL

	return errors.Join(
		os.Setenv("HTTPS_PROXY", nowhere), os.Unsetenv("https_proxy"), os.Unsetenv("NO_PROXY"), os.Unsetenv("no_proxy"),
		os.Setenv("WOMM_GITHUB_TOKEN", MadeUp), os.Unsetenv("GH_TOKEN"), os.Unsetenv("GITHUB_TOKEN"),
		os.Setenv("WOMM_TEST_API_URL", "no stand-in for GitHub"),
	)
}

// AssertNowhere asks the real GitHub for something and fails if that does not end at the
// proxy of LeadNowhere. Without that proxy it asks nobody.
func AssertNowhere(tb testing.TB) {
	tb.Helper()

	request, err := http.NewRequestWithContext(tb.Context(), http.MethodGet, "https://api.github.com/", http.NoBody)
	if err != nil {
		tb.Fatal(err)
	}

	// The address could hold the password of a real proxy.
	proxy, err := http.ProxyFromEnvironment(request)
	if err != nil || proxy == nil || proxy.String() != nowhere {
		tb.Fatal("a request to GitHub would leave this machine. TestMain has to call githubtest.LeadNowhere")
	}

	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}

	response, err := client.Do(request)
	if err == nil {
		_ = response.Body.Close()
	}

	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); !ok {
		tb.Errorf("a request to GitHub ended with %v, want a certificate that nobody knows", err)
	}
}
