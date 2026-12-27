package providers

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"pentagi/pkg/tools"
)

const (
	backgroundJobDetailCommandLimit = 500
	backgroundJobDetailTailLimit    = 1000
)

// backgroundJobExitCodeMarker matches the trailing marker the terminal tool
// appends to a finished command output ("[exit code: N]").
var backgroundJobExitCodeMarker = regexp.MustCompile(`\[exit code: (\d+)\]\s*$`)

// backgroundJobStarted is the parsed form of the BACKGROUND_JOB_STARTED line
// the terminal tool returns when it tracks a detached long-running command.
type backgroundJobStarted struct {
	id     string
	kind   string
	output string
	ttl    string
}

// parseBackgroundJobStarted scans a terminal result for a
// BACKGROUND_JOB_STARTED line. A malformed line is ignored: the parsing must
// never break a tool result.
func parseBackgroundJobStarted(response string) (backgroundJobStarted, bool) {
	for _, line := range strings.Split(response, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "BACKGROUND_JOB_STARTED") {
			continue
		}

		var started backgroundJobStarted
		for _, field := range strings.Fields(line) {
			key, value, ok := strings.Cut(field, "=")
			if !ok {
				continue
			}
			switch key {
			case "id":
				started.id = value
			case "kind":
				started.kind = value
			case "output":
				started.output = value
			case "ttl":
				started.ttl = value
			}
		}
		if started.id != "" {
			return started, true
		}
	}

	return backgroundJobStarted{}, false
}

// backgroundJobsSummary returns the flow registry summary. Nil-safe: a provider
// built without an executor (bare unit-test fixture) renders nothing.
func (fp *flowProvider) backgroundJobsSummary() string {
	if fp == nil || fp.executor == nil {
		return ""
	}

	return fp.executor.BackgroundJobsSummary()
}

// collectBackgroundJobReports drains the finished background jobs owned by the
// requester. Nil-safe.
func (fp *flowProvider) collectBackgroundJobReports(taskID, subtaskID *int64) []tools.BackgroundJobReport {
	if fp == nil || fp.executor == nil {
		return nil
	}

	return fp.executor.CollectBackgroundJobReports(taskID, subtaskID)
}

// subtaskJobSnapshots projects the flow's background jobs owned by a subtask
// into the unified ledger shape. A still-running job is marked abandoned when
// the owning chain is ending so the persisted state never reads as if it were
// still being awaited.
func (fp *flowProvider) subtaskJobSnapshots(taskID, subtaskID *int64, abandoned bool) []SubtaskJobSnapshot {
	if fp == nil || fp.executor == nil {
		return nil
	}

	jobs := fp.executor.BackgroundJobsFor(taskID, subtaskID)
	if len(jobs) == 0 {
		return nil
	}

	snapshots := make([]SubtaskJobSnapshot, 0, len(jobs))
	for _, job := range jobs {
		state := "running"
		switch {
		case job.Expired:
			state = "expired"
		case job.Finished:
			state = "done"
		case abandoned:
			state = "abandoned"
		}
		snapshots = append(snapshots, SubtaskJobSnapshot{
			ID:         job.ID,
			Kind:       string(job.Kind),
			Command:    job.Command,
			OutputFile: job.OutputFile,
			TTL:        job.Timeout,
			StartedAt:  job.StartedAt,
			FinishedAt: job.FinishedAt,
			Finished:   job.Finished,
			Succeeded:  job.Succeeded,
			Expired:    job.Expired,
			State:      state,
		})
	}

	return snapshots
}

// syncSubtaskJobs refreshes the ledger's jobs section from the flow registry.
func (fp *flowProvider) syncSubtaskJobs(ledger *SubtaskLedger, taskID, subtaskID *int64, abandoned bool) {
	if ledger == nil {
		return
	}

	ledger.SetJobs(fp.subtaskJobSnapshots(taskID, subtaskID, abandoned))
}

// backgroundJobReportMessage renders a finished job as the human message the
// harness injects into the agent chain a posteriori, so the agent reads the
// result without polling the output file.
func backgroundJobReportMessage(report tools.BackgroundJobReport) string {
	tail := strings.TrimSpace(report.TailOutput)
	if tail == "" {
		tail = "(no output captured)"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "<background_job_result id=%s kind=%s succeeded=%t duration=%s output=%s>\n",
		report.ID, report.Kind, report.Succeeded, report.Duration.Truncate(time.Second), report.OutputFile)
	if command := strings.TrimSpace(report.Command); command != "" {
		fmt.Fprintf(&b, "command: %s\n", command)
	}
	b.WriteString(tail)
	b.WriteString("\n</background_job_result>")

	return b.String()
}

// backgroundJobExitCode parses the trailing "[exit code: N]" marker the
// terminal tool appends to a finished command output. It returns (0, false)
// when no numeric marker ends the output.
func backgroundJobExitCode(output string) (int, bool) {
	match := backgroundJobExitCodeMarker.FindStringSubmatch(strings.TrimSpace(output))
	if len(match) != 2 {
		return 0, false
	}

	code, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, false
	}

	return code, true
}

// backgroundJobDoneDetail is the harness event payload of a finished job. The
// command and the tail are truncated so the event row stays small, and the
// task/subtask identity of the job owner travels with it. The reason explains
// why the job ended (expired, ok, exit_<code> or error) and exit_code is only
// set when the output carries a trailing marker, to avoid a null value.
func backgroundJobDoneDetail(report tools.BackgroundJobReport) map[string]any {
	detail := map[string]any{
		"id":          report.ID,
		"kind":        report.Kind,
		"succeeded":   report.Succeeded,
		"expired":     report.Expired,
		"duration_ms": report.Duration.Milliseconds(),
		"output_file": report.OutputFile,
		"command":     backgroundJobTruncate(report.Command, backgroundJobDetailCommandLimit),
		"tail":        backgroundJobTruncate(report.TailOutput, backgroundJobDetailTailLimit),
	}
	code, hasExitCode := backgroundJobExitCode(report.TailOutput)
	if hasExitCode {
		detail["exit_code"] = code
	}

	switch {
	case report.Expired:
		detail["reason"] = "expired"
	case report.Succeeded:
		detail["reason"] = "ok"
	case hasExitCode:
		detail["reason"] = fmt.Sprintf("exit_%d", code)
	default:
		detail["reason"] = "error"
	}

	if report.TaskID != nil {
		detail["task_id"] = *report.TaskID
	}
	if report.SubtaskID != nil {
		detail["subtask_id"] = *report.SubtaskID
	}

	return detail
}

// backgroundJobTruncate keeps the beginning of s up to limit runes.
func backgroundJobTruncate(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}

	return string(runes[:limit]) + "..."
}
