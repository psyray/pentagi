package providers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"pentagi/pkg/tools"
)

const (
	progressSignalKindEvidence   = "evidence"
	progressSignalKindArtifact   = "artifact"
	progressSignalKindCredential = "credential"
	progressSignalKindOutput     = "output"
)

// subtaskProgressSignal describes one deterministic progress signal observed on
// a tool call. The Kind tells the caller how strong the signal is: a structured
// evidence beats an artifact path, which beats a raw tool output. Fingerprint is
// stable across repeated identical observations so the caller can deduplicate.
type subtaskProgressSignal struct {
	Kind        string
	Class       string
	Fingerprint string
	Paths       []string
	SHA256      string
	// Tool is the lowercase tool name that produced the signal. It lets the
	// watchdog tell a target-facing observation from a meta or web output
	// (P4.22).
	Tool string
	// TargetFacing reports whether the tool call itself acted on a declared
	// target: a terminal command or browser URL naming a target on the same
	// line. Only such a call may contribute target facts to the progress
	// window (P4.22).
	TargetFacing bool
}

// progressCredentialClassMarkers are the evidence class substrings that mark a
// credential, session or access proof rather than a generic finding.
var progressCredentialClassMarkers = []string{
	"credential",
	"session",
	"auth",
	"valid-access",
	"login",
	"token",
	"hash",
}

// isMetaProgressTool reports whether a tool call is meta work rather than a
// target observation. Meta tools never rearm the progress window: a knowledge
// query, a plan update or an advice call is not new target evidence.
func isMetaProgressTool(name string) bool {
	switch name {
	case tools.AdviceToolName,
		"enricher",
		tools.EnricherResultToolName,
		tools.SearchToolName,
		tools.SearchResultToolName,
		tools.SearchInMemoryToolName,
		tools.SearchGuideToolName,
		tools.StoreGuideToolName,
		tools.SearchAnswerToolName,
		tools.StoreAnswerToolName,
		tools.SearchCodeToolName,
		tools.StoreCodeToolName,
		tools.SearchSkillsToolName,
		"store_skills",
		tools.ListSkillsToolName,
		tools.ReadSkillToolName,
		tools.MaterializeSkillToolName,
		tools.GraphitiSearchToolName,
		tools.SearchEngagementsToolName,
		tools.SearchExploitChainToolName,
		tools.MemoristToolName,
		tools.MemoristResultToolName,
		tools.MaintenanceResultToolName,
		tools.ReportResultToolName:
		return true
	default:
		return false
	}
}

// toolProgressSignal inspects one tool call (args JSON plus result text) and
// reports whether it should count as a deterministic progress signal.
//
// The precedence is evidence, then artifact, then output. Evidence comes from
// the structured evidence field of a closing tool call and is only trusted when
// tools.Evidence.Solid() accepts it. Artifacts are file tool paths and terminal
// output_file paths. Any other non-meta tool with a non-empty result falls back
// to an output signal keyed by the tool name and the result text. Meta tools
// and empty results without evidence or artifact never count.
func toolProgressSignal(toolName string, args json.RawMessage, result string) (subtaskProgressSignal, bool) {
	name := strings.ToLower(strings.TrimSpace(toolName))
	if isMetaProgressTool(name) {
		return subtaskProgressSignal{}, false
	}

	fields := parseProgressArgs(args)

	if raw, ok := fields["evidence"]; ok {
		if signal, ok := evidenceProgressSignal(raw); ok {
			signal.Tool = name
			return signal, true
		}
	}

	// P4.24: an interactive GUI session (RDP/VNC/console) makes progress through its
	// screen state, not through a shell or a flag. A terminal command that drives the
	// GUI and yields a new observable output is progress: re-arm the evidence cadence
	// so a legitimate kiosk/GUI breakout is not closed as a dead end (VulnEscape 7637).
	if signal, ok := interactiveProgressSignal(name, fields, result); ok {
		return signal, true
	}

	if name == tools.FileToolName || name == tools.TerminalToolName {
		if path := artifactProgressPath(name, fields); path != "" {
			return subtaskProgressSignal{
				Kind:        progressSignalKindArtifact,
				Fingerprint: progressSignalFingerprint(name, path, strings.TrimSpace(result)),
				Paths:       []string{path},
				Tool:        name,
			}, true
		}
	}

	if strings.TrimSpace(result) == "" {
		return subtaskProgressSignal{}, false
	}

	return subtaskProgressSignal{
		Kind:        progressSignalKindOutput,
		Fingerprint: outputFingerprint(name + "\x00" + result),
		Tool:        name,
	}, true
}

