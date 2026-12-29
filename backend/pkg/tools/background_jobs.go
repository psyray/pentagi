package tools

import (
	"fmt"
	"path"
	"strconv"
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

// longRunningTools is the set of scan and cracking tools that routinely run for
// minutes. A command is only considered long-running when one of them is the
// executable of a simple shell segment, not when the name merely appears as an
// argument (echo, grep, ps, cat, ...).
var longRunningTools = map[string]struct{}{
	"nmap": {}, "ffuf": {}, "gobuster": {}, "feroxbuster": {}, "dirb": {},
	"dirsearch": {}, "wfuzz": {}, "nikto": {}, "masscan": {}, "hydra": {},
	"medusa": {}, "sqlmap": {}, "nuclei": {}, "john": {}, "hashcat": {},
}

// crackingTools is the subset used to label a tracked job as cracking.
var crackingTools = map[string]struct{}{
	"john": {}, "hashcat": {}, "hydra": {}, "medusa": {},
}

// nonInvokingExecutables are commands that print or inspect a name instead of
// running it; their arguments are never treated as an invocation.
var nonInvokingExecutables = map[string]struct{}{
	"echo": {}, "printf": {}, "grep": {}, "egrep": {}, "pgrep": {}, "ps": {},
	"cat": {}, "tail": {}, "head": {}, "ls": {}, "find": {}, "sed": {},
	"awk": {}, "wc": {}, "sort": {}, "sleep": {}, "true": {}, "false": {},
	"test": {},
}

var (
	sudoOptionsWithValue = map[string]bool{
		"-u": true, "--user": true, "-g": true, "--group": true,
		"-h": true, "--host": true, "-p": true, "--prompt": true,
		"-C": true, "--close-from": true, "-r": true, "--role": true,
		"-t": true, "--type": true, "-T": true, "--command-timeout": true,
		"-U": true, "--other-user": true, "-R": true, "--chroot": true,
		"-D": true, "--chdir": true,
	}
	envOptionsWithValue = map[string]bool{
		"-u": true, "--unset": true, "-C": true, "--chdir": true,
		"-S": true, "--split-string": true,
	}
	stdbufOptionsWithValue = map[string]bool{
		"-i": true, "--input": true, "-o": true, "--output": true,
		"-e": true, "--error": true,
	}
	commandOptionsWithValue = map[string]bool{}
)

// shellInvocation is one simple command parsed out of a shell line: the
// executable that would actually run and, when wrapped in `timeout`, its inner
// duration bound.
type shellInvocation struct {
	executable      string
	innerTimeout    time.Duration
	hasInnerTimeout bool
}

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
	Expired    bool
	TailOutput string
	TaskID     *int64
	SubtaskID  *int64
	Reported   bool
}

// BackgroundJobReport is the result of a finished job, handed to the provider
// once so it can inject the output into the agent chain a posteriori. TaskID
// and SubtaskID carry the owner identity so the report reaches only the chain
// that started the job.
type BackgroundJobReport struct {
	ID         string
	Kind       BackgroundJobKind
	Command    string
	OutputFile string
	Duration   time.Duration
	Succeeded  bool
	Expired    bool
	TailOutput string
	TaskID     *int64
	SubtaskID  *int64
}

// backgroundJobs is the flow-scoped registry of detached long-running jobs. One
// instance is created per flow by NewFlowToolsExecutor, the same way the meta
// budget is, so every agent executor of the flow sees the same jobs.
type backgroundJobs struct {
	mu     sync.Mutex
	jobs   []*BackgroundJob
	nextID int
	now    func() time.Time
}

func newBackgroundJobs() *backgroundJobs {
	return &backgroundJobs{now: time.Now}
}

// clock returns the registry's notion of now, defaulting to time.Now for a
// zero-value registry.
func (j *backgroundJobs) clock() time.Time {
	if j == nil || j.now == nil {
		return time.Now()
	}

	return j.now()
}

// expiredAt reports whether an unfinished job outlived its TTL.
func (j *BackgroundJob) expiredAt(now time.Time) bool {
	if j == nil || j.Timeout <= 0 {
		return false
	}

	return !now.Before(j.StartedAt.Add(j.Timeout))
}

