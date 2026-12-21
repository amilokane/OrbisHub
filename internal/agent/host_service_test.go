package agent

import "testing"

func TestPortHopChannelRejectsOtherOperations(t *testing.T) {
	for _, raw := range []string{
		`{"action":"upgrade","release":"v1.6.9"}`,
		`{"action":"status","path":"/tmp/other"}`,
		`{"action":"apply","operation_id":"invalid"}`,
		`{"action":"unknown"}`,
		`{"action":"status"} {}`,
		`{"action":"apply","operation_id":"8b2447b4-6d15-4231-9114-17d0113bd5d2"}`,
	} {
		r := handlePortHops(t.Context(), []byte(raw))
		if r.OK || r.Error == "" {
			t.Errorf("accepted invalid/unavailable operation: %s", raw)
		}
	}
}