// progressInteractiveCommandRe matches the local command lines that drive an interactive
// graphical session: X11/clipboard/screenshot/OCR tooling, RDP/VNC clients and an
// explicit DISPLAY assignment. Deliberately tool-name based, so a plain `python3 -c
// "import ..."` never matches. The observable change is proven by the result fingerprint
// (a new screen state), not by the command alone.
var progressInteractiveCommandRe = regexp.MustCompile(`(?i)(?:\bxdotool\b|\bscrot\b|\bmaim\b|\bxwd\b|\bxclip\b|\bxsel\b|\bwmctrl\b|\bxwininfo\b|\bxprop\b|\btesseract\b|\bxvfb\b|\bxvfb-run\b|\bxfreerdp3?\b|\bwlfreerdp\b|\bvncviewer\b|\bremmina\b|\bvncdotool\b|\bx11vnc\b|\bDISPLAY=:\d+)`)

// interactiveProgressSignal reports a GUI session progress signal: a terminal call whose
// command drives an interactive session and whose output is non-empty (a screenshot
// decoded by OCR, a window listing, a clipboard read, ...). The fingerprint is the
// normalized output, so an unchanged screen does not re-arm the cadence.
func interactiveProgressSignal(name string, fields map[string]json.RawMessage, result string) (subtaskProgressSignal, bool) {
	if name != tools.TerminalToolName {
		return subtaskProgressSignal{}, false
	}
	raw, ok := fields["input"]
	if !ok {
		return subtaskProgressSignal{}, false
	}
	var command string
	if err := json.Unmarshal(raw, &command); err != nil {
		return subtaskProgressSignal{}, false
	}
	if !progressInteractiveCommandRe.MatchString(command) {
		return subtaskProgressSignal{}, false
	}
	trimmed := strings.TrimSpace(result)
	if trimmed == "" {
		return subtaskProgressSignal{}, false
	}

	return subtaskProgressSignal{
		Kind:        progressSignalKindEvidence,
		Class:       "interactive-session-progress",
		Fingerprint: outputFingerprint("interactive\x00" + trimmed),
		Tool:        name,
	}, true
}

// parseProgressArgs decodes the tool arguments per field so a malformed or
// wrongly typed value only disables that field. A malformed payload degrades to
// a nil map and the caller falls back to the output signal.
func parseProgressArgs(args json.RawMessage) map[string]json.RawMessage {
	trimmed := strings.TrimSpace(string(args))
	if trimmed == "" || trimmed == "null" {
		return nil
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(args, &fields); err != nil {
		return nil
	}

	return fields
}

// evidenceProgressSignal builds the signal of a solid structured evidence. A
// class containing a credential, session or access marker is reported as a
// credential signal while keeping its original class.
func evidenceProgressSignal(raw json.RawMessage) (subtaskProgressSignal, bool) {
	var evidence tools.Evidence
	if err := json.Unmarshal(raw, &evidence); err != nil || !evidence.Solid() {
		return subtaskProgressSignal{}, false
	}

	class := strings.TrimSpace(evidence.Class)
	proof := strings.TrimSpace(evidence.Proof)
	digest := strings.TrimSpace(evidence.SHA256)
	command := strings.TrimSpace(evidence.Command)
	paths := normalizeProgressPaths(evidence.Paths)

	kind := progressSignalKindEvidence
	if isCredentialProgressClass(class) {
		kind = progressSignalKindCredential
	}

	return subtaskProgressSignal{
		Kind:  kind,
		Class: class,
		Fingerprint: progressSignalFingerprint(
			strings.ToLower(class),
			proof,
			strings.ToLower(digest),
			strings.Join(paths, "\x1f"),
			command,
		),
		Paths:  paths,
		SHA256: digest,
	}, true
}

func isCredentialProgressClass(class string) bool {
	lower := strings.ToLower(strings.TrimSpace(class))
	for _, marker := range progressCredentialClassMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}

	return false
}

// progressEvidenceNoiseMarkers mark a structured evidence class as negative or
// inconclusive (P4.18). Such a class proves a test ran, not that the subtask
// made progress, so it must not re-arm the progress window.
var progressEvidenceNoiseMarkers = []string{
	"negative", "invalid", "no-result", "no result", "not found", "not-found",
	"inconclusive", "limitation", "coverage", "failed", "blocked",
	"exhausted", "dead end", "dead-end", "missing", "unable", "cannot",
}

