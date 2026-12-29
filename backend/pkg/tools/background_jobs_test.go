package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBackgroundJobs_StartAssignsSequentialIDsKindsAndCappedTTL(t *testing.T) {
	jobs := newBackgroundJobs()
	now := time.Unix(1766500000, 0)

	cases := []struct {
		name       string
		command    string
		outputFile string
		timeout    time.Duration
		wantID     string
		wantKind   BackgroundJobKind
		wantOutput string
		wantTTL    time.Duration
	}{
		{
			name:       "a cracking tool defaults its output path and TTL",
			command:    "hydra -l admin -P rockyou.txt ssh://10.0.0.1",
			wantID:     "bg-1",
			wantKind:   BackgroundJobKindCracking,
			wantOutput: "/work/jobs/bg-1.log",
			wantTTL:    backgroundJobMaxTTL,
		},
		{
			name:       "a scan keeps the requested output and caps an excessive TTL",
			command:    "nmap -p- 10.0.0.1",
			outputFile: "/work/results/scan.log",
			timeout:    45 * time.Minute,
			wantID:     "bg-2",
			wantKind:   BackgroundJobKindScan,
			wantOutput: "/work/results/scan.log",
			wantTTL:    backgroundJobMaxTTL,
		},
		{
			name:       "hashcat is cracking and keeps a shorter TTL",
			command:    "hashcat -m 0 -a 0 hashes.txt wl.txt",
			timeout:    5 * time.Minute,
			wantID:     "bg-3",
			wantKind:   BackgroundJobKindCracking,
			wantOutput: "/work/jobs/bg-3.log",
			wantTTL:    5 * time.Minute,
		},
		{
			name:       "medusa is cracking",
			command:    "medusa -h 10.0.0.1 -u admin -P wl.txt -M ssh",
			wantID:     "bg-4",
			wantKind:   BackgroundJobKindCracking,
			wantOutput: "/work/jobs/bg-4.log",
			wantTTL:    backgroundJobMaxTTL,
		},
		{
			name:       "john is cracking",
			command:    "john --wordlist=rockyou.txt hashes.txt",
			wantID:     "bg-5",
			wantKind:   BackgroundJobKindCracking,
			wantOutput: "/work/jobs/bg-5.log",
			wantTTL:    backgroundJobMaxTTL,
		},
		{
			name:       "an unrelated detached command is a scan by default",
			command:    "tcpdump -c 100",
			wantID:     "bg-6",
			wantKind:   BackgroundJobKindScan,
			wantOutput: "/work/jobs/bg-6.log",
			wantTTL:    backgroundJobMaxTTL,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			job := jobs.Start(tc.command, tc.outputFile, tc.timeout, nil, nil, now)

			assert.Equal(t, tc.wantID, job.ID)
			assert.Equal(t, tc.wantKind, job.Kind)
			assert.Equal(t, tc.wantTTL, job.Timeout)
			assert.Equal(t, tc.wantOutput, job.OutputFile)
			assert.Equal(t, now, job.StartedAt)
			assert.False(t, job.Finished)
		})
	}
}

func TestBackgroundJobs_StartCapsAZeroOrNegativeTTL(t *testing.T) {
	jobs := newBackgroundJobs()
	now := time.Unix(1766500000, 0)

	assert.Equal(t, backgroundJobMaxTTL, jobs.Start("nmap 10.0.0.1", "", 0, nil, nil, now).Timeout)
	assert.Equal(t, backgroundJobMaxTTL, jobs.Start("nmap 10.0.0.1", "", -time.Minute, nil, nil, now).Timeout)
}

func TestBackgroundJobs_FinishKeepsTheTailAndIsIdempotent(t *testing.T) {
	jobs := newBackgroundJobs()
	started := time.Unix(1766500000, 0)
	job := jobs.Start("hashcat hash wl", "", time.Minute, nil, nil, started)

	output := strings.Repeat("x", 3000) + "final-cracked-password"
	jobs.Finish(job.ID, output, true, started.Add(90*time.Second))

	// A second completion (the error path of a detached call) must not overwrite the first.
	jobs.Finish(job.ID, "late failure", false, started.Add(2*time.Minute))

	reports := jobs.CollectReports(nil, nil)
	require.Len(t, reports, 1)
	report := reports[0]
	assert.Equal(t, job.ID, report.ID)
	assert.Equal(t, BackgroundJobKindCracking, report.Kind)
	assert.Equal(t, "hashcat hash wl", report.Command)
	assert.Equal(t, job.OutputFile, report.OutputFile)
	assert.Equal(t, 90*time.Second, report.Duration)
	assert.True(t, report.Succeeded)
	assert.Len(t, []rune(report.TailOutput), backgroundJobTailLimit)
	assert.True(t, strings.HasSuffix(report.TailOutput, "final-cracked-password"))
}

