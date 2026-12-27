// Command collect runs one block in a disposable clone or reads an existing run.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const repo = "leonardaustin/xbuild-cache-bench"
const repoID = 1513816065
const planFile = "bench/plan.json"

type command func(...string) ([]byte, error)

func invoke(args ...string) ([]byte, error) {
	c := exec.Command(args[0], args[1:]...)
	out, err := c.Output()
	if err != nil {
		// Never include arguments, raw diagnostics, logs or response bodies.
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			status := regexp.MustCompile("HTTP [0-9]{3}").Find(exit.Stderr)
			return nil, fmt.Errorf("%s %s: %w (stderr %d bytes withheld, %s)", args[0], args[1], err, len(exit.Stderr), status)
		}
		return nil, err
	}
	return out, nil
}

func lookup(run command) (string, error) {
	data, err := run("gh", "api", "repos/"+repo)
	if err != nil {
		return "", err
	}
	var r struct {
		Name    string `json:"full_name"`
		ID      int64
		Default string `json:"default_branch"`
	}
	if err = json.Unmarshal(data, &r); err != nil {
		return "", errors.New("invalid repository response")
	}
	if r.Name != repo || r.ID != repoID || r.Default == "" {
		return "", errors.New("repository identity or default branch mismatch")
	}
	return r.Default, nil
}

func purge(run command, branch string) error {
	current, err := lookup(run)
	if err != nil {
		return err
	}
	if current != branch {
		return errors.New("default branch changed")
	}
	_, err = run("gh", "cache", "delete", "--all", "-R", repo)
	return err
}

type cell struct {
	Variant  string `json:"variant"`
	Scenario string `json:"scenario"`
	Block    string `json:"block"`
	Runner   string `json:"runner"`
	Arm      string `json:"arm"`
	Reader   int    `json:"reader,omitempty"`
}

type plan struct {
	Smoke []cell `json:"smoke"`
	Jobs  []cell `json:"jobs"`
	Warm  []cell `json:"warm,omitempty"`
}

