package safefetch_test

import (
	"errors"
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/safefetch"
)

// TestDialGuardedClientBlocksPrivateTargetsBehindHTTPProxy verifies NEEDS-VAL #7:
// when HTTP_PROXY is set in the environment, DialGuardedClient still refuses
// private/link-local/metadata first-hop targets with ErrDialRefused before ever
// contacting the proxy.
func TestDialGuardedClientBlocksPrivateTargetsBehindHTTPProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "")

	client := safefetch.DialGuardedClient(5*time.Second, nil)
	for _, target := range []string{
		"http://169.254.169.254/latest/meta-data/x.png",
		"http://10.255.255.1:8080/poster.png",
		"http://192.168.1.1/admin/logo.png",
		"http://100.100.100.100/tailnet.png",
		"http://127.0.0.1:8080/local.png",
	} {
		resp, err := client.Get(target)
		if resp != nil {
			_ = resp.Body.Close()
		}
		if !errors.Is(err, safefetch.ErrDialRefused) {
			t.Errorf("Get(%q) with HTTP_PROXY = %v, want ErrDialRefused", target, err)
		}
	}
}