func TestBackgroundJobs_FinishUnknownIDIsANoOp(t *testing.T) {
	jobs := newBackgroundJobs()
	assert.NotPanics(t, func() {
		jobs.Finish("bg-404", "output", true, time.Now())
	})
	assert.Empty(t, jobs.Running())
	assert.Empty(t, jobs.CollectReports(nil, nil))
}

func TestBackgroundJobs_CollectReportsReturnsEachFinishedJobOnce(t *testing.T) {
	jobs := newBackgroundJobs()
	started := time.Unix(1766500000, 0)
	jobs.now = func() time.Time { return started }
	first := jobs.Start("nmap -p- 10.0.0.1", "", time.Minute, nil, nil, started)
	second := jobs.Start("hydra ssh://10.0.0.1", "", time.Minute, nil, nil, started)

	jobs.Finish(first.ID, "open 22/tcp", true, started.Add(30*time.Second))

	reports := jobs.CollectReports(nil, nil)
	require.Len(t, reports, 1)
	assert.Equal(t, first.ID, reports[0].ID)
	assert.True(t, reports[0].Succeeded)
	assert.Empty(t, jobs.CollectReports(nil, nil), "a reported job must not be reported again")

	jobs.Finish(second.ID, "login found", false, started.Add(45*time.Second))
	reports = jobs.CollectReports(nil, nil)
	require.Len(t, reports, 1)
	assert.Equal(t, second.ID, reports[0].ID)
	assert.False(t, reports[0].Succeeded)
	assert.Equal(t, 45*time.Second, reports[0].Duration)
}

func TestBackgroundJobs_CollectReportsSettlesAnExpiredJobOnce(t *testing.T) {
	jobs := newBackgroundJobs()
	started := time.Unix(1766500000, 0)
	now := started
	jobs.now = func() time.Time { return now }

	job := jobs.Start("hashcat hash wl", "", time.Minute, nil, nil, started)

	now = started.Add(30 * time.Second)
	assert.Empty(t, jobs.CollectReports(nil, nil), "a running job within its TTL is not reported")

	now = started.Add(2 * time.Minute)
	reports := jobs.CollectReports(nil, nil)
	require.Len(t, reports, 1)
	assert.Equal(t, job.ID, reports[0].ID)
	assert.True(t, reports[0].Expired)
	assert.False(t, reports[0].Succeeded)
	assert.Empty(t, jobs.CollectReports(nil, nil), "an expired job is reported once")
}

func TestBackgroundJobs_OwnedByReturnsAllOwnerJobsAndFlagsExpired(t *testing.T) {
	jobs := newBackgroundJobs()
	started := time.Unix(1766500000, 0)
	now := started
	jobs.now = func() time.Time { return now }

	taskID, subtaskID := int64(7), int64(9)
	owned := jobs.Start("nmap -p- 10.0.0.1", "", time.Minute, &taskID, &subtaskID, started)
	jobs.Start("nmap -p- 10.0.0.2", "", time.Minute, &taskID, nil, started)

	got := jobs.OwnedBy(&taskID, &subtaskID)
	require.Len(t, got, 1)
	assert.Equal(t, owned.ID, got[0].ID)
	assert.False(t, got[0].Expired)

	now = started.Add(2 * time.Minute)
	got = jobs.OwnedBy(&taskID, &subtaskID)
	require.Len(t, got, 1)
	assert.True(t, got[0].Expired)
}

func TestBackgroundJobs_RunningListsUnfinishedJobs(t *testing.T) {
	jobs := newBackgroundJobs()
	started := time.Unix(1766500000, 0)
	first := jobs.Start("nmap -p- 10.0.0.1", "", time.Minute, nil, nil, started)
	second := jobs.Start("hydra ssh://10.0.0.1", "", time.Minute, nil, nil, started)
	jobs.Finish(first.ID, "done", true, started.Add(time.Second))

	running := jobs.Running()
	require.Len(t, running, 1)
	assert.Equal(t, second.ID, running[0].ID)
}

