package main

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func wait(out, scenario, sha string, jobs []cell) error {
	base := filepath.Join(out, scenario)
	stdout, err := os.Create(base + ".json")
	if err != nil {
		return err
	}
	stderr, err := os.Create(base + ".err")
	if err != nil {
		_ = stdout.Close()
		return err
	}
	cmd := exec.Command("iddio", "ci", "wait", repo, "--sha", sha, "--json")
	cmd.Stdout, cmd.Stderr = stdout, stderr
	status := errors.Join(cmd.Run(), stdout.Close(), stderr.Close())
	data, err := os.ReadFile(base + ".json")
	if err != nil {
		return err
	}
	var w struct {
		SHA, Outcome   string
		HighestAttempt int
		Evidence       struct {
			CheckRunCount struct{ Complete bool }
			ActionsRuns   []struct {
				ID        int64 `json:"id,string"`
				Name, SHA string
			}
		}
	}
	if json.Unmarshal(data, &w) != nil || w.SHA != sha {
		return fmt.Errorf("invalid wait result, see %s.err", base)
	}
	for _, r := range w.Evidence.ActionsRuns {
		if r.Name == "Bench" && r.SHA == sha {
			if err = collect(out, r.ID, sha, jobs); err != nil {
				return err
			}
			if status != nil || w.Outcome != "pass" || w.HighestAttempt != 1 || !w.Evidence.CheckRunCount.Complete {
				return fmt.Errorf("unclean wait, see %s.json", base)
			}
			return nil
		}
	}
	return fmt.Errorf("no Bench run in %s.json", base)
}

type times struct {
	Start time.Time `json:"started_at"`
	End   time.Time `json:"completed_at"`
}
type job struct {
	Labels []string
	times
	ID               int64
	Name, Conclusion string
	Created          time.Time `json:"created_at"`
	SHA              string    `json:"head_sha"`
	Runner           string    `json:"runner_name"`
	Attempt          int       `json:"run_attempt"`
	Steps            []struct {
		times
		Name, Conclusion string
	}
}

func ms(a, b time.Time) string {
	if a.IsZero() || b.IsZero() {
		return ""
	}
	return strconv.FormatInt(b.Sub(a).Milliseconds(), 10)
}

var marker = regexp.MustCompile(`BENCH variant=([a-z/]+) scenario=([A-Za-z0-9]+) block=([A-Za-z0-9_.-]+) runner=([a-z0-9.-]+) arm=([A-Z0-9.]+)`)
var sent = regexp.MustCompile(`Sent ([0-9]+) of ([0-9]+) \(100(?:\.0+)?%\)`)
var size = regexp.MustCompile(`(?i)cache size:?\s*~?([\d.]+\s*[KMGT]?i?B)(?:\s*\(([0-9]+) B\))?`)
var signal = regexp.MustCompile(`(?i)cache-hit=(true|false)|cache (restored from key|not found|saved with key|hit|miss)|found cache for|cache restored successfully|cache entry not found|importing cache manifest|exporting cache`)
var cached = regexp.MustCompile(`#[0-9]+ CACHED\b`)
var kit = regexp.MustCompile(`imported=(true|false) cached_steps=([0-9]+) solve_ms=([0-9]+)`)
var digest = regexp.MustCompile(`\b[0-9a-f]{64}  (server|dist/assets/[a-zA-Z0-9_.-]+\.js)`)

func parseLog(log []byte) (cell, []string) {
	var c cell
	if m := marker.FindSubmatch(log); m != nil {
		c = cell{string(m[1]), string(m[2]), string(m[3]), string(m[4]), string(m[5]), 0}
	}
	// Only retain matched phrases and sizes. Never store arbitrary log lines.
	var hits, down, up, uploads, hashes []string
	save := false
	for _, line := range strings.Split(string(log), "\n") {
		if strings.Contains(line, "Post job cleanup.") {
			save = true
		}
		if s := signal.FindString(line); s != "" {
			hits = append(hits, s)
		}
		if m := sent.FindStringSubmatch(line); save && m != nil && m[1] == m[2] {
			uploads = append(uploads, m[1]+" B")
		}
		if m := size.FindStringSubmatch(line); m != nil {
			value := m[1]
			if m[2] != "" {
				value = m[2] + " B"
			}
			if save {
				up = append(up, value)
			} else {
				down = append(down, value)
			}
		}
		if h := digest.FindString(line); h != "" {
			hashes = append(hashes, h)
		}
	}
	if len(up) == 0 {
		up = uploads
	}
	evidence := strings.ToLower(strings.Join(hits, " | "))
	kind := ""
	switch {
	case strings.Contains(evidence, "cache-hit=true"):
		kind = "exact"
	case strings.Contains(evidence, "restored") && strings.Contains(evidence, "cache-hit=false"):
		kind = "partial"
	case strings.Contains(evidence, "restored"):
		kind = "restored"
	case strings.Contains(evidence, "not found") || strings.Contains(evidence, "cache-hit=false") || strings.Contains(evidence, "cache miss"):
		kind = "miss"
	}
	count := ""
	if strings.HasPrefix(c.Variant, "docker/") {
		count = strconv.Itoa(len(cached.FindAll(log, -1)))
	}
	imported, solve := "", ""
	if m := kit.FindSubmatch(log); m != nil {
		imported, count, solve = string(m[1]), string(m[2]), string(m[3])
	}
	return c, []string{kind, evidence, strings.Join(down, "|"), strings.Join(up, "|"), count, strings.Join(hashes, "|"), imported, solve}
}

