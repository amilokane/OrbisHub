package acme

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDESECReadBeforeWrite(t *testing.T) {
	for _, test := range []struct {
		status int
		body   string
		ttl    int
	}{
		{200, "{", 0}, {200, "", 0}, {200, "{}", 0}, {403, "", 0}, {500, "", 0}, {404, "", 3600}, {200, `{"records":["old"],"ttl":600}`, 600},
	} {
		for _, add := range []bool{true, false} {
			provider, _ := newDESECProvider("test")
			var writes []struct {
				TTL     int
				Records []string
			}
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if request.Method == http.MethodGet {
					response.WriteHeader(test.status)
					fmt.Fprint(response, test.body)
					return
				}
				if err := json.NewDecoder(request.Body).Decode(&writes); err != nil {
					t.Error(err)
				}
			}))
			provider.baseURL = server.URL
			err := provider.updateRRSet("_acme-challenge.example.org", "new", add)
			server.Close()
			if (test.ttl == 0) != (err != nil) {
				t.Fatalf("%+v: %v", test, err)
			}
			if test.ttl == 0 || !add {
				if len(writes) > 0 {
					t.Fatalf("unsafe write %+v", writes)
				}
			} else if len(writes) != 1 || writes[0].TTL != test.ttl || test.ttl == 600 && writes[0].Records[0] != "old" {
				t.Fatalf("%+v: %+v", test, writes)
			}
			if err := provider.updateRRSet("example.org", "new", add); err == nil {
				t.Fatal("ignored transport failure")
			}
		}
	}
}

func TestChallengeReservations(t *testing.T) {
	issuer := NewLegoIssuer(t.TempDir())
	release, err := issuer.reserveChallenges(t.Context(), []string{"a", "b", "b"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err = issuer.reserveChallenges(ctx, []string{"c", "b"}); err != context.DeadlineExceeded {
		t.Fatal(err)
	}
	other, err := issuer.reserveChallenges(t.Context(), []string{"c"})
	if err != nil {
		t.Fatal(err)
	}
	other()
	release()
	again, err := issuer.reserveChallenges(t.Context(), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	again()
}
