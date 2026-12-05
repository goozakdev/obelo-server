package plugins_test

import (
	"strings"
	"testing"

	"github.com/goozakdev/obelo-server/internal/plugins"
	"github.com/goozakdev/obelo-server/internal/plugins/plugintest"
	pluginapi "github.com/goozakdev/obelo-server/pluginapi/v1"
)

// An extension point's limit or role that falls back to the host's default is, for an
// upgrade's consent step, a raise of what the plugin may do: "unset" is the host's own
// ceiling, not zero, and enrich treats an empty role as non-supplement.
func TestTrustChangesCountsFallingBackToTheHostDefaultAsARaise(t *testing.T) {
	t.Parallel()
	base := func(edit func(*pluginapi.ManifestProvides)) pluginapi.Manifest {
		m := plugintest.RedirectSignInManifest("up-trust", "https://idp.example.test/authorize")
		edit(&m.Provides[0])
		return m
	}
	for _, tc := range []struct {
		name      string
		old, next func(*pluginapi.ManifestProvides)
		want      string
	}{
		{"callBudgetMillis set to unset",
			func(p *pluginapi.ManifestProvides) { p.CallBudgetMillis = 5000 },
			func(p *pluginapi.ManifestProvides) { p.CallBudgetMillis = 0 }, "callBudgetMillis"},
		{"maxFetchBytes set to unset",
			func(p *pluginapi.ManifestProvides) { p.MaxFetchBytes = 1 << 20 },
			func(p *pluginapi.ManifestProvides) { p.MaxFetchBytes = 0 }, "maxFetchBytes"},
		{"role supplement to empty",
			func(p *pluginapi.ManifestProvides) { p.Role = pluginapi.RoleSupplement },
			func(p *pluginapi.ManifestProvides) { p.Role = "" }, "role raised"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := plugins.TrustChanges(base(tc.old), base(tc.next))
			if len(got) != 1 || !strings.Contains(got[0], tc.want) {
				t.Fatalf("trustChanges = %v, want one naming %q", got, tc.want)
			}
		})
	}

	// Controls: lowering a limit, an unchanged one, and an unchanged empty role stage nothing.
	for _, tc := range []struct {
		name      string
		old, next func(*pluginapi.ManifestProvides)
	}{
		{"budget lowered",
			func(p *pluginapi.ManifestProvides) { p.CallBudgetMillis = 5000 },
			func(p *pluginapi.ManifestProvides) { p.CallBudgetMillis = 1000 }},
		{"unset stays unset",
			func(p *pluginapi.ManifestProvides) {},
			func(p *pluginapi.ManifestProvides) {}},
		{"role empty stays empty",
			func(p *pluginapi.ManifestProvides) { p.Role = "" },
			func(p *pluginapi.ManifestProvides) { p.Role = "" }},
	} {
		t.Run("control "+tc.name, func(t *testing.T) {
			if got := plugins.TrustChanges(base(tc.old), base(tc.next)); len(got) != 0 {
				t.Fatalf("trustChanges = %v, want none", got)
			}
		})
	}
}