// classifyBackgroundJobKind labels cracking tools separately from scans. It
// only affects the summary and the harness events, and it requires a real
// invocation of a cracking tool rather than its name inside an argument.
func classifyBackgroundJobKind(command string) BackgroundJobKind {
	if invokesCrackingTool(command) {
		return BackgroundJobKindCracking
	}

	return BackgroundJobKindScan
}

// invokesLongRunningTool reports whether command actually invokes one of the
// long-running scan or cracking tools, as opposed to naming one inside an
// argument (echo, grep, pgrep, ps, cat, ...). Quotes are stripped first so a
// probe such as `echo "=== hydra still running? ==="` never matches.
func invokesLongRunningTool(command string) bool {
	for _, inv := range parseShellInvocations(command) {
		if _, ok := longRunningTools[inv.executable]; ok {
			return true
		}
	}

	return false
}

// invokesCrackingTool reports whether command actually invokes a cracking tool.
func invokesCrackingTool(command string) bool {
	for _, inv := range parseShellInvocations(command) {
		if _, ok := crackingTools[inv.executable]; ok {
			return true
		}
	}

	return false
}

// longRunningInnerTimeout returns the tightest inner `timeout` bound of the
// long-running invocations in command. bounded is false when there is none or
// when at least one long-running invocation has no inner timeout, so the outer
// timeout applies.
func longRunningInnerTimeout(command string) (time.Duration, bool) {
	var bound time.Duration
	bounded := false
	for _, inv := range parseShellInvocations(command) {
		if _, ok := longRunningTools[inv.executable]; !ok {
			continue
		}
		if !inv.hasInnerTimeout {
			return 0, false
		}
		if !bounded || inv.innerTimeout > bound {
			bound = inv.innerTimeout
		}
		bounded = true
	}

	return bound, bounded
}

// parseShellInvocations splits a shell command into simple segments on the
// control operators (`;`, `&&`, `||`, `|`, newlines, parentheses), strips
// quoted strings and skips leading env assignments and wrappers so only the
// executable of each segment is reported.
func parseShellInvocations(command string) []shellInvocation {
	var invocations []shellInvocation
	for _, segment := range splitShellSegments(command) {
		if inv, ok := parseShellSegment(segment); ok {
			invocations = append(invocations, inv)
		}
	}

	return invocations
}

// splitShellSegments drops quoted content and cuts the command at the control
// operators. A separator inside a quoted argument therefore never splits.
func splitShellSegments(command string) []string {
	stripped := stripShellQuotes(command)
	var segments []string
	var b strings.Builder
	flush := func() {
		if s := strings.TrimSpace(b.String()); s != "" {
			segments = append(segments, s)
		}
		b.Reset()
	}
	for i := 0; i < len(stripped); i++ {
		switch stripped[i] {
		case ';', '|', '&', '\n', '\r', '(', ')':
			flush()
		default:
			b.WriteByte(stripped[i])
		}
	}
	flush()

	return segments
}

// stripShellQuotes removes single- and double-quoted strings (and backslash
// escapes) so their contents cannot look like executable tokens.
func stripShellQuotes(command string) string {
	var b strings.Builder
	b.Grow(len(command))
	var quote byte
	escaped := false
	for i := 0; i < len(command); i++ {
		c := command[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if quote == '"' && c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '\\':
			escaped = true
		default:
			b.WriteByte(c)
		}
	}

	return b.String()
}

