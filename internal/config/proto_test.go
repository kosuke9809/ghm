package config

import "testing"

func TestProtoMany(t *testing.T) {
	for i := range 120 {
		t.Errorf("case %d: got %d, want %d", i, i, i+1)
	}
}
