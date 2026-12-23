package tools

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// BackgroundJobKind separates the long-running work the registry tracks: offline
// credential cracking and network/web scans. It is only a label for the agent and
// the harness events.
type BackgroundJobKind string

const (
	BackgroundJobKindCracking BackgroundJobKind = "cracking"
	BackgroundJobKindScan     BackgroundJobKind = "scan"
)

const (
	// backgroundJobMaxJobs bounds the registry of a flow so a chain that starts
	// jobs in a loop cannot grow it without limit.
	backgroundJobMaxJobs = 50
	// backgroundJobMaxTTL is the hard ceiling of a tracked job. The command is
	// started under the shell timeout utility with that same bound, so the OS
	// stops it even if the agent never comes back for the result.
	backgroundJobMaxTTL = 20 * time.Minute

	backgroundJobMaxSummaryJobs      = 10
	backgroundJobSummaryCommandLimit = 120
	backgroundJobSummaryTailLimit    = 200
	backgroundJobTailLimit           = 2000

	backgroundJobOutputDir = "/work/jobs"
)

// crackingToolPattern matches a cracking tool used as a command token, the same
// way longRunningToolPattern avoids detaching a wrapper such as `cat john.log`.
var crackingToolPattern = regexp.MustCompile(`(?i)(?:^|[\s;&|(/])(john|hashcat|hydra|medusa)(?:[\s;&|)]|$)`)

// BackgroundJob is one long-running command detached by the terminal tool. Its
// fields are a snapshot: the registry owns the live entry.
type BackgroundJob struct {
	ID         string
	Kind       BackgroundJobKind
	Command    string
	OutputFile string
	Timeout    time.Duration
	StartedAt  time.Time
	FinishedAt time.Time
	Finished   bool
	Succeeded  bool
	TailOutput string
	TaskID     *int64
	SubtaskID  *int64
	Reported   bool
}

// BackgroundJobReport is the result of a finished job, handed to the provider
// once so it can inject the output into the agent chain a posteriori.
type BackgroundJobReport struct {
	ID         string
	Kind       BackgroundJobKind
	Command    string
	OutputFile string
	Duration   time.Duration
	Succeeded  bool
	TailOutput string
}

// backgroundJobs is the flow-scoped registry of detached long-running jobs. One
// instance is created per flow by NewFlowToolsExecutor, the same way the meta
// budget is, so every agent executor of the flow sees the same jobs.
type backgroundJobs struct {
	mu     sync.Mutex
	jobs   []*BackgroundJob
	nextID int
}

func newBackgroundJobs() *backgroundJobs {
	return &backgroundJobs{}
}

// classifyBackgroundJobKind labels cracking tools separately from scans. It
// only affects the summary and the harness events.
func classifyBackgroundJobKind(command string) BackgroundJobKind {
	if crackingToolPattern.MatchString(command) {
		return BackgroundJobKindCracking
	}

	return BackgroundJobKindScan
}

// backgroundJobDefaultOutputPath names the file a tracked job streams its
// output to when the caller did not provide one.
func backgroundJobDefaultOutputPath(id string) string {
	return fmt.Sprintf("%s/%s.log", backgroundJobOutputDir, id)
}

// backgroundJobCommand wraps a tracked command so the OS enforces the TTL and
// cracking yields CPU to the rest of the sandbox. The timeout is the same value
// the registry caps, so the job cannot outlive it.
func backgroundJobCommand(command string, ttl time.Duration) string {
	seconds := int(ttl.Seconds())
	if seconds < 1 {
		seconds = 1
	}

	return fmt.Sprintf("timeout %ds nice -n 10 bash -c %s", seconds, shellSingleQuote(command))
}

// Start registers a detached long-running command and returns a snapshot of the
// job. A zero or excessive timeout is capped to backgroundJobMaxTTL; an empty
// output file defaults to /work/jobs/<id>.log.
func (j *backgroundJobs) Start(
	command, outputFile string,
	timeout time.Duration,
	taskID, subtaskID *int64,
	now time.Time,
) *BackgroundJob {
	j.mu.Lock()
	defer j.mu.Unlock()

	j.nextID++
	id := fmt.Sprintf("bg-%d", j.nextID)
	if outputFile == "" {
		outputFile = backgroundJobDefaultOutputPath(id)
	}
	if timeout <= 0 || timeout > backgroundJobMaxTTL {
		timeout = backgroundJobMaxTTL
	}

	job := &BackgroundJob{
		ID:         id,
		Kind:       classifyBackgroundJobKind(command),
		Command:    command,
		OutputFile: outputFile,
		Timeout:    timeout,
		StartedAt:  now,
		TaskID:     taskID,
		SubtaskID:  subtaskID,
	}
	j.jobs = append(j.jobs, job)
	j.trimLocked()

	snapshot := *job
	return &snapshot
}

