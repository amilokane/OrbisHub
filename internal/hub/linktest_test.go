package hub

import "testing"

func TestLinkKneeRequiresRepeatedEvidence(t *testing.T) {
	for _, tc := range []struct {
		loss  []float64
		rate  int
		state string
	}{
		{[]float64{0, 0, 0, 0}, 0, "no_knee"},
		{[]float64{0, 0, 2, 0}, 0, "insufficient"},
		{[]float64{0, 0, 2, 2, 0, 0}, 77, "verified"},
		{[]float64{0, 0, 2, 2, 0, 1}, 0, "insufficient"},
		{[]float64{0, 0, 2}, 0, ""},
	} {
		i := 0
		got, state := scanRates(100, func(streams, rate int) (linkSample, bool) {
			if i == len(tc.loss) {
				return linkSample{}, false
			}
			sample := linkSample{Mbps: float64(rate), Loss: tc.loss[i]}
			i++
			return sample, true
		})
		if got != tc.rate || state != tc.state {
			t.Fatalf("%v: got %d %q", tc, got, state)
		}
	}
}