func TestBackgroundJobs_SummaryIsCompactAndListsRunningAndFinishedJobs(t *testing.T) {
	jobs := newBackgroundJobs()
	assert.Empty(t, jobs.Summary(), "an empty registry renders nothing")

	started := time.Now().Add(-10 * time.Second)
	first := jobs.Start("hydra -l admin -P rockyou.txt ssh://10.0.0.1", "", 5*time.Minute, nil, nil, started)
	second := jobs.Start("nmap -p- 10.0.0.1", "/work/results/scan.log", 2*time.Minute, nil, nil, started)
	jobs.Finish(second.ID, "22/tcp open\n80/tcp open", true, started.Add(30*time.Second))

	summary := jobs.Summary()
	assert.True(t, strings.HasPrefix(summary, "<background_jobs>\n"), "got %q", summary)
	assert.True(t, strings.HasSuffix(summary, "</background_jobs>"), "got %q", summary)
	assert.Contains(t, summary, "id="+first.ID+" kind=cracking state=running")
	assert.Contains(t, summary, "/5m0s")
	assert.Contains(t, summary, "command=\"hydra -l admin -P rockyou.txt ssh://10.0.0.1\"")
	assert.Contains(t, summary, "output=/work/jobs/"+first.ID+".log")
	assert.Contains(t, summary, "id="+second.ID+" kind=scan state=finished ok 30s")
	assert.Contains(t, summary, "output=/work/results/scan.log")
	assert.Contains(t, summary, "tail=\"22/tcp open 80/tcp open\"")
}

func TestBackgroundJobs_SummaryCapsTheNumberOfJobsAndTruncatesLongText(t *testing.T) {
	jobs := newBackgroundJobs()
	started := time.Unix(1766500000, 0)
	for range 12 {
		jobs.Start("nmap -p- 10.0.0.1 "+strings.Repeat("a", 400), "", time.Minute, nil, nil, started)
	}

	summary := jobs.Summary()
	assert.NotContains(t, summary, "id=bg-1 ", "the oldest jobs are left out of the prompt summary")
	assert.NotContains(t, summary, "id=bg-2 ")
	assert.Contains(t, summary, "id=bg-3 ")
	assert.Contains(t, summary, "id=bg-12 ")
	assert.Equal(t, backgroundJobMaxSummaryJobs+1, strings.Count(summary, "\n"),
		"one line per job plus the opening tag newline")

	for _, line := range strings.Split(summary, "\n") {
		if strings.HasPrefix(line, "- id=") {
			assert.Contains(t, line, "...", "a long command must be truncated")
			assert.Less(t, len(line), 400, "each line must stay compact")
		}
	}
}

func TestBackgroundJobs_RegistryDropsTheOldestFinishedJobWhenExceedingTheBound(t *testing.T) {
	jobs := newBackgroundJobs()
	started := time.Unix(1766500000, 0)

	for range backgroundJobMaxJobs {
		jobs.Start("nmap -p- 10.0.0.1", "", time.Minute, nil, nil, started)
	}
	require.Len(t, jobs.jobs, backgroundJobMaxJobs)

	jobs.Finish("bg-1", "", true, started.Add(time.Second))
	overflow := jobs.Start("hydra ssh://10.0.0.1", "", time.Minute, nil, nil, started)

	require.Len(t, jobs.jobs, backgroundJobMaxJobs)
	assert.Equal(t, overflow.ID, jobs.jobs[len(jobs.jobs)-1].ID)
	assert.Equal(t, "bg-2", jobs.jobs[0].ID, "the oldest finished job is dropped first")

	// With every job still running, the oldest one is dropped so the bound still holds.
	runningJobs := newBackgroundJobs()
	for range backgroundJobMaxJobs {
		runningJobs.Start("nmap -p- 10.0.0.1", "", time.Minute, nil, nil, started)
	}
	last := runningJobs.Start("hydra ssh://10.0.0.1", "", time.Minute, nil, nil, started)
	require.Len(t, runningJobs.jobs, backgroundJobMaxJobs)
	assert.Equal(t, last.ID, runningJobs.jobs[len(runningJobs.jobs)-1].ID)
	assert.Equal(t, "bg-2", runningJobs.jobs[0].ID)
}

