package store

import (
	"math"
	"testing"
)

func TestPageOffsetDoesNotOverflow(t *testing.T) {
	cases := []struct{ page, perpage int }{
		{math.MaxInt, 50},
		{math.MaxInt / 2, 50},
		{-5, 50},
		{0, 0},
		{3, 50},
	}
	for _, tc := range cases {
		got := pageOffset(tc.page, tc.perpage)
		if got < 0 {
			t.Fatalf("pageOffset(%d,%d)=%d is negative", tc.page, tc.perpage, got)
		}
	}
	if got := pageOffset(3, 50); got != 150 {
		t.Fatalf("pageOffset(3,50)=%d", got)
	}
	if got := pageOffset(-1, 50); got != 0 {
		t.Fatalf("pageOffset(-1,50)=%d", got)
	}
}