// progressEvidenceGenericMarkers mark a structured evidence class as a generic
// observation (recon, enumeration, report, raw output): telemetry only, not a
// proven progress signal. The model produced many such classes that reset the
// evidence counter without a real finding.
var progressEvidenceGenericMarkers = []string{
	"recon", "reconnaissance", "enumeration", "command-output", "command output",
	"probe", "inventory", "report", "analysis", "procedural", "output", "result",
}

// isProgressEvidenceClass reports whether a structured evidence class carries a
// positive, actionable proof able to re-arm the progress window. Negative,
// generic and bare "evidence" classes return false (telemetry only).
func isProgressEvidenceClass(class string) bool {
	lower := strings.ToLower(strings.TrimSpace(class))
	if lower == "" || lower == "evidence" {
		return false
	}
	for _, marker := range progressEvidenceNoiseMarkers {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	for _, marker := range progressEvidenceGenericMarkers {
		if strings.Contains(lower, marker) {
			return false
		}
	}

	return true
}

// isWeakProgressEvidenceClass reports whether an evidence class is a weak,
// observational progress signal: it proves the agent is driving a session but
// not that the engagement advanced. Such a class may still re-arm the evidence
// cadence, but only a bounded number of times so an endless interactive loop
// still escalates.
func isWeakProgressEvidenceClass(class string) bool {
	lower := strings.ToLower(strings.TrimSpace(class))

	return lower == "interactive-session-progress" || strings.HasPrefix(lower, "interactive-session")
}

// artifactProgressPath returns the explicit artifact path of a file tool call
// or a terminal output_file. It only trusts the parsed arguments, never the
// result text.
func artifactProgressPath(toolName string, fields map[string]json.RawMessage) string {
	var raw json.RawMessage
	var ok bool

	switch toolName {
	case tools.FileToolName:
		raw, ok = fields["path"]
		if !ok {
			return ""
		}
		var path tools.String
		if err := json.Unmarshal(raw, &path); err != nil {
			return ""
		}

		return strings.TrimSpace(string(path))
	case tools.TerminalToolName:
		raw, ok = fields["output_file"]
		if !ok {
			return ""
		}
		var outputFile string
		if err := json.Unmarshal(raw, &outputFile); err != nil {
			return ""
		}

		return strings.TrimSpace(outputFile)
	default:
		return ""
	}
}

// normalizeProgressPaths trims, drops empty values, sorts and deduplicates the
// paths so repeated evidence with a different path order yields the same
// fingerprint.
func normalizeProgressPaths(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}

	out := make([]string, 0, len(paths))
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path != "" {
			out = append(out, path)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)

	return slices.Compact(out)
}

// progressVolatilePatterns strip the parts of a tool output that change on every
// identical run. Without them a loop that prints the same result with a new
// timestamp, PID, duration or nonce produces a new fingerprint each time and
// re-arms the progress window forever (P4.1). The normalization is shared by the
// watchdog and the ledger output fingerprint so a repeated loop compares equal.
var (
	progressANSIRe     = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	progressISOTimeRe  = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?\b`)
	progressClockRe    = regexp.MustCompile(`\b\d{2}:\d{2}:\d{2}(?:\.\d+)?\b`)
	progressDurationRe = regexp.MustCompile(`(?i)\b\d+(?:\.\d+)?\s?(?:ns|µs|us|ms|s|sec|secs|seconds?|m|min|mins|minutes?|h|hr|hrs|hours?)\b`)
	progressPIDRe      = regexp.MustCompile(`(?i)\b(?:pid|process(?:\s*id)?)\s*[=:#]?\s*\d+\b`)
	progressProcRe     = regexp.MustCompile(`/proc/\d+`)
	progressNonceRe    = regexp.MustCompile(`(?i)\b(nonce|csrf(?:_token)?|_token|authenticity_token|token|session(?:_?id)?|request[_-]?id|trace[_-]?id|state)\s*[=:]\s*["']?[A-Za-z0-9_\-+/=]{6,}["']?`)
)

// normalizeProgressOutput removes volatile tokens from a tool output before it is
// fingerprinted. It is conservative: it only rewrites timestamps, ANSI escapes,
// durations, PIDs and labeled nonces/tokens, never arbitrary digits or hex values
// (a new flag or hash must still read as a new observation).
func normalizeProgressOutput(result string) string {
	if result == "" {
		return ""
	}
	s := progressANSIRe.ReplaceAllString(result, "")
	s = progressISOTimeRe.ReplaceAllString(s, "<ts>")
	s = progressClockRe.ReplaceAllString(s, "<t>")
	s = progressDurationRe.ReplaceAllString(s, "<dur>")
	s = progressProcRe.ReplaceAllString(s, "/proc/<pid>")
	s = progressPIDRe.ReplaceAllStringFunc(s, func(string) string { return "<pid>" })
	s = progressNonceRe.ReplaceAllString(s, "$1=<nonce>")
	return s
}

// shortFactHash returns a short stable digest used to key a value-derived target
// fact without storing the raw secret or flag in the persisted watchdog state.
func shortFactHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:4])
}

