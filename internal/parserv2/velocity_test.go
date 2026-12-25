package parserv2

import (
	"testing"

	"github.com/golang/geo/r3"
)

func TestVelocityBetween(t *testing.T) {
	prev := prevPosition{pos: r3.Vector{X: 100, Y: 200, Z: 10}, tick: 1000}
	tests := []struct {
		name string
		cur  r3.Vector
		tick int
		want r3.Vector
	}{
		{"one tick per frame", r3.Vector{X: 103, Y: 200, Z: 10}, 1001, r3.Vector{X: 192}},
		{"three ticks per frame", r3.Vector{X: 109, Y: 194, Z: 10}, 1003, r3.Vector{X: 192, Y: -128}},
		{"same tick", r3.Vector{X: 103, Y: 200, Z: 10}, 1000, r3.Vector{}},
	}
	for _, tt := range tests {
		if got := velocityBetween(prev, tt.cur, tt.tick); got.Sub(tt.want).Norm() > 1e-9 {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}