func TestTerminal_BackgroundJobCommandWrapsTheCommandWithTimeoutAndNice(t *testing.T) {
	assert.Equal(t,
		"timeout 90s nice -n 10 bash -o pipefail -c 'hydra -l admin -P rockyou.txt ssh://10.0.0.1' < /dev/null",
		backgroundJobCommand("hydra -l admin -P rockyou.txt ssh://10.0.0.1", 90*time.Second))
	assert.Equal(t,
		"timeout 1s nice -n 10 bash -o pipefail -c 'john --wordlist='\\''wl'\\'' h' < /dev/null",
		backgroundJobCommand("john --wordlist='wl' h", 0),
		"a sub-second TTL still yields a valid timeout and single quotes survive")
}

func TestTerminal_Handle_TracksALongRunningDetachedCommandAsABackgroundJob(t *testing.T) {
	jobs := newBackgroundJobs()
	mock := &fakeDockerClient{
		isRunning:      true,
		execCreateResp: client.ExecCreateResult{ID: "exec-job"},
		// Outlasts the quick check so the call returns while the command runs.
		attachDelay:  2 * time.Second,
		attachOutput: []byte("cracked"),
		inspectResp:  client.ExecInspectResult{ExitCode: 0},
	}
	term := terminalFor(mock, &recordingTermLog{})
	term.jobs = jobs

	result, err := term.Handle(t.Context(), TerminalToolName, json.RawMessage(
		`{"input":"hydra -l admin -P rockyou.txt ssh://10.0.0.1","cwd":"/work","detach":true,"output_file":"","timeout":3600,"message":"m"}`))

	require.NoError(t, err)
	assert.Contains(t, result, "Command started in background")
	assert.Contains(t, result, "BACKGROUND_JOB_STARTED id=bg-1 kind=cracking output=/work/jobs/bg-1.log ttl=20m0s")

	payload := mock.execCreated.Cmd[len(mock.execCreated.Cmd)-1]
	assert.Contains(t, payload, "timeout 1200s nice -n 10 bash -o pipefail -c")
	assert.Contains(t, payload, "hydra -l admin -P rockyou.txt ssh://10.0.0.1")
	assert.Contains(t, payload, "/work/jobs/bg-1.log")

	running := jobs.Running()
	require.Len(t, running, 1)
	assert.Equal(t, "bg-1", running[0].ID)
	assert.Equal(t, BackgroundJobKindCracking, running[0].Kind)
	assert.Equal(t, backgroundJobMaxTTL, running[0].Timeout)

	// Let the detached goroutine finish so the job reports its result.
	deadline := time.Now().Add(5 * time.Second)
	for len(jobs.CollectReports(nil, nil)) == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	assert.Empty(t, jobs.Running(), "the job must be finished once the command ends")
}

func TestTerminal_Handle_ReturnsTheOutputWhenATrackedJobFinishesBeforeTheQuickCheck(t *testing.T) {
	jobs := newBackgroundJobs()
	mock := &fakeDockerClient{
		isRunning:      true,
		execCreateResp: client.ExecCreateResult{ID: "exec-job-fast"},
		attachOutput:   []byte("root flag found"),
		inspectResp:    client.ExecInspectResult{ExitCode: 0},
	}
	term := terminalFor(mock, &recordingTermLog{})
	term.jobs = jobs

	result, err := term.Handle(t.Context(), TerminalToolName, json.RawMessage(
		`{"input":"john --wordlist=wl hashes.txt","cwd":"/work","detach":true,"timeout":300,"message":"m"}`))

	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(result, "BACKGROUND_JOB_STARTED id=bg-1 "),
		"a tracked job finished before the quick check still reports its start marker: %q", result)
	assert.Contains(t, result, "kind=cracking")
	assert.Contains(t, result, "output=/work/jobs/bg-1.log")
	assert.Contains(t, result, "root flag found")
	assert.Empty(t, jobs.Running())

	reports := jobs.CollectReports(nil, nil)
	require.Len(t, reports, 1)
	assert.Equal(t, "bg-1", reports[0].ID)
	assert.True(t, reports[0].Succeeded)
	assert.Contains(t, reports[0].TailOutput, "root flag found")
}