// parseShellSegment resolves one simple segment to its executable, skipping
// leading shell keywords, env assignments and wrappers. It reports the inner
// timeout when the executable is wrapped in `timeout`.
func parseShellSegment(segment string) (shellInvocation, bool) {
	tokens := strings.Fields(segment)
	inv := shellInvocation{}
	i := 0
	for i < len(tokens) {
		tok := tokens[i]
		if isShellPrefixToken(tok) {
			i++
			continue
		}
		if isShellEnvAssignment(tok) {
			i++
			continue
		}

		switch strings.ToLower(path.Base(tok)) {
		case "sudo":
			i = skipShellOptions(tokens, i+1, sudoOptionsWithValue)
			continue
		case "env":
			i++
			for i < len(tokens) {
				next := tokens[i]
				if next == "--" {
					i++
					break
				}
				if isShellEnvAssignment(next) {
					i++
					continue
				}
				if strings.HasPrefix(next, "-") && next != "-" {
					name, _, hasValue := strings.Cut(next, "=")
					i++
					if !hasValue && envOptionsWithValue[name] && i < len(tokens) {
						i++
					}
					continue
				}
				break
			}
			continue
		case "nice":
			i = skipNiceOptions(tokens, i+1)
			continue
		case "timeout":
			next, duration, ok := parseTimeoutPrefix(tokens, i+1)
			if !ok {
				return shellInvocation{}, false
			}
			if inv.hasInnerTimeout {
				inv.innerTimeout = min(inv.innerTimeout, duration)
			} else {
				inv.innerTimeout = duration
				inv.hasInnerTimeout = true
			}
			i = next
			continue
		case "stdbuf":
			i = skipShellOptions(tokens, i+1, stdbufOptionsWithValue)
			continue
		case "command":
			if i+1 < len(tokens) && (tokens[i+1] == "-v" || tokens[i+1] == "-V") {
				// `command -v hydra` only tests existence, it does not invoke it.
				return shellInvocation{}, false
			}
			i = skipShellOptions(tokens, i+1, commandOptionsWithValue)
			continue
		}

		break
	}

	if i >= len(tokens) {
		return shellInvocation{}, false
	}

	exe := strings.ToLower(path.Base(tokens[i]))
	if _, ok := nonInvokingExecutables[exe]; ok {
		return shellInvocation{}, false
	}
	inv.executable = exe

	return inv, true
}

// isShellPrefixToken lists the shell punctuation and reserved words that can
// precede the executable of a segment without being one themselves.
func isShellPrefixToken(tok string) bool {
	switch tok {
	case "{", "}", "!", "(", ")":
		return true
	}
	switch strings.ToLower(tok) {
	case "if", "then", "else", "elif", "do", "while", "until", "time":
		return true
	}

	return false
}

// isShellEnvAssignment reports whether tok is a NAME=value prefix assignment.
func isShellEnvAssignment(tok string) bool {
	key, _, ok := strings.Cut(tok, "=")
	if !ok || key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		letter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		if i == 0 {
			if !letter {
				return false
			}
			continue
		}
		if !letter && (c < '0' || c > '9') {
			return false
		}
	}

	return true
}

// skipShellOptions advances past the leading options of a wrapper, consuming
// the value of the options that require one.
func skipShellOptions(tokens []string, i int, optionsWithValue map[string]bool) int {
	for i < len(tokens) {
		tok := tokens[i]
		if tok == "--" {
			return i + 1
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			return i
		}
		i++
		name, _, hasValue := strings.Cut(tok, "=")
		if !hasValue && optionsWithValue[name] && i < len(tokens) {
			i++
		}
	}

	return i
}

// skipNiceOptions advances past `nice`'s options, including the `-n N` and
// `--adjustment=N` forms.
func skipNiceOptions(tokens []string, i int) int {
	for i < len(tokens) {
		tok := tokens[i]
		if tok == "--" {
			return i + 1
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			return i
		}
		i++
		name, _, hasValue := strings.Cut(tok, "=")
		if !hasValue && (name == "-n" || name == "--adjustment") && i < len(tokens) {
			i++
		}
	}

	return i
}

// parseTimeoutPrefix skips `timeout`'s options and parses its duration. It
// returns the index of the wrapped command, the duration and whether the
// prefix was well formed.
func parseTimeoutPrefix(tokens []string, i int) (int, time.Duration, bool) {
	for i < len(tokens) {
		tok := tokens[i]
		if tok == "--" {
			i++
			break
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			break
		}
		i++
		name, _, hasValue := strings.Cut(tok, "=")
		if hasValue {
			continue
		}
		switch name {
		case "-s", "--signal", "-k", "--kill-after":
			if i < len(tokens) {
				i++
			}
		}
	}
	if i >= len(tokens) {
		return i, 0, false
	}
	duration, ok := parseTimeoutDuration(tokens[i])
	if !ok {
		return i, 0, false
	}

	return i + 1, duration, true
}

