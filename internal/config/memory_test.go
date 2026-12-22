package config

import "testing"

func TestSessionBudgetFollowsTheRoomThereIs(t *testing.T) {
	for _, c := range []struct{ container, machine, want int64 }{
		{0, 0, 512 << 20},
		{0, 4 << 30, 512 << 20},
		{0, 16 << 30, 1 << 30},
		{6 << 30, 16 << 30, 1 << 30},
		{768 << 20, 64 << 30, 512 << 20},
		{0, 256 << 30, 2 << 30},
	} {
		if got := sessionBudget(c.container, c.machine); got != c.want {
			t.Errorf("container %d MB, machine %d MB: %d MB, want %d", c.container>>20, c.machine>>20, got>>20, c.want>>20)
		}
	}
	t.Setenv("SABR_SESSION_BYTE_BUDGET_MB", "300")
	if got := SessionBudget(); got != 300<<20 {
		t.Errorf("the setting gives %d MB", got>>20)
	}
}
