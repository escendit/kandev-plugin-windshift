package main

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTurnsAvailability(t *testing.T) {
	cases := map[string]struct {
		support   turnSupport
		available bool
		reason    string
	}{
		"older Kandev":          {support: turnSupport{}, reason: "Kandev 0.106.0"},
		"discovery fails":       {support: turnSupport{enabled: true, capErr: errors.New("boom")}, reason: "boom"},
		"not supported":         {support: turnSupport{enabled: true, reason: "session_turn_timing_data_unavailable"}, reason: "session_turn_timing_data_unavailable"},
		"not granted":           {support: turnSupport{enabled: true, supported: true}, reason: sessionTurnsGrant},
		"supported and granted": {support: turnSupport{enabled: true, supported: true, authorized: true}, available: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			host := newFakeHost(t)
			host.turnSupport = tc.support
			got := turnsAvailability(context.Background(), host, "ws-a")
			assert.Equal(t, tc.available, got.Available)
			if tc.available {
				assert.Empty(t, got.Reason)
			} else {
				assert.Contains(t, got.Reason, tc.reason)
			}
		})
	}
}
