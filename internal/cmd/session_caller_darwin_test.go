//go:build darwin

package cmd

import "testing"

func TestParseProcArgs(t *testing.T) {
	raw := append([]byte{3, 0, 0, 0}, []byte("/bin/bash\x00\x00\x00\x00bash\x00-c\x00notte page goto x\x00PATH=/bin\x00")...)
	got := parseProcArgs(raw)
	if len(got) != 3 || got[0] != "bash" || got[1] != "-c" || got[2] != "notte page goto x" {
		t.Fatalf("parseProcArgs = %q", got)
	}
	for _, short := range [][]byte{nil, {3, 0}, append([]byte{3, 0, 0, 0}, []byte("/bin/bash\x00bash\x00")...)} {
		if got := parseProcArgs(short); got != nil {
			t.Errorf("parseProcArgs(%q) = %q, want nil", short, got)
		}
	}
}