// trimLocked drops the oldest finished job when the registry exceeds its bound.
// If every job is still running the oldest one is dropped so the bound holds
// regardless.
func (j *backgroundJobs) trimLocked() {
	for len(j.jobs) > backgroundJobMaxJobs {
		removeIdx := 0
		for i, job := range j.jobs {
			if job.Finished {
				removeIdx = i
				break
			}
		}
		j.jobs = append(j.jobs[:removeIdx], j.jobs[removeIdx+1:]...)
	}
}

// Finish marks a job done, records its duration and keeps the tail of its
// output for the late injection. It is idempotent: a second completion (for
// example the failure path after the detached goroutine already finished) does
// not overwrite the first outcome.
func (j *backgroundJobs) Finish(id, output string, succeeded bool, now time.Time) {
	j.mu.Lock()
	defer j.mu.Unlock()

	for _, job := range j.jobs {
		if job.ID != id || job.Finished {
			continue
		}

		job.Finished = true
		job.Succeeded = succeeded
		job.FinishedAt = now
		job.TailOutput = backgroundTailRunes(output, backgroundJobTailLimit)
		return
	}
}

// CollectReports returns the finished jobs that were not reported yet and marks
// them reported, so each result is injected into the agent chain exactly once.
func (j *backgroundJobs) CollectReports() []BackgroundJobReport {
	j.mu.Lock()
	defer j.mu.Unlock()

	var reports []BackgroundJobReport
	for _, job := range j.jobs {
		if !job.Finished || job.Reported {
			continue
		}

		job.Reported = true
		duration := job.FinishedAt.Sub(job.StartedAt)
		if duration < 0 {
			duration = 0
		}
		reports = append(reports, BackgroundJobReport{
			ID:         job.ID,
			Kind:       job.Kind,
			Command:    job.Command,
			OutputFile: job.OutputFile,
			Duration:   duration,
			Succeeded:  job.Succeeded,
			TailOutput: job.TailOutput,
		})
	}

	return reports
}

// Running returns snapshots of the jobs that have not finished yet.
func (j *backgroundJobs) Running() []BackgroundJob {
	j.mu.Lock()
	defer j.mu.Unlock()

	var running []BackgroundJob
	for _, job := range j.jobs {
		if job.Finished {
			continue
		}
		running = append(running, *job)
	}

	return running
}

// Summary renders the compact block the refiner prompt reads. It stays small on
// purpose: it is placed inside a prompt. The most recent jobs win when the
// registry holds more than backgroundJobMaxSummaryJobs.
func (j *backgroundJobs) Summary() string {
	j.mu.Lock()
	defer j.mu.Unlock()

	if len(j.jobs) == 0 {
		return ""
	}

	now := time.Now()
	start := max(len(j.jobs)-backgroundJobMaxSummaryJobs, 0)

	var b strings.Builder
	b.WriteString("<background_jobs>\n")
	for _, job := range j.jobs[start:] {
		state := fmt.Sprintf("running %ds/%s",
			max(int(now.Sub(job.StartedAt).Seconds()), 0), job.Timeout)
		if job.Finished {
			outcome := "failed"
			if job.Succeeded {
				outcome = "ok"
			}
			state = fmt.Sprintf("finished %s %s", outcome, job.FinishedAt.Sub(job.StartedAt).Truncate(time.Second))
		}

		fmt.Fprintf(&b, "- id=%s kind=%s state=%s command=%q output=%s",
			job.ID, job.Kind, state,
			backgroundTruncateHead(backgroundOneLine(job.Command), backgroundJobSummaryCommandLimit),
			job.OutputFile)

		if job.Finished {
			tail := backgroundTruncateTail(backgroundOneLine(job.TailOutput), backgroundJobSummaryTailLimit)
			if tail != "" {
				fmt.Fprintf(&b, " tail=%q", tail)
			}
		}
		b.WriteString("\n")
	}
	b.WriteString("</background_jobs>")

	return b.String()
}

// backgroundOneLine collapses whitespace so a command or a tail occupies one line.
func backgroundOneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// backgroundTruncateHead keeps the beginning of s up to limit runes.
func backgroundTruncateHead(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}

	return string(runes[:limit]) + "..."
}

// backgroundTruncateTail keeps the end of s up to limit runes, the part of a
// long output that carries the result and the exit status.
func backgroundTruncateTail(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}

	return "..." + string(runes[len(runes)-limit:])
}

// backgroundTailRunes keeps the last limit runes of s.
func backgroundTailRunes(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}

	return string(runes[len(runes)-limit:])
}