var header = []string{"run_id", "job_id", "sha", "attempt", "variant", "scenario", "block", "runner", "arm", "runner_name", "conclusion", "queue_ms", "wall_ms", "steps_ms", "cache_hit", "cache_evidence", "download_sizes", "upload_sizes", "cached_steps", "artifact_sha256", "imported", "solve_ms", "started_ms", "ended_ms", "cloud_status"}

func collect(out string, id int64, sha string, expected []cell) (retErr error) {
	run := strconv.FormatInt(id, 10)
	data, err := invoke("gh", "api", "repos/"+repo+"/actions/runs/"+run+"/jobs?per_page=100")
	if err != nil {
		return err
	}
	var result struct {
		Total int `json:"total_count"`
		Jobs  []job
	}
	if json.Unmarshal(data, &result) != nil || result.Total != len(result.Jobs) || result.Total == 0 {
		return errors.New("incomplete jobs response")
	}
	f, err := os.OpenFile(filepath.Join(out, "jobs.csv"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	writer := csv.NewWriter(f)
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() == 0 {
		if err = writer.Write(append(header, cloudFields...)); err != nil {
			return err
		}
	}
	want := map[cell]int{}
	for _, c := range expected {
		c.Reader = 0 // Parallel readers share the same cache key and marker.
		want[c]++
	}
	var problem error
	cloud, cloudErr := cloudWatch(invoke, id, result.Jobs)
	if cloudErr != nil {
		fmt.Fprintln(os.Stderr, "CloudWatch:", cloudErr)
	}
	measured := 0
	for _, j := range result.Jobs {
		if j.Name == "plan" || j.Name == "publish" || j.Name == "measure" {
			continue
		}
		if j.Conclusion == "skipped" && j.Runner == "" {
			continue
		}
		jobID := strconv.FormatInt(j.ID, 10)
		log, fetch := invoke("gh", "api", "repos/"+repo+"/actions/jobs/"+jobID+"/logs")
		c, stats := parseLog(log)
		if fetch != nil || c.Variant == "" || j.Conclusion != "success" || j.Attempt != 1 || (sha != "" && (j.SHA != sha || want[c] == 0)) {
			problem = fmt.Errorf("incomplete or failed measurement in job %s: %v", jobID, fetch)
		}
		measured++
		want[c]--
		var steps []string
		for _, s := range j.Steps {
			if s.Conclusion != "skipped" {
				steps = append(steps, s.Name+"="+ms(s.Start, s.End))
			}
		}
		row := []string{run, jobID, j.SHA, strconv.Itoa(j.Attempt), c.Variant, c.Scenario, c.Block, c.Runner, c.Arm, j.Runner, j.Conclusion, ms(j.Created, j.Start), ms(j.Start, j.End), strings.Join(steps, " | ")}
		row = append(row, stats...)
		status := "n/a"
		if j.xbuildLabel() != "" {
			status = "missing"
			if cloudErr != nil {
				status = "error"
			} else if cloud[j.ID]["final_ms"] != "" {
				status = "final"
			}
		}
		row = append(row, epoch(j.Start), epoch(j.End), status)
		for _, k := range cloudFields {
			row = append(row, cloud[j.ID][k])
		}
		if err = writer.Write(row); err != nil {
			return err
		}
		fmt.Println(jobID, c.Variant, c.Runner, j.Conclusion)
	}
	writer.Flush()
	if err = writer.Error(); err != nil {
		return err
	}
	if measured == 0 || (expected != nil && measured != len(expected)) {
		return errors.New("unexpected number of measured jobs")
	}
	return problem
}

func epoch(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return strconv.FormatInt(t.UnixMilli(), 10)
}