func schedule(arm, block string) ([][]cell, error) {
	primary := "xit-medium-x64"
	cross := []string{"xit-large-x64", "xit-medium-ondemand-x64", "xit-medium-arm64"}
	switch arm {
	case "GH":
		primary = "ubuntu-24.04"
		cross = []string{"ubuntu-24.04-arm"}
	case "XB0", "XB1", "XB0.5":
	default:
		return nil, errors.New("invalid arm")
	}
	var batches [][]cell
	for _, scenario := range strings.Fields("S1 S2 S3 S4 S5 S6 S7") {
		var jobs []cell
		for _, v := range strings.Fields("py/pip py/uv py/poetry ts/npm ts/pnpm ts/yarn go/default go/nocache docker/gha docker/registry docker/xbuild") {
			if (arm == "GH" && v == "docker/xbuild") || (arm == "XB0.5" && !strings.HasPrefix(v, "go/")) {
				continue
			}
			labels := []string{primary}
			if scenario == "S6" || scenario == "S7" {
				switch v {
				case "py/uv", "ts/pnpm", "go/default", "docker/registry":
				default:
					continue
				}
				if scenario == "S6" {
					labels = cross
				} else {
					labels = []string{primary, primary, primary, primary, primary}
				}
			}
			for i, label := range labels {
				j := cell{v, scenario, block, label, arm, 0}
				if scenario == "S7" {
					j.Reader = i + 1
				}
				jobs = append(jobs, j)
			}
		}
		batches = append(batches, jobs)
	}
	return batches, nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() (retErr error) {
	arm := flag.String("arm", "GH", "GH, XB0, XB0.5 or XB1")
	dry := flag.Bool("dry-run", true, "preview only; explicitly set false to run one block")
	rotated := flag.Bool("epoch-rotated", false, "operator already rotated this block's XBuild epoch")
	existing := flag.Int64("run", 0, "read only this existing workflow run")
	dir := flag.String("out", "", "new directory for results and waiter files")
	flag.Parse()
	if flag.NArg() != 0 || *existing < 0 {
		return errors.New("unexpected arguments or invalid run ID")
	}
	branch, err := lookup(invoke)
	if err != nil {
		return err
	}
	block := fmt.Sprintf("%s-%d", *arm, time.Now().UnixNano())
	batches, err := schedule(*arm, block)
	if err != nil {
		return err
	}
	warm := batches[1]
	tail := batches[1:]
	rand.Shuffle(len(tail), func(i, j int) { tail[i], tail[j] = tail[j], tail[i] })
	if *existing == 0 {
		fmt.Printf("%s default %s, block %s, one GitHub cache purge before S1\n", repo, branch, block)
		if *arm != "GH" {
			fmt.Println("Operator: rotate the XBuild epoch for this bench repository before this block. Confirm with -epoch-rotated.")
			if !*dry && !*rotated {
				return errors.New("epoch rotation unconfirmed")
			}
		}
		if *dry {
			return json.NewEncoder(os.Stdout).Encode(batches)
		}
	}
	if *dir == "" {
		*dir = block
	}
	out, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	if err = os.Mkdir(out, 0700); err != nil {
		return err
	}
	if *existing != 0 {
		return collect(out, *existing, "", nil)
	}
	tmp, err := os.MkdirTemp("", "cache-bench-")
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(tmp)) }()
	if _, err = invoke("gh", "repo", "clone", repo, tmp, "--", "--branch", branch, "--single-branch"); err != nil {
		return err
	}
	if err = os.Chdir(tmp); err != nil {
		return err
	}
	original, err := os.ReadFile(planFile)
	if err != nil {
		return err
	}
	var p plan
	if err = json.Unmarshal(original, &p); err != nil {
		return err
	}
	if _, err = invoke("git", "apply", "--check", "bench/s4.patch"); err != nil {
		return err
	}
	if err = purge(invoke, branch); err != nil {
		return err
	}
	for _, jobs := range batches {
		scenario := jobs[0].Scenario
		pr := scenario != "S1" && scenario != "S2"
		head := branch
		if pr {
			head = "bench-pr/" + block + "-" + scenario
			if _, err = invoke("git", "switch", "-c", head, branch); err != nil {
				return err
			}
		}
		if scenario == "S2" {
			err = edit("README.md", nil, []byte("\nWarm run "+block+"\n"))
		} else {
			p.Jobs, p.Warm = jobs, nil
			if scenario == "S1" {
				p.Warm = warm
			}
			err = prepare(p)
		}
		if err != nil {
			return err
		}
		title := "bench " + scenario + " " + block
		sha, err := push(head, title)
		if err != nil {
			return err
		}
		if pr {
			if _, err = invoke("gh", "pr", "create", "-R", repo, "--base", branch, "--head", head, "--title", title, "--body", "Cache measurement only. Do not merge."); err != nil {
				return err
			}
		}
		fmt.Println(scenario, sha)
		if err = wait(out, scenario, sha, jobs); err != nil {
			return err
		}
		if pr {
			if _, err = invoke("gh", "pr", "close", head, "-R", repo); err != nil {
				return err
			}
			if _, err = invoke("git", "switch", branch); err != nil {
				return err
			}
		}
	}
	if err = os.WriteFile(planFile, original, 0644); err != nil {
		return err
	}
	_, err = push(branch, "Reset benchmark plan [skip ci]")
	return err
}

func edit(file string, old, replacement []byte) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if old == nil {
		data = append(data, replacement...)
	} else {
		if !bytes.Contains(data, old) {
			return fmt.Errorf("missing fixture marker in %s", file)
		}
		data = bytes.Replace(data, old, replacement, 1)
	}
	return os.WriteFile(file, data, 0644)
}

func prepare(p plan) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(planFile, append(data, '\n'), 0644); err != nil {
		return err
	}
	switch scenario := p.Jobs[0].Scenario; scenario {
	case "S3", "S5":
		for _, path := range []string{"go/main.go", "py/service.py", "ts/src/data.ts"} {
			old, replacement := []byte(`"base"`), []byte(`"S5"`)
			if scenario == "S3" {
				// Change the source without changing the compiled output.
				old, replacement = nil, []byte("\n// PR baseline\n")
				if strings.HasSuffix(path, ".py") {
					replacement = []byte("\n# PR baseline\n")
				}
			}
			if err = edit(path, old, replacement); err != nil {
				return err
			}
		}
	case "S4":
		_, err = invoke("git", "apply", "bench/s4.patch")
	}
	return err
}

func push(head, title string) (string, error) {
	if _, err := invoke("git", "-c", "user.name=Leonard Austin", "-c", "user.email=leonardaustin@users.noreply.github.com", "commit", "-am", title); err != nil {
		return "", err
	}
	b, err := invoke("git", "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(string(b))
	if !regexp.MustCompile("^[a-f0-9]{40}$").MatchString(sha) {
		return "", errors.New("invalid commit SHA")
	}
	_, err = invoke("git", "push", "origin", sha+":refs/heads/"+head)
	return sha, err
}