func TestTerminal_Handle_UntrackedDetachedCommandReturnsPlainOutputWhenItFinishesFast(t *testing.T) {
	mock := &fakeDockerClient{
		isRunning:      true,
		execCreateResp: client.ExecCreateResult{ID: "exec-untracked-fast"},
		attachOutput:   []byte("scan done"),
		inspectResp:    client.ExecInspectResult{ExitCode: 0},
	}
	term := terminalFor(mock, &recordingTermLog{})

	result, err := term.Handle(t.Context(), TerminalToolName, json.RawMessage(
		`{"input":"nmap -p 80 10.0.0.1","cwd":"/work","detach":true,"timeout":300,"message":"m"}`))

	require.NoError(t, err)
	assert.NotContains(t, result, "BACKGROUND_JOB_STARTED", "an untracked job keeps returning its plain output")
	assert.Contains(t, result, "scan done")
}

func TestTerminal_Handle_DoesNotTrackADetachedCommandThatIsNotLongRunning(t *testing.T) {
	jobs := newBackgroundJobs()
	mock := &fakeDockerClient{
		isRunning:      true,
		execCreateResp: client.ExecCreateResult{ID: "exec-listener"},
		attachOutput:   []byte("listening"),
		inspectResp:    client.ExecInspectResult{ExitCode: 0},
	}
	term := terminalFor(mock, &recordingTermLog{})
	term.jobs = jobs

	result, err := term.Handle(t.Context(), TerminalToolName, json.RawMessage(
		`{"input":"nc -lvnp 4444","cwd":"/work","detach":true,"timeout":60,"message":"m"}`))

	require.NoError(t, err)
	assert.NotContains(t, result, "BACKGROUND_JOB_STARTED")
	assert.Empty(t, jobs.jobs)
}

func TestTerminal_Handle_FinishesTheTrackedJobWhenTheCommandNeverStarts(t *testing.T) {
	jobs := newBackgroundJobs()
	mock := &fakeDockerClient{
		isRunning:      false,
		execCreateResp: client.ExecCreateResult{ID: "exec-never"},
	}
	term := terminalFor(mock, &recordingTermLog{})
	term.jobs = jobs

	result, err := term.Handle(t.Context(), TerminalToolName, json.RawMessage(
		`{"input":"nmap -p- 10.0.0.1","cwd":"/work","detach":true,"timeout":300,"message":"m"}`))

	require.NoError(t, err, "a tool failure is a soft response")
	assert.Contains(t, result, "handled with error")
	assert.Empty(t, jobs.Running(), "the job must not stay running when the command never started")

	reports := jobs.CollectReports(nil, nil)
	require.Len(t, reports, 1)
	assert.False(t, reports[0].Succeeded)
}

func TestFlowToolsExecutor_BackgroundJobsHelpersDelegateToTheRegistry(t *testing.T) {
	var nilFte *flowToolsExecutor
	assert.Empty(t, nilFte.BackgroundJobsSummary())
	assert.Nil(t, nilFte.CollectBackgroundJobReports(nil, nil))

	jobs := newBackgroundJobs()
	fte := &flowToolsExecutor{backgroundJobs: jobs}
	job := jobs.Start("nmap -p- 10.0.0.1", "", time.Minute, nil, nil, time.Now())
	assert.Contains(t, fte.BackgroundJobsSummary(), job.ID)

	jobs.Finish(job.ID, "done", true, time.Now())
	reports := fte.CollectBackgroundJobReports(nil, nil)
	require.Len(t, reports, 1)
	assert.Equal(t, job.ID, reports[0].ID)
	assert.Nil(t, fte.CollectBackgroundJobReports(nil, nil))
}

func TestTerminal_WithBackgroundJobsOptionSharesTheRegistry(t *testing.T) {
	jobs := newBackgroundJobs()
	term, ok := NewTerminalTool(1, nil, nil, 7, "c", "", &fakeDockerClient{}, &recordingTermLog{},
		time.Minute, false, WithBackgroundJobs(jobs)).(*terminal)
	require.True(t, ok)
	assert.Same(t, jobs, term.jobs)

	plain, ok := NewTerminalTool(1, nil, nil, 7, "c", "", &fakeDockerClient{}, &recordingTermLog{},
		time.Minute, false, nil).(*terminal)
	require.True(t, ok)
	assert.Nil(t, plain.jobs)
}

