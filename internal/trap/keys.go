package trap

import "github.com/devjoinedthechat/antlion/internal/domain"

// FakeKeys lists every credential a trap's bait hands out that a client
// would present as a key: the honey record's key, the token in its
// kubeconfig, and the API key in a honey resource's .env. The collector marks
// a request that presents any of them as the fake key being used.
func FakeKeys(t domain.Trap) []string {
	switch t.Kind {
	case domain.KindHoneyRecord:
		return []string{FakeKey(t), derive(t.Token, "kube", 40)}
	case domain.KindHoneyResource:
		return []string{"sk_live_" + derive(t.Token, "res-key", 32)}
	}
	return nil
}
