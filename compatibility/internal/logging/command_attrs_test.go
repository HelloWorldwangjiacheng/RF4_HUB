package logging

import (
	"context"
	"fmt"
	"math"
	"testing"
)

func TestWithCmdFormatsFullIntRange(t *testing.T) {
	for _, tc := range []struct{ main, sub int }{
		{14, 2},
		{-14, -2},
		{0, 0},
		{math.MinInt, 0},
		{0, math.MaxInt},
		{math.MaxInt, math.MinInt},
	} {
		got := Attrs(WithCmd(context.Background(), tc.main, tc.sub))
		want := fmt.Sprintf("%d/%d", tc.main, tc.sub)
		if len(got) != 2 || got[0] != "cmd" || got[1] != want {
			t.Errorf("Attrs(WithCmd(..., %d, %d)) = %v, want [cmd %s]", tc.main, tc.sub, got, want)
		}
	}
}
