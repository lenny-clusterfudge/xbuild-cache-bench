package main

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestPurge(t *testing.T) {
	const ok = `{"full_name":"leonardaustin/xbuild-cache-bench","id":1513816065,"default_branch":"trunk"}`
	failed := errors.New("API failure")
	for _, tc := range []struct {
		name, reply          string
		lookupErr, deleteErr error
		wantDelete           bool
	}{
		{"allowed", ok, nil, nil, true},
		{"wrong name", strings.Replace(ok, "cache-bench", "other", 1), nil, nil, false},
		{"wrong ID", strings.Replace(ok, "1513816065", "1513816066", 1), nil, nil, false},
		{"lookup error", ok, failed, nil, false},
		{"empty response", "", nil, nil, false},
		{"bad JSON", "{", nil, nil, false},
		{"missing branch", strings.Replace(ok, "trunk", "", 1), nil, nil, false},
		{"branch changed", strings.Replace(ok, "trunk", "main", 1), nil, nil, false},
		{"delete error", ok, nil, failed, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			err := purge(func(args ...string) ([]byte, error) {
				calls++
				if calls == 1 {
					if !slices.Equal(args, []string{"gh", "api", "repos/leonardaustin/xbuild-cache-bench"}) {
						t.Fatal(args)
					}
					return []byte(tc.reply), tc.lookupErr
				}
				if !tc.wantDelete || calls != 2 || !slices.Equal(args, []string{"gh", "cache", "delete", "--all", "-R", "leonardaustin/xbuild-cache-bench"}) {
					t.Fatalf("unexpected command %v", args)
				}
				return nil, tc.deleteErr
			}, "trunk")
			if (err == nil) != (tc.wantDelete && tc.deleteErr == nil) || (calls == 2) != tc.wantDelete || calls == 0 {
				t.Fatalf("calls %d error %v", calls, err)
			}
		})
	}
}

func TestSchedule(t *testing.T) {
	for arm, want := range map[string][]int{"GH": {10, 10, 10, 10, 10, 4, 20}, "XB0": {11, 11, 11, 11, 11, 12, 20}, "XB1": {11, 11, 11, 11, 11, 12, 20}, "XB0.5": {2, 2, 2, 2, 2, 3, 5}} {
		batches, err := schedule(arm, "b")
		if err != nil || len(batches) != len(want) {
			t.Fatal(arm, err)
		}
		for i, batch := range batches {
			if len(batch) != want[i] {
				t.Fatal(arm, i, len(batch))
			}
			for _, c := range batch {
				if c.Arm != arm || c.Block != "b" || c.Scenario != "S"+string(rune('1'+i)) {
					t.Fatal(c)
				}
				if arm == "GH" && (c.Variant == "docker/xbuild" || !strings.HasPrefix(c.Runner, "ubuntu-")) {
					t.Fatal(c)
				}
			}
		}
	}
}

func TestSmokePlan(t *testing.T) {
	b, err := os.ReadFile("../plan.json")
	if err != nil {
		t.Fatal(err)
	}
	var p plan
	if err = json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Smoke, []cell{{"py/uv", "smoke", "smoke", "ubuntu-24.04", "GH", 0}, {"ts/pnpm", "smoke", "smoke", "ubuntu-24.04", "GH", 0}}) {
		t.Fatal(p.Smoke)
	}
}

func TestParseLog(t *testing.T) {
	c, s := parseLog([]byte("BENCH variant=ts/pnpm scenario=S3 block=b runner=xit-medium-x64 arm=XB0.5\nCache Size: ~8 MB (8388608 B)\nCache restored from key: private-value\ncache-hit=false\nPost job cleanup.\nCache Size: 7 MB (7340032 B)"))
	if c.Variant != "ts/pnpm" || c.Arm != "XB0.5" || s[0] != "partial" || s[2] != "8388608 B" || s[3] != "7340032 B" || strings.Contains(s[1], "private-value") {
		t.Fatal(c, s)
	}
}

func TestMissingDefault(t *testing.T) {
	_, err := lookup(func(...string) ([]byte, error) {
		return []byte(`{"full_name":"leonardaustin/xbuild-cache-bench","id":1513816065}`), nil
	})
	if err == nil {
		t.Fatal("accepted missing default branch")
	}
}

func TestSmokeLog(t *testing.T) {
	// Captured from the first GitHub-hosted smoke run.
	c, s := parseLog([]byte("BENCH variant=ts/pnpm scenario=smoke block=smoke runner=ubuntu-24.04 arm=GH\ncache-hit=false\nPost job cleanup.\nSent 11468800 of 89173910 (12.9%)\nSent 89173910 of 89173910 (100.0%)"))
	if c.Runner != "ubuntu-24.04" || c.Variant != "ts/pnpm" || c.Arm != "GH" {
		t.Errorf("marker: %+v", c)
	}
	if s[0] != "miss" || s[3] != "89173910 B" {
		t.Errorf("stats: %v", s)
	}
}
