package pluginhost

import "testing"

func TestCompatibleProtocolV24(t *testing.T) {
	for _, tc := range []struct {
		minimum string
		want    bool
	}{
		{"2.3", true},
		{"2.3.0", true},
		{"2.4", true},
		{"2.4.0", true},
		{"2.5", false},
		{"2.5.0", false},
	} {
		t.Run(tc.minimum, func(t *testing.T) {
			if got := compatibleProtocol(StoreEntry{MinProtocol: tc.minimum}); got != tc.want {
				t.Fatalf("compatibleProtocol(%q) = %v, want %v", tc.minimum, got, tc.want)
			}
		})
	}
}
