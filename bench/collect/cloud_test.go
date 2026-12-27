package main

import (
	"strings"
	"testing"
	"time"
)

func TestCloudJoin(t *testing.T) {
	at := time.Unix(1700000000, 0)
	jobs := []job{{ID: 12, Labels: []string{"xit-medium-x64"}, times: times{at, at.Add(time.Minute)}}, {ID: 34, Labels: []string{"ubuntu-24.04"}}}
	calls := 0
	fake := func(args ...string) ([]byte, error) {
		calls++
		cmd := strings.Join(args, " ")
		if !strings.Contains(cmd, "--profile scratch --region eu-west-1") {
			t.Fatal("unexpected account")
		}
		switch calls {
		case 1, 3:
			if !strings.Contains(cmd, "--start-time 1699999820 --end-time 1700000240") || !strings.Contains(cmd, "display ") {
				t.Fatal("unexpected projection or window")
			}
			if calls == 1 && (!strings.Contains(cmd, "run_id=89") || !strings.Contains(cmd, "job_id=(12)")) {
				t.Fatal("wrong job filter")
			}
			if calls == 3 && !strings.Contains(cmd, "(slot|launch_id)=(abc)") {
				t.Fatal("wrong slot filter")
			}
			return []byte(`{"queryId":"q"}`), nil
		case 2:
			return []byte(`{"status":"Complete","results":[[{"field":"job_id","value":"12"},{"field":"slot","value":"abc"}]]}`), nil
		default:
			return []byte(`{"status":"Complete","results":[[{"field":"slot","value":"abc"},{"field":"at_ms","value":"1700000061000"},{"field":"hits_restored","value":"0"},{"field":"flush_outcome","value":"ok"}],[{"field":"launch_id","value":"abc"},{"field":"instance_type","value":"m6i.large"}]]}`), nil
		}
	}
	got, err := cloudWatch(fake, 89, jobs)
	if err != nil || calls != 4 || len(got) != 1 || got[12]["hits_restored"] != "0" || got[12]["flush_outcome"] != "ok" || got[12]["instance_type"] != "m6i.large" {
		t.Fatal("incorrect join", err)
	}
}

func TestBuildKitSummary(t *testing.T) {
	_, s := parseLog([]byte("BENCH variant=docker/xbuild scenario=S1 block=b runner=xit-medium-x64 arm=XB0\nimported=true cached_steps=6 solve_ms=12345"))
	if len(s) < 8 || s[4] != "6" || s[6] != "true" || s[7] != "12345" {
		t.Fatal("missing summary")
	}
}