func TestBackgroundJobs_InvocationDetectionIgnoresArgumentsAndWrappers(t *testing.T) {
	cases := []struct {
		name         string
		command      string
		wantLong     bool
		wantCracking bool
		wantInner    time.Duration
		wantBounded  bool
	}{
		{
			name:     "bg-8 and bg-9 poll a running hydra from echo, cat and ps",
			command:  `sleep 45; echo "=== hydra still running? ==="; cat /work/jobs/bg-1.log; ps aux | grep "[h]ydra"`,
			wantLong: false,
		},
		{
			name:     "bg-4 and bg-5 check ffuf and hydra with echo and pgrep",
			command:  `echo "=== FFUF results ==="; pgrep -af "ffuf|hydra"; tail -20 /work/jobs/bg-4.log`,
			wantLong: false,
		},
		{
			name:     "the tool name quoted in an echo is not an invocation",
			command:  `echo "timeout 300 nmap -p- 10.0.0.1"`,
			wantLong: false,
		},
		{
			name:     "grepping a scan log is not a scan",
			command:  `grep -i hydra /work/jobs/bg-2.log`,
			wantLong: false,
		},
		{
			name:     "reading a scan log is not a scan",
			command:  `cat /work/nmap.log`,
			wantLong: false,
		},
		{
			name:     "a loop over result files only echoes names",
			command:  `for f in /work/results/*; do echo "=== ffuf $f ==="; done`,
			wantLong: false,
		},
		{
			name:     "a conditional pgrep probe is not an invocation",
			command:  `if pgrep -f hydra >/dev/null; then echo running; fi`,
			wantLong: false,
		},
		{
			name:     "command -v only tests existence",
			command:  `command -v hydra`,
			wantLong: false,
		},
		{
			name:        "bg-1 pipelines a bounded nmap into tail",
			command:     `timeout -s KILL 300 nmap -p- 10.129.6.17 -oN /work/results/nmap_full.txt | tail -50`,
			wantLong:    true,
			wantInner:   300 * time.Second,
			wantBounded: true,
		},
		{
			name:        "bg-2 wraps nmap with a 420 second timeout",
			command:     `timeout 420 nmap -sV -p 1-65535 10.129.6.17`,
			wantLong:    true,
			wantInner:   420 * time.Second,
			wantBounded: true,
		},
		{
			name:        "bg-3 runs a bounded nmap in a multi-command script",
			command:     `mkdir -p /work/results && timeout -s KILL 90 nmap -sV -p 1-1000 10.129.6.17 -oN /work/results/nmap.txt; cat /work/results/nmap.txt`,
			wantLong:    true,
			wantInner:   90 * time.Second,
			wantBounded: true,
		},
		{
			name:         "bg-6 runs hydra with a 90 second timeout",
			command:      `timeout -s KILL 90 hydra -l admin -P /usr/share/wordlists/rockyou.txt ssh://10.129.6.17`,
			wantLong:     true,
			wantCracking: true,
			wantInner:    90 * time.Second,
			wantBounded:  true,
		},
		{
			name:         "bg-7 pipelines hydra into tail",
			command:      `timeout -s KILL 90 hydra -l admin -P /usr/share/wordlists/rockyou.txt ssh://10.129.6.17 2>&1 | tail -20`,
			wantLong:     true,
			wantCracking: true,
			wantInner:    90 * time.Second,
			wantBounded:  true,
		},
		{
			name:        "bg-10 runs ffuf with a 190 second timeout",
			command:     `timeout -s KILL 190 ffuf -w /usr/share/wordlists/dirb/common.txt -u http://10.129.6.17/FUZZ -o /work/results/ffuf.json`,
			wantLong:    true,
			wantInner:   190 * time.Second,
			wantBounded: true,
		},
		{
			name:        "sudo and timeout wrappers still expose the tool",
			command:     `sudo -u root timeout -s KILL 300 nmap -p- 10.0.0.1`,
			wantLong:    true,
			wantInner:   300 * time.Second,
			wantBounded: true,
		},
		{
			name:         "env, assignments and nice wrappers still expose hydra",
			command:      `FOO=bar env BAR=baz nice -n 10 hydra -l admin -P wl.txt 10.0.0.1`,
			wantLong:     true,
			wantCracking: true,
		},
		{
			name:        "stdbuf wrapper still exposes nmap with its timeout",
			command:     `stdbuf -oL timeout 300 nmap -p- 10.0.0.1`,
			wantLong:    true,
			wantInner:   300 * time.Second,
			wantBounded: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantLong, invokesLongRunningTool(tc.command))
			assert.Equal(t, tc.wantCracking, invokesCrackingTool(tc.command))
			inner, bounded := longRunningInnerTimeout(tc.command)
			assert.Equal(t, tc.wantInner, inner)
			assert.Equal(t, tc.wantBounded, bounded)
		})
	}
}

