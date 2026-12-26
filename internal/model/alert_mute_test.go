package model

import (
	"reflect"
	"testing"
)

func TestNormalizeNodeAlertMute(t *testing.T) {
	for _, test := range []struct {
		name    string
		input   *NodeAlertMute
		want    *NodeAlertMute
		invalid bool
	}{
		{"nil", nil, nil, false},
		{"empty", &NodeAlertMute{Mode: "  ", Until: 99}, nil, false},
		{"noise", &NodeAlertMute{Mode: " NOiSE "}, &NodeAlertMute{Mode: AlertMuteNoise}, false},
		{"all", &NodeAlertMute{Mode: "\tAll\n", Until: 99}, &NodeAlertMute{Mode: AlertMuteAll, Until: 99}, false},
		{"mode", &NodeAlertMute{Mode: "off"}, nil, true},
		{"negative", &NodeAlertMute{Mode: "all", Until: -1}, nil, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := NormalizeNodeAlertMute(test.input)
			if (err != nil) != test.invalid || !reflect.DeepEqual(got, test.want) {
				t.Fatalf("got (%+v, %v), want (%+v, invalid=%t)", got, err, test.want, test.invalid)
			}
		})
	}
}

func TestNodeAlertMuteEvents(t *testing.T) {
	const now = 100
	for _, test := range []struct {
		name string
		mute *NodeAlertMute
		mode string
	}{
		{"nil", nil, AlertMuteOff},
		{"disabled", &NodeAlertMute{}, AlertMuteOff},
		{"invalid", &NodeAlertMute{Mode: "unknown"}, AlertMuteOff},
		{"noise", &NodeAlertMute{Mode: "noise"}, AlertMuteNoise},
		{"all", &NodeAlertMute{Mode: "all"}, AlertMuteAll},
		{"before", &NodeAlertMute{Mode: "noise", Until: now + 1}, AlertMuteNoise},
		{"before-all", &NodeAlertMute{Mode: "all", Until: now + 1}, AlertMuteAll},
		{"at", &NodeAlertMute{Mode: "all", Until: now}, AlertMuteOff},
		{"after", &NodeAlertMute{Mode: "noise", Until: now - 1}, AlertMuteOff},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.mute.Active(now) != (test.mode != AlertMuteOff) || test.mute.EffectiveMode(now) != test.mode {
				t.Fatalf("unexpected state for %+v", test.mute)
			}
			node := Node{AlertMute: test.mute}
			for event, noise := range map[string]bool{
				"host_offline": true, "host_online": true, "latency_alert": true,
				"ddns_change": true, "ddns_error": true, "unlock_alert": true,
				"quota_alert": false, "expiry_alert": false, "future_node_event": false,
			} {
				want := test.mode == AlertMuteAll || (test.mode == AlertMuteNoise && noise)
				if got := node.IsAlertMuted(event, now); got != want {
					t.Errorf("%s: muted=%t, want %t", event, got, want)
				}
			}
		})
	}
}
