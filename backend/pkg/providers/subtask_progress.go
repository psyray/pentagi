package providers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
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
			return signal, true
		}
	}

	if name == tools.FileToolName || name == tools.TerminalToolName {
		if path := artifactProgressPath(name, fields); path != "" {
			return subtaskProgressSignal{
				Kind:        progressSignalKindArtifact,
				Fingerprint: progressSignalFingerprint(name, path, strings.TrimSpace(result)),
				Paths:       []string{path},
			}, true
		}
	}

	if strings.TrimSpace(result) == "" {
		return subtaskProgressSignal{}, false
	}

	return subtaskProgressSignal{
		Kind:        progressSignalKindOutput,
		Fingerprint: outputFingerprint(name + "\x00" + result),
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
