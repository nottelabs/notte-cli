//go:build linux

package cmd

import "testing"

func TestParseProcStat(t *testing.T) {
	stat := "4242 (my (odd) name) S 4100 4242 4242 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 1 0 987654 1000 10"
	info, ok := parseProcStat(stat)
	if !ok || info.parent != 4100 || info.name != "my (odd) name" || info.start != "987654" {
		t.Fatalf("parseProcStat = %+v, %v", info, ok)
	}
	if _, ok := parseProcStat("4242 (short) S 1"); ok {
		t.Error("a truncated line should not parse")
	}
}
