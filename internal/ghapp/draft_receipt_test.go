package ghapp

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReceiptRecoveryReadOnly(t *testing.T) {
	for _, test := range []struct {
		head, body, parent string
		ok                 bool
	}{{"head", "expected", "base", true}, {"other", "expected", "base", false}, {"head", "edited", "base", false}, {"head", "expected", "wrong", false}} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" {
				t.Error("recovery attempted a write")
			}
			switch r.URL.Path {
			case "/api/v3/repos/owner/repo/pulls":
				fmt.Fprintf(w, `[{"number":7,"draft":true,"state":"open","user":{"id":6,"type":"Bot"},"head":{"repo":{"id":3},"ref":"topic","sha":%q},"base":{"repo":{"id":3},"sha":"base"},"body":%q}]`, test.head, test.body)
			case "/api/v3/repos/owner/repo/commits/head":
				fmt.Fprintf(w, `{"sha":"head","author":{"id":6},"commit":{"verification":{"verified":true}},"parents":[{"sha":%q}]}`, test.parent)
			default:
				t.Error(r.URL.Path)
				w.WriteHeader(404)
			}
		}))
		g := NewLiveGitHubGateway(LiveGatewayConfig{BaseAPIURL: server.URL})
		gh, _, err := g.clientFor(1)
		if err != nil {
			t.Fatal(err)
		}
		_, err = reconcileReceipt(t.Context(), gh, "owner", "repo", 3, "topic", "head", "base", bodyDigest("expected"))
		server.Close()
		if (err == nil) != test.ok {
			t.Fatal(test, err)
		}
	}
}