func TestBackgroundJobs_ClassifyRequiresARealCrackingInvocation(t *testing.T) {
	assert.Equal(t, BackgroundJobKindScan,
		classifyBackgroundJobKind(`sleep 10; echo "hydra still running?"; ps aux | grep hydra`))
	assert.Equal(t, BackgroundJobKindScan, classifyBackgroundJobKind(`echo hashcat`))
	assert.Equal(t, BackgroundJobKindCracking,
		classifyBackgroundJobKind(`timeout -s KILL 90 hydra -l admin -P wl.txt ssh://10.0.0.1`))
	assert.Equal(t, BackgroundJobKindCracking,
		classifyBackgroundJobKind(`john --wordlist=rockyou.txt hashes.txt`))
}

func TestBackgroundJobs_CollectReportsFiltersByOwnerAndLeavesOthersPending(t *testing.T) {
	jobs := newBackgroundJobs()
	started := time.Unix(1766500000, 0)
	taskID, otherTaskID := int64(1), int64(2)
	subtaskA, subtaskB := int64(10), int64(11)

	jobA := jobs.Start("nmap -p- 10.0.0.1", "", time.Minute, &taskID, &subtaskA, started)
	jobB := jobs.Start("hydra ssh://10.0.0.1", "", time.Minute, &taskID, &subtaskB, started)
	jobC := jobs.Start("ffuf -u http://10.0.0.1/FUZZ", "", time.Minute, &otherTaskID, &subtaskA, started)
	jobNil := jobs.Start("john hashes.txt", "", time.Minute, nil, nil, started)
	for _, job := range []string{jobA.ID, jobB.ID, jobC.ID, jobNil.ID} {
		jobs.Finish(job, "done", true, started.Add(time.Second))
	}

	// Same values, different pointer: ownership is compared by value.
	requesterTask, requesterSubtask := int64(1), int64(10)
	reports := jobs.CollectReports(&requesterTask, &requesterSubtask)
	require.Len(t, reports, 1)
	assert.Equal(t, jobA.ID, reports[0].ID)
	require.NotNil(t, reports[0].TaskID)
	require.NotNil(t, reports[0].SubtaskID)
	assert.Equal(t, taskID, *reports[0].TaskID)
	assert.Equal(t, subtaskA, *reports[0].SubtaskID)
	assert.Empty(t, jobs.CollectReports(&requesterTask, &requesterSubtask),
		"a reported job must not be reported again")

	reports = jobs.CollectReports(&requesterTask, &subtaskB)
	require.Len(t, reports, 1)
	assert.Equal(t, jobB.ID, reports[0].ID)

	reports = jobs.CollectReports(&otherTaskID, &subtaskA)
	require.Len(t, reports, 1)
	assert.Equal(t, jobC.ID, reports[0].ID)

	assert.Empty(t, jobs.CollectReports(&taskID, nil), "a subtask mismatch is not delivered")
	reports = jobs.CollectReports(nil, nil)
	require.Len(t, reports, 1)
	assert.Equal(t, jobNil.ID, reports[0].ID)
	assert.Nil(t, reports[0].TaskID)
	assert.Nil(t, reports[0].SubtaskID)
	assert.Empty(t, jobs.CollectReports(nil, nil))
}

func TestTerminal_BackgroundJobSucceededRequiresACleanExitCode(t *testing.T) {
	assert.True(t, backgroundJobSucceeded("cracked\n[exit code: 0]", nil))
	assert.False(t, backgroundJobSucceeded("killed\n[exit code: 124]", nil))
	assert.False(t, backgroundJobSucceeded("cracked\n[exit code: 0]", assert.AnError))
	assert.False(t, backgroundJobSucceeded("cracked\n[exit code: 0] trailing", nil))
}
