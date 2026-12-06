package api

import "testing"

func TestCSVSafe(t *testing.T) {
	cases := map[string]string{"=HYPERLINK(1)": "'=HYPERLINK(1)", "+1": "'+1", "-cmd": "'-cmd", "@x": "'@x", "sensors/a": "sensors/a", "": ""}
	for in, want := range cases {
		if got := csvSafe(in); got != want {
			t.Fatalf("csvSafe(%q)=%q want %q", in, got, want)
		}
	}
}
