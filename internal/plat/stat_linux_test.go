package plat

import "testing"

func TestParseStatState(t *testing.T) {
	for _, state := range []string{"Z", "X", "S"} {
		line := "42 (chrome) worker) " + state + " 1 42 42 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 1234"
		st, ok := parseStat([]byte(line))
		if !ok || st.state != state {
			t.Errorf("parseStat(%q) state = %q, ok = %v", line, st.state, ok)
		}
	}
}
