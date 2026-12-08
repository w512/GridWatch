package tui

import (
	"slices"
	"testing"

	"github.com/w512/gridwatch/internal/report"
)

func TestVisible(t *testing.T) {
	state := func(n int) *testState { return &testState{points: make([]*report.Point, n)} }
	tests := []*testState{state(3), state(5), state(4), state(0)}
	for room, want := range map[int][]int{
		100: {3, 5, 4, 0},
		13:  {0, 5, 4, 0}, // an older test is shown whole or not at all
		6:   {0, 0, 2, 0}, // the latest one in part
		2:   {0, 0, 0, 0},
	} {
		if got := visible(tests, room); !slices.Equal(got, want) {
			t.Errorf("room %d: %v, want %v", room, got, want)
		}
	}
	// A resumed run measures a test while later ones are already finished.
	tests[0].started = true
	if got := visible(tests, 7); !slices.Equal(got, []int{3, 0, 0, 0}) {
		t.Errorf("running test must be listed: %v", got)
	}
}
