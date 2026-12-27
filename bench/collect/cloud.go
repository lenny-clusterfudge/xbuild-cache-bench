package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var cloudFields = strings.Fields("restore_ms flush_ms flush_outcome hits misses hits_restored bytes_down bytes_up image_id arch pack_ms upload_ms flush_budget_ms restore_stage restore_reason stats_incomplete instance_type receipt_ms final_ms")
var slotID = regexp.MustCompile("^[A-Za-z0-9_-]+$")
var safeValue = regexp.MustCompile("^[a-zA-Z0-9_.-]+$")

type record map[string]string

// Request only named fields. The slot is the join key, never part of the CSV.
func insights(call command, start, end int64, query string) ([]record, error) {
	aws := func(op string, args ...string) ([]byte, error) {
		return call(append([]string{"aws", "logs", op, "--profile", "scratch", "--region", "eu-west-1", "--output", "json", "--no-cli-pager"}, args...)...)
	}
	data, err := aws("start-query", "--log-group-name", "/ecs/xit-xbuild", "--start-time", fmt.Sprint(start), "--end-time", fmt.Sprint(end), "--query-string", query)
	if err != nil {
		return nil, err
	}
	var q struct{ QueryID string }
	if json.Unmarshal(data, &q) != nil || q.QueryID == "" {
		return nil, errors.New("missing Insights query ID")
	}
	for i := 0; i < 30; i++ {
		data, err = aws("get-query-results", "--query-id", q.QueryID)
		if err != nil {
			return nil, err
		}
		var reply struct {
			Status  string
			Results [][]struct{ Field, Value string }
		}
		if json.Unmarshal(data, &reply) != nil {
			return nil, errors.New("invalid Insights response")
		}
		switch reply.Status {
		case "Running", "Scheduled":
			time.Sleep(2 * time.Second)
			continue
		case "Complete":
		default:
			return nil, errors.New("log query failed")
		}
		var rows []record
		for _, fields := range reply.Results {
			r := record{}
			for _, f := range fields {
				if f.Field != "@ptr" && safeValue.MatchString(f.Value) {
					r[f.Field] = f.Value
				}
			}
			rows = append(rows, r)
		}
		return rows, nil
	}
	return nil, errors.New("log query timed out")
}

func projections(fields []string) string {
	var b strings.Builder
	for _, key := range fields {
		fmt.Fprintf(&b, " | parse @message /\\b%s=(?<%s>[a-zA-Z0-9_.-]+)/", key, key)
	}
	return b.String()
}

// Finals lack run_id and job_id. First select only this run's job-to-slot
// mappings, then look up their final reports and launch receipts together.
func cloudWatch(call command, run int64, jobs []job) (map[int64]record, error) {
	result := map[int64]record{}
	var ids []string
	var start, end time.Time
	wanted := map[int64]bool{}
	for _, j := range jobs {
		if !strings.HasPrefix(j.xbuildLabel(), "xit-") || j.Start.IsZero() {
			continue
		}
		ids = append(ids, strconv.FormatInt(j.ID, 10))
		wanted[j.ID] = true
		if start.IsZero() || j.Start.Before(start) {
			start = j.Start
		}
		if j.End.After(end) {
			end = j.End
		}
	}
	if len(ids) == 0 {
		return result, nil
	}
	from, to := start.Unix()-180, min(end.Unix()+180, time.Now().Unix())
	query := fmt.Sprintf("filter @message like /xbuild\\.cache_vend / and @message like /\\brun_id=%d\\b/ and @message like /\\bjob_id=(%s)\\b/ and @message like /\\brepo=%d\\b/ and @message like /code=ok\\b/", run, strings.Join(ids, "|"), repoID)
	links, err := insights(call, from, to, query+projections([]string{"slot", "job_id"})+" | display slot, job_id")
	if err != nil {
		return nil, err
	}
	bySlot := map[string]int64{}
	var slots []string
	for _, r := range links {
		id, e := strconv.ParseInt(r["job_id"], 10, 64)
		slot := r["slot"]
		if e != nil || !wanted[id] || !slotID.MatchString(slot) {
			return nil, errors.New("invalid job mapping")
		}
		if prev, ok := bySlot[slot]; ok {
			if prev != id {
				return nil, errors.New("ambiguous slot mapping")
			}
			continue
		}
		if result[id] != nil {
			return nil, errors.New("ambiguous job mapping")
		}
		bySlot[slot] = id
		slots = append(slots, slot)
		result[id] = record{}
	}
	if len(slots) == 0 {
		return result, nil
	}
	fields := append([]string{"slot", "launch_id"}, cloudFields[:len(cloudFields)-2]...)
	query = "filter @message like /\\b(slot|launch_id)=(" + strings.Join(slots, "|") + ")\\b/ and ((@message like /xbuild\\.cache / and @message like /code=final\\b/) or @message like /xbuild\\.receipt /)"
	rows, err := insights(call, from, to, query+projections(fields)+" | fields toMillis(@timestamp) as at_ms | display at_ms, "+strings.Join(fields, ", "))
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		slot, key := r["slot"], "final_ms"
		if slot == "" {
			slot, key = r["launch_id"], "receipt_ms"
		}
		dst := result[bySlot[slot]]
		if dst == nil {
			continue
		}
		dst[key] = r["at_ms"]
		if key == "receipt_ms" {
			dst["instance_type"] = r["instance_type"]
			continue
		}
		for _, k := range cloudFields {
			if r[k] != "" {
				dst[k] = r[k]
			}
		}
	}
	return result, nil
}

func (j job) xbuildLabel() string {
	for _, l := range j.Labels {
		if strings.HasPrefix(l, "xit-") {
			return l
		}
	}
	return ""
}
