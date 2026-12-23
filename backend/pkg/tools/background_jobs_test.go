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

	reports := jobs.CollectReports()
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
	assert.Empty(t, jobs.CollectReports())
}

func TestBackgroundJobs_CollectReportsReturnsEachFinishedJobOnce(t *testing.T) {
	jobs := newBackgroundJobs()
	started := time.Unix(1766500000, 0)
	first := jobs.Start("nmap -p- 10.0.0.1", "", time.Minute, nil, nil, started)
	second := jobs.Start("hydra ssh://10.0.0.1", "", time.Minute, nil, nil, started)

	jobs.Finish(first.ID, "open 22/tcp", true, started.Add(30*time.Second))

	reports := jobs.CollectReports()
	require.Len(t, reports, 1)
	assert.Equal(t, first.ID, reports[0].ID)
	assert.True(t, reports[0].Succeeded)
	assert.Empty(t, jobs.CollectReports(), "a reported job must not be reported again")

	jobs.Finish(second.ID, "login found", false, started.Add(45*time.Second))
	reports = jobs.CollectReports()
	require.Len(t, reports, 1)
	assert.Equal(t, second.ID, reports[0].ID)
	assert.False(t, reports[0].Succeeded)
	assert.Equal(t, 45*time.Second, reports[0].Duration)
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
		"timeout 90s nice -n 10 bash -c 'hydra -l admin -P rockyou.txt ssh://10.0.0.1'",
		backgroundJobCommand("hydra -l admin -P rockyou.txt ssh://10.0.0.1", 90*time.Second))
	assert.Equal(t,
		"timeout 1s nice -n 10 bash -c 'john --wordlist='\\''wl'\\'' h'",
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
	assert.Contains(t, payload, "timeout 1200s nice -n 10 bash -c")
	assert.Contains(t, payload, "hydra -l admin -P rockyou.txt ssh://10.0.0.1")
	assert.Contains(t, payload, "/work/jobs/bg-1.log")

	running := jobs.Running()
	require.Len(t, running, 1)
	assert.Equal(t, "bg-1", running[0].ID)
	assert.Equal(t, BackgroundJobKindCracking, running[0].Kind)
	assert.Equal(t, backgroundJobMaxTTL, running[0].Timeout)

	// Let the detached goroutine finish so the job reports its result.
	deadline := time.Now().Add(5 * time.Second)
	for len(jobs.CollectReports()) == 0 && time.Now().Before(deadline) {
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
	assert.Contains(t, result, "root flag found")
	assert.NotContains(t, result, "BACKGROUND_JOB_STARTED", "a command already done returns its output as today")
	assert.Empty(t, jobs.Running())

	reports := jobs.CollectReports()
	require.Len(t, reports, 1)
	assert.Equal(t, "bg-1", reports[0].ID)
	assert.True(t, reports[0].Succeeded)
	assert.Contains(t, reports[0].TailOutput, "root flag found")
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

	reports := jobs.CollectReports()
	require.Len(t, reports, 1)
	assert.False(t, reports[0].Succeeded)
}

func TestFlowToolsExecutor_BackgroundJobsHelpersDelegateToTheRegistry(t *testing.T) {
	var nilFte *flowToolsExecutor
	assert.Empty(t, nilFte.BackgroundJobsSummary())
	assert.Nil(t, nilFte.CollectBackgroundJobReports())

	jobs := newBackgroundJobs()
	fte := &flowToolsExecutor{backgroundJobs: jobs}
	job := jobs.Start("nmap -p- 10.0.0.1", "", time.Minute, nil, nil, time.Now())
	assert.Contains(t, fte.BackgroundJobsSummary(), job.ID)

	jobs.Finish(job.ID, "done", true, time.Now())
	reports := fte.CollectBackgroundJobReports()
	require.Len(t, reports, 1)
	assert.Equal(t, job.ID, reports[0].ID)
	assert.Nil(t, fte.CollectBackgroundJobReports())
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
