package hub

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

func TestRouteIPv4Networks(t *testing.T) {
	var queries []string
	c := newRouteClassifier(func(_ context.Context, name string) ([]string, error) {
		queries = append(queries, name)
		if name == "1.0.119.223.origin.asn.cymru.com." {
			return []string{"58807 58453 | 223.119.0.0/24 | HK"}, nil
		}
		return []string{"58453 | CMI"}, nil
	})
	for _, tc := range []struct{ ip, want string }{
		{"59.43.0.1", "CN2"}, {"202.97.0.1", "163"}, {"219.158.0.1", "4837"},
		{"218.105.0.1", "9929"}, {"210.51.0.1", "9929"},
		{"223.118.0.1", "CMI"}, {"223.119.0.1", "CMIN2"}, {"::ffff:223.119.0.1", "CMIN2"},
		{"223.120.0.1", "CMI"}, {"223.121.255.255", "CMI"},
		{"223.117.255.255", ""}, {"223.122.0.0", ""}, {"59.43.example.org", ""},
	} {
		if got := c.hopNet(t.Context(), tc.ip); got != tc.want {
			t.Errorf("hopNet(%q) = %q, want %q", tc.ip, got, tc.want)
		}
	}
	if len(queries) != 4 {
		t.Errorf("unexpected DNS queries: %v", queries)
	}
}

func TestRouteIPv6Origin(t *testing.T) {
	const ip = "2001:db8::a5"
	name := "5.a." + strings.Repeat("0.", 22) + "8.b.d.0.1.0.0.2.origin6.asn.cymru.com."
	for _, tc := range []struct{ asn, want string }{
		{"4809", "CN2"}, {"4134", "CT"}, {"9929", "9929"}, {"4837", "4837"},
		{"58453", "CMI"}, {"58807", "CMIN2"}, {"64500", ""},
	} {
		t.Run(tc.asn, func(t *testing.T) {
			calls := 0
			c := newRouteClassifier(func(ctx context.Context, query string) ([]string, error) {
				calls++
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) <= 0 || time.Until(deadline) > 2*time.Second {
					t.Errorf("unexpected DNS deadline %v (set: %v)", deadline, ok)
				}
				if query != name {
					t.Errorf("query = %q, want %q", query, name)
				}
				return []string{tc.asn + " | 2001:db8::/32 | CN | apnic"}, nil
			})
			for _, addr := range []string{ip, "2001:db8:0:0:0:0:0:A5"} {
				if got := c.hopNet(t.Context(), addr); got != tc.want {
					t.Errorf("hopNet(%s) = %q, want %q", addr, got, tc.want)
				}
			}
			for _, addr := range []string{"", "::", "::1", "fd12::1", "fe80::1", "ff02::1", "fe80::1%eth0"} {
				if got := c.hopNet(t.Context(), addr); got != "" {
					t.Errorf("hopNet(%s) = %q", addr, got)
				}
			}
			if calls != 1 {
				t.Errorf("DNS called %d times, want 1", calls)
			}
		})
	}
}

func TestRouteDNSFailureKeepsCMIAndRetries(t *testing.T) {
	calls := 0
	c := newRouteClassifier(func(context.Context, string) ([]string, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("DNS unavailable")
		}
		return []string{"58807 | 223.121.0.0/24"}, nil
	})
	for _, want := range []string{"CMI", "CMIN2", "CMIN2"} {
		if got := c.hopNet(t.Context(), "223.121.0.42"); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if calls != 2 {
		t.Errorf("DNS called %d times, want 2", calls)
	}
}

