package trap

import (
	"strings"
	"testing"

	"github.com/devjoinedthechat/antlion/internal/domain"
)

// FakeKeys is a list kept by hand next to the renderers. Each key in it must
// be in the bait, or the collector would wait for a key nobody can present.
func TestFakeKeysAreTheKeysTheBaitHandsOut(t *testing.T) {
	cases := []struct {
		kind   domain.Kind
		params map[string]string
		want   int
	}{
		{domain.KindHoneyRecord, nil, 2},
		{domain.KindHoneyRecord, map[string]string{"key_prefix": "nw_live_"}, 2},
		{domain.KindHoneyResource, map[string]string{"resource": "env"}, 1},
		{domain.KindHoneyTool, nil, 0},
		{domain.KindLogin, nil, 0},
	}
	for _, c := range cases {
		tr := mk(t, c.kind, c.params)
		art, err := Render(tr, ep)
		if err != nil {
			t.Fatal(err)
		}
		var bait strings.Builder
		for _, f := range art.Files {
			bait.WriteString(f.Content)
		}
		keys := FakeKeys(tr)
		if len(keys) != c.want {
			t.Errorf("%s %v: %d keys, want %d", c.kind, c.params, len(keys), c.want)
		}
		for _, k := range keys {
			if k == "" || !strings.Contains(bait.String(), k) {
				t.Errorf("%s %v: key %q is not in the bait", c.kind, c.params, k)
			}
		}
	}
}