// parseTimeoutDuration parses the GNU timeout DURATION forms the agent uses,
// such as `90`, `300`, `5m` or `1h`.
func parseTimeoutDuration(token string) (time.Duration, bool) {
	if token == "" {
		return 0, false
	}
	unit := time.Second
	switch token[len(token)-1] {
	case 's':
		token = token[:len(token)-1]
	case 'm':
		unit = time.Minute
		token = token[:len(token)-1]
	case 'h':
		unit = time.Hour
		token = token[:len(token)-1]
	case 'd':
		unit = 24 * time.Hour
		token = token[:len(token)-1]
	}
	if token == "" {
		return 0, false
	}
	value, err := strconv.ParseFloat(token, 64)
	if err != nil || value < 0 {
		return 0, false
	}

	return time.Duration(value * float64(unit)), true
}

// backgroundJobDefaultOutputPath names the file a tracked job streams its
// output to when the caller did not provide one.
func backgroundJobDefaultOutputPath(id string) string {
	return fmt.Sprintf("%s/%s.log", backgroundJobOutputDir, id)
}

// backgroundJobCommand wraps a tracked command so the OS enforces the TTL and
// cracking yields CPU to the rest of the sandbox. The timeout is the same value
// the registry caps, so the job cannot outlive it.
//
// Stdin is redirected from /dev/null because GNU timeout runs the wrapped
// command in its own process group: detached jobs keep the exec TTY, and a tool
// that touches the terminal (hashcat's interactive console calls tcsetattr on
// stdin) gets SIGTTIN/SIGTTOU as a background group and stops silently. A
// detached job never needs terminal input.
func backgroundJobCommand(command string, ttl time.Duration) string {
	seconds := int(ttl.Seconds())
	if seconds < 1 {
		seconds = 1
	}

	return fmt.Sprintf("timeout %ds nice -n 10 bash -o pipefail -c %s < /dev/null", seconds, shellSingleQuote(command))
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

// CollectReports returns the finished jobs owned by the requester that were not
// reported yet and marks them reported, so each result is injected into the
// owning agent chain exactly once. A job owned by another task/subtask stays
// pending for its owner (nil matches only nil). An unfinished job whose TTL has
// elapsed is settled here as a failed, expired report so a caller is never left
// waiting on a job the OS timeout has already killed.
func (j *backgroundJobs) CollectReports(taskID, subtaskID *int64) []BackgroundJobReport {
	j.mu.Lock()
	defer j.mu.Unlock()

	now := j.clock()
	var reports []BackgroundJobReport
	for _, job := range j.jobs {
		if job.Reported {
			continue
		}
		if !sameBackgroundJobOwner(job.TaskID, taskID) || !sameBackgroundJobOwner(job.SubtaskID, subtaskID) {
			continue
		}

		if !job.Finished {
			if !job.expiredAt(now) {
				continue
			}
			job.Finished = true
			job.Succeeded = false
			job.Expired = true
			job.FinishedAt = now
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
			Expired:    job.Expired,
			TailOutput: job.TailOutput,
			TaskID:     job.TaskID,
			SubtaskID:  job.SubtaskID,
		})
	}

	return reports
}

// OwnedBy returns snapshots of every job owned by the requester, finished or
// not, marking a job whose TTL elapsed as expired. The registry is only read.
func (j *backgroundJobs) OwnedBy(taskID, subtaskID *int64) []BackgroundJob {
	j.mu.Lock()
	defer j.mu.Unlock()

	now := j.clock()
	var owned []BackgroundJob
	for _, job := range j.jobs {
		if !sameBackgroundJobOwner(job.TaskID, taskID) || !sameBackgroundJobOwner(job.SubtaskID, subtaskID) {
			continue
		}
		copy := *job
		if !copy.Finished && copy.expiredAt(now) {
			copy.Expired = true
		}
		owned = append(owned, copy)
	}

	return owned
}

// sameBackgroundJobOwner compares two optional owner ids by value, with nil
// matching only nil.
func sameBackgroundJobOwner(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}

	return *a == *b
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