// targetFactPatterns extract the stable observables of a target-facing output:
// the identity a shell runs as, the hosts and ports a scan reveals, the service
// banners and the secrets or flags a payload returns. A new fact from this set is
// the "new target fact" that legitimately re-arms the watchdog (P4.1).
var (
	targetFactUIDRe      = regexp.MustCompile(`(?i)\buid=(\d+)(?:\(([^)]+)\))?`)
	targetFactHostPortRe = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}:\d{1,5}\b`)
	targetFactPortSvcRe  = regexp.MustCompile(`(?i)\b(\d{1,5})/(tcp|udp)\b(?:[ \t]+open[ \t]+([a-z][a-z0-9_+-]*))?`)
	targetFactBannerRe   = regexp.MustCompile(`(?im)^\s*server:\s*(.+?)\s*$`)
	targetFactSecretRe   = regexp.MustCompile(`(?i)\b(?:password|passwd|pwd|secret|token|api[_-]?key)\s*[:=]\s*["']?([^\s"']{4,})["']?`)
	targetFactFlagRe     = regexp.MustCompile(`\b[A-Za-z0-9_]{2,}\{[^}\s]{4,}\}|\b[a-fA-F0-9]{32}\b`)
)

// targetFacts extracts the normalized target facts present in a tool output. The
// result is sorted and deduplicated so two identical outputs yield identical
// facts. Secrets and flags are keyed by a short digest, never stored raw.
func targetFacts(result string) []string {
	if strings.TrimSpace(result) == "" {
		return nil
	}

	seen := map[string]struct{}{}
	var out []string
	add := func(fact string) {
		if fact == "" {
			return
		}
		if _, ok := seen[fact]; ok {
			return
		}
		seen[fact] = struct{}{}
		out = append(out, fact)
	}

	for _, m := range targetFactUIDRe.FindAllStringSubmatch(result, -1) {
		uid := m[1]
		name := ""
		if len(m) > 2 {
			name = strings.ToLower(strings.TrimSpace(m[2]))
		}
		if name != "" {
			add("uid:" + uid + ":" + name)
		} else {
			add("uid:" + uid)
		}
	}
	for _, m := range targetFactHostPortRe.FindAllString(result, -1) {
		add("hostport:" + strings.ToLower(m))
	}
	for _, m := range targetFactPortSvcRe.FindAllStringSubmatch(result, -1) {
		port := m[1] + "/" + strings.ToLower(m[2])
		if len(m) > 3 && strings.TrimSpace(m[3]) != "" {
			add("service:" + port + ":" + strings.ToLower(strings.TrimSpace(m[3])))
		} else {
			add("port:" + port)
		}
	}
	for _, m := range targetFactBannerRe.FindAllStringSubmatch(result, -1) {
		banner := strings.ToLower(strings.Join(strings.Fields(m[1]), " "))
		if banner != "" {
			add("banner:" + shortFactHash(banner))
		}
	}
	for _, m := range targetFactSecretRe.FindAllStringSubmatch(result, -1) {
		value := strings.TrimSpace(m[1])
		if value != "" {
			add("secret:" + shortFactHash(strings.ToLower(value)))
		}
	}
	for _, value := range targetFactFlagRe.FindAllString(result, -1) {
		add("flag:" + shortFactHash(value))
	}
	sort.Strings(out)

	return out
}

// progressSignalFingerprint hashes length-prefixed fields with SHA-256 so two
// different field splits never collide.
func progressSignalFingerprint(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		h.Write([]byte(strconv.Itoa(len(part))))
		h.Write([]byte{':'})
		h.Write([]byte(part))
	}

	return hex.EncodeToString(h.Sum(nil))
}