func TestRouteHopOrderDuringDNSLookup(t *testing.T) {
	second := make(chan struct{})
	c := newRouteClassifier(func(ctx context.Context, query string) ([]string, error) {
		if strings.HasPrefix(query, "2.") {
			close(second)
			return []string{"4809 | CN2"}, nil
		}
		select {
		case <-second:
			return []string{"4134 | ChinaNet"}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	hops := []model.RouteHop{{TTL: 1, IP: "2001:db8::1"}, {TTL: 2}, {TTL: 3, IP: "2001:db8::2"}}
	c.annotate(t.Context(), hops)
	if hops[0].Net != "CT" || hops[1].Net != "" || hops[2].Net != "CN2" || classifyRoute(hops) != "电信 CN2 GT" {
		t.Fatalf("unexpected classification after concurrent lookups: %+v", hops)
	}
}

func TestClassifyRoute(t *testing.T) {
	for _, tc := range []struct{ nets, want string }{
		{"CN2", "电信 CN2 GIA"},
		{"CN2 CT CN2", "电信 CN2 GIA"},
		{"CT CN2", "电信 CN2 GT"},
		{"163 CN2", "电信 CN2 GT"},
		{"CN2 163", "电信 CN2 GT"},
		{"CT 9929", "电信 163"},
		{"163", "电信 163"},
		{"4837 9929", "联通 9929"},
		{"CMIN2 4837", "联通 4837"},
		{"CMI CMIN2", "移动 CMIN2"},
		{"CMI", "移动 CMI"},
		{"", "未识别"},
	} {
		var hops []model.RouteHop
		for _, n := range strings.Fields(tc.nets) {
			hops = append(hops, model.RouteHop{Net: n})
		}
		if got := classifyRoute(hops); got != tc.want {
			t.Errorf("classifyRoute(%q) = %q, want %q", tc.nets, got, tc.want)
		}
	}
}

func TestRouteDueIntervals(t *testing.T) {
	checked := time.Unix(1700000000, 0)
	if !routeDue(model.NodeRoute{}, checked, true) {
		t.Fatal("node without a result should be traced")
	}
	for _, tc := range []struct {
		name          string
		point         model.RoutePoint
		supportsTrace bool
		interval      time.Duration
	}{
		{"success", model.RoutePoint{Reached: true, Hops: []model.RouteHop{{TTL: 1, IP: "192.0.2.1"}}}, true, 24 * time.Hour},
		{"partial", model.RoutePoint{Hops: []model.RouteHop{{TTL: 2, IP: "192.0.2.1"}}}, true, 24 * time.Hour},
		{"legacy silent trace", model.RoutePoint{}, true, 6 * time.Hour},
		{"legacy empty reached trace", model.RoutePoint{Reached: true}, true, 6 * time.Hour},
		{"legacy empty TTLs", model.RoutePoint{Hops: []model.RouteHop{{TTL: 1}}}, true, 6 * time.Hour},
		{"primary error", model.RoutePoint{Error: "permission denied"}, true, 6 * time.Hour},
		{"IPv6 error", model.RoutePoint{IPv6: &model.RoutePoint{Error: "command timeout"}}, true, 6 * time.Hour},
		{"legacy agent", model.RoutePoint{Error: routeUpgradeMessage}, false, 6 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			route := model.NodeRoute{CheckedAt: checked.Unix(), Points: []model.RoutePoint{tc.point}}
			due := checked.Add(tc.interval)
			if routeDue(route, due.Add(-time.Second), tc.supportsTrace) || !routeDue(route, due, tc.supportsTrace) {
				t.Errorf("route should become due exactly %s after its check", tc.interval)
			}
		})
	}
	legacy := model.NodeRoute{CheckedAt: checked.Unix(), Points: []model.RoutePoint{{Error: routeUpgradeMessage}}}
	if !routeDue(legacy, checked, true) {
		t.Error("upgraded agent should retry immediately")
	}
}

func TestRouteLabelsMatchLatencyNames(t *testing.T) {
	route := model.NodeRoute{Points: []model.RoutePoint{
		{Name: "partial", Error: "timeout", IPv6: &model.RoutePoint{Route: "IPv6 only"}},
		{Name: "b", Route: "联通 9929", IPv6: &model.RoutePoint{Error: "timeout"}},
		{Name: "a", Route: "电信 CN2 GIA", IPv6: &model.RoutePoint{Route: "电信 CN2 GT"}},
	}}
	points := []model.LatencyPointResult{{Name: "a"}, {Name: "b"}, {Name: "gone", Route: "stale", RouteV6: "stale"}, {Name: "partial"}}
	mergeRouteLabels(points, route)
	if points[0].Route != "电信 CN2 GIA" || points[0].RouteV6 != "电信 CN2 GT" ||
		points[1].Route != "联通 9929" || points[1].RouteV6 != "" || points[2].Route != "" || points[2].RouteV6 != "" || points[3].Route != "" || points[3].RouteV6 != "IPv6 only" {
		t.Fatalf("unexpected labels: %+v", points)
	}
}
